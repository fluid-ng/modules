// SPDX-License-Identifier: AGPL-3.0-or-later

// Package acmegestes holds the gestures of the console's Let's Encrypt agent that must run as
// zimbra (docs/admin/certificats.md, § 3.3): a key and its request, the deployment of a
// certificate, the reloads, and nothing else. The command zcs-ng-admin-acme-actions runs one gesture
// per connection, on a socket only the agent reaches (systemd, Accept=yes, MaxConnections=1): it
// reads one request, does it, answers, and exits.
//
// The gestures come in two sets, one per unit, because a gesture that restarts a daemon of Zimbra
// cannot have the sandbox of the others: the daemon inherits it. The set of the gestures has the
// store and relaunches nothing; the set of the relance reloads and restarts, reads no input but
// the gesture's name, and has no store. A gesture outside the set of its unit is refused.
//
// It has no network and no state but its store: the keys that wait for their certificate, and the
// previous commercial sets. No answer ever carries a key. It links the standard library only.
package acmegestes

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"syscall"
	"time"

	"github.com/fluid-ng/modules/front/internal/dialect"
	"github.com/fluid-ng/modules/front/internal/i18n"
)

// Set names the gestures one unit serves.
type Set string

const (
	// SetGestures: the key, the deployment, the self-signed certificate, the domains, the state, and the
	// DKIM key of a domain.
	// None relaunches a daemon.
	SetGestures Set = "actions"
	// SetRelance: the reload and the restart, the only gestures that relaunch daemons of Zimbra.
	SetRelance Set = "renewal"
)

// The gestures. Only those listed in the bounds of a set are served, and only by that set.
const (
	GestureRequest = "request"
	GestureDeploy  = "deploy"
	GestureRevert  = "revert"
	GestureState   = "state"
	GestureSelf    = "self-signed"
	GestureDomains = "domains"
	GestureDKIM    = "dkim"
	GestureReload  = "reload"
	GestureRestart = "restart"
)

// bounds: how long each gesture may take (docs/admin/certificats.md, § 3.3), set by set.
var bounds = map[Set]map[string]time.Duration{
	SetGestures: {
		GestureRequest: 10 * time.Second,
		GestureDeploy:  300 * time.Second,
		GestureRevert:  300 * time.Second,
		GestureState:   10 * time.Second,
		GestureSelf:    300 * time.Second,
		GestureDomains: 30 * time.Second,
		GestureDKIM:    60 * time.Second,
	},
	SetRelance: {
		GestureReload:  60 * time.Second,
		GestureRestart: 600 * time.Second,
	},
}

// ParseSet reads the set a unit gives.
func ParseSet(s string) (Set, error) {
	// The names a unit gives. The set's own name is also the name of its socket. A unit of before says gestes
	// and relance: they are read as the sets that took their place.
	switch s {
	case "gestes":
		s = string(SetGestures)
	case "relance":
		s = string(SetRelance)
	}
	if _, ok := bounds[Set(s)]; !ok {
		return "", i18n.Errorf("unknown set of actions: %.40q (actions or renewal)", s)
	}
	return Set(s), nil
}

const (
	// MaxRequest bounds a request: a certificate and its chain make under 32 KiB.
	MaxRequest = 64 << 10
	// MaxResponse bounds an answer: the state of four certificates of 100 names each fits.
	MaxResponse = 128 << 10
)

// Request is what the agent asks. Only the fields of its gesture are read.
type Request struct {
	Gesture string `json:"gesture" former:"geste" values:"request=demande,deploy=deployer,revert=revenir,state=etat,self-signed=auto-signe,domains=domaines,reload=recharger,restart=redemarrer"`
	// Names: the names of a request or of a self-signed certificate, the server's name first.
	Names []string `json:"names,omitempty" former:"noms"`
	// KeyBits: the size of an RSA key; 0 is 2048.
	KeyBits int `json:"key_bits,omitempty" former:"taille"`
	// Days: the life of a self-signed certificate; 0 is 365 (self-signed).
	Days int `json:"days,omitempty" former:"jours"`
	// ID names the waiting key whose certificate is deployed (deployer).
	ID string `json:"id,omitempty"`
	// Certificate and Chain: the certificate alone, then its chain up to its root, in PEM
	// (deploy).
	Certificate string `json:"certificate,omitempty" former:"certificat"`
	Chain       string `json:"chain,omitempty" former:"chaine"`
	// Fingerprint names a previous set (revert).
	Fingerprint string `json:"fingerprint,omitempty" former:"empreinte"`
	// Domain: the domain whose DKIM key is made (dkim).
	Domain string `json:"domain,omitempty"`
}

// relanceRequest is the whole of what the relance reads: the gesture's name, and nothing else.
// Any other field, even empty, is refused.
type relanceRequest struct {
	Gesture string `json:"gesture" former:"geste" values:"request=demande,deploy=deployer,revert=revenir,state=etat,self-signed=auto-signe,domains=domaines,reload=recharger,restart=redemarrer"`
}

// Response is the answer. It never carries a key.
type Response struct {
	OK    bool   `json:"ok"`
	Error string `json:"error,omitempty" former:"erreur"`
	// ID names a key waiting in the store, and CSR is its request, in PEM (request).
	ID  string `json:"id,omitempty"`
	CSR string `json:"csr,omitempty"`
	// Steps: the commands a gesture ran, in order, with their code and their cleaned output.
	Steps []Step `json:"steps,omitempty" former:"etapes"`
	// Daemons: after a restart that stopped, the state of each daemon it touches.
	Daemons []Daemon `json:"daemons,omitempty" former:"demons"`
	// Fingerprint: the certificate deployed (deploy, revert).
	Fingerprint string `json:"fingerprint,omitempty" former:"empreinte"`
	// Previous: the set in service that a gesture copied as a previous one before replacing it
	// (deploy, self-signed, revert).
	Previous string `json:"previous,omitempty" former:"precedent"`
	// Rollback: after a deployment that failed, what was put back.
	Rollback *Rollback `json:"rollback,omitempty" former:"retour"`
	// State: what state read.
	State *State `json:"state,omitempty" former:"etat"`
	// Domains: the domains of Zimbra, and Skipped the lines of zmprov that are not one (domains).
	Domains []string `json:"domains,omitempty" former:"domaines"`
	Skipped int      `json:"skipped,omitempty" former:"ecartees"`
	// DKIM: the public side of a domain's key (dkim).
	DKIM *DKIM `json:"dkim,omitempty"`
}

// What a failed deployment goes back to.
const (
	RollbackPrevious = "previous"
	RollbackSelf     = "self-signed"
)

// Rollback says what a failed deployment put back: the set that was in service, or the
// self-signed certificate in place, and whether that worked.
type Rollback struct {
	To          string `json:"to" former:"vers" values:"previous=precedent,self-signed=auto-signe"`
	Fingerprint string `json:"fingerprint,omitempty" former:"empreinte"`
	OK          bool   `json:"ok"`
}

// Refusal is a gesture the gestures refused or failed; its message is for the administrator.
type Refusal struct{ Message string }

func (r *Refusal) Error() string { return r.Message }

// Gestures does the gestures of one set; the set of the gestures does them on a store.
type Gestures struct {
	Set   Set
	Store *Store
	// Bin is the directory of Zimbra's tools; "" is /opt/zimbra/bin. Sudo is sudo; "" is
	// /usr/bin/sudo.
	Bin  string
	Sudo string
	// Libexec is the directory of Zimbra's libexec, where the reload of the MTA looks for zmpostfix; "" is
	// /opt/zimbra/libexec.
	Libexec string
	// Commercial is the directory of Zimbra's commercial set; "" is
	// /opt/zimbra/ssl/zimbra/commercial. Deployed is the proxy's copy of the certificate
	// deployed; "" is /opt/zimbra/conf/nginx.crt.
	Commercial string
	Deployed   string
	// Server is the directory of Zimbra's self-signed certificate; "" is
	// /opt/zimbra/ssl/zimbra/server.
	Server string
	// Tmp is Zimbra's temporary directory, which the gesture dkim sweeps; "" is /opt/zimbra/data/tmp.
	Tmp string
	// Now is the clock; nil is time.Now.
	Now func() time.Time
	// ProcSelf is this process in /proc and Cgroup the root of the cgroup v2 hierarchy; "" are
	// /proc/self and /sys/fs/cgroup. The relance reads them to know it is alone in its instance.
	ProcSelf string
	Cgroup   string

	// For the tests: the bounds of the gestures and the wait for a command's output; nil and 0
	// are the real ones.
	bounds     map[string]time.Duration
	outputWait time.Duration
}

func (g *Gestures) now() time.Time {
	if g.Now != nil {
		return g.Now()
	}
	return time.Now()
}

// Serve reads one request from r, does it, and writes its answer to w. A request that cannot be
// read gets an answer too; only a failure to write the answer is returned.
func (g *Gestures) Serve(ctx context.Context, r io.Reader, w io.Writer) error {
	resp, former := g.serve(ctx, r)
	b, err := encode(resp, former)
	if err == nil && len(b) > MaxResponse {
		b, err = encode(failure(fmt.Errorf("The response exceeds %d bytes.", MaxResponse)), former)
	}
	if err != nil {
		return err
	}
	_, err = w.Write(b)
	return err
}

// encode writes an answer and its newline, in the names of a peer that speaks the former ones when former.
func encode(resp Response, former bool) ([]byte, error) {
	b, err := dialect.Marshal(resp, former)
	return append(b, '\n'), err
}

// serve reads the request and does it. former says that the request came in the former names: the answer
// then goes in them too, so that an agent that was not restarted since the update still reads it.
func (g *Gestures) serve(ctx context.Context, r io.Reader) (Response, bool) {
	set, ok := bounds[g.Set]
	if !ok {
		return failure(errors.New("Unknown set of gestures.")), false
	}
	if g.bounds != nil {
		set = g.bounds
	}
	// One JSON value: the agent writes the request and waits for the answer, it does not close its side.
	var raw json.RawMessage
	if err := json.NewDecoder(io.LimitReader(r, MaxRequest)).Decode(&raw); err != nil {
		return failure(errors.New("Unreadable request.")), false
	}
	var req Request
	var former bool
	if g.Set == SetRelance {
		var rr relanceRequest
		if err := dialect.Unmarshal(raw, &rr, dialect.Both, true); err != nil {
			return failure(errors.New("Unreadable request: the renewal reads only the gesture's name.")), false
		}
		req.Gesture, former = rr.Gesture, dialect.Speaks(raw, relanceRequest{})
	} else {
		if err := dialect.Unmarshal(raw, &req, dialect.Both, true); err != nil {
			return failure(errors.New("Unreadable request.")), false
		}
		former = dialect.Speaks(raw, Request{})
	}
	return g.perform(ctx, set, req), former
}

func (g *Gestures) perform(ctx context.Context, set map[string]time.Duration, req Request) Response {
	bound, ok := set[req.Gesture]
	if !ok {
		return failure(fmt.Errorf("Gesture unknown to this set (%s): %.40q.", g.Set, req.Gesture))
	}
	if g.Set == SetRelance {
		if err := g.instanceAlone(); err != nil {
			return failure(err)
		}
	}
	ctx, cancel := context.WithTimeout(ctx, bound)
	defer cancel()
	switch req.Gesture {
	case GestureReload:
		return g.reload(ctx)
	case GestureRestart:
		return g.restart(ctx)
	}
	// The gestures of the store.
	if g.Store == nil {
		return failure(errors.New("Gestures store missing."))
	}
	if err := g.Store.check(); err != nil {
		return failure(err)
	}
	unlock, err := g.Store.lock()
	if err != nil {
		return failure(err)
	}
	defer unlock()
	now := g.now()
	// The copy of the certificate deployed, kept by revenir, is spared: it is not a previous one.
	var serving string
	if d, err := readCerts(g.deployedPath()); err == nil {
		serving = Fingerprint(d[0])
	}
	if err := g.Store.purge(now, serving); err != nil {
		return failure(err)
	}
	switch req.Gesture {
	case GestureRequest:
		id, csr, err := g.Store.request(ctx, req.Names, req.KeyBits)
		if err != nil {
			return failure(err)
		}
		return Response{OK: true, ID: id, CSR: csr}
	case GestureDeploy:
		return g.deploy(ctx, req, now)
	case GestureRevert:
		return g.revert(ctx, req, now)
	case GestureState:
		return g.state(now)
	case GestureSelf:
		return g.selfSign(ctx, req, now)
	case GestureDomains:
		return g.domains(ctx)
	case GestureDKIM:
		return g.dkim(ctx, req)
	}
	return failure(fmt.Errorf("Unknown gesture: %.40q.", req.Gesture))
}

func failure(err error) Response { return Response{Error: err.Error()} }

// Call sends one request to a socket of the gestures and reads the answer. A gesture the gestures
// refused or failed is a *Refusal; the answer comes with it, steps and daemons included.
//
// The request goes alone, without the newline of an Encoder, and never longer than MaxRequest: the
// gestures read whole all that Call sends, and a connection they close with bytes unread says that
// they did not read the request (Unread).
func Call(ctx context.Context, socket string, req Request) (Response, error) {
	b, err := dialect.Marshal(req, false)
	if err != nil {
		return Response{}, fmt.Errorf("gestures: %w", err)
	}
	if len(b) > MaxRequest {
		return Response{}, fmt.Errorf("gestures: the request \"%.40s\" exceeds %d bytes, it is not sent", req.Gesture, MaxRequest)
	}
	var d net.Dialer
	conn, err := d.DialContext(ctx, "unix", socket)
	if err != nil {
		return Response{}, fmt.Errorf("gestures: %w", err)
	}
	defer conn.Close()
	if deadline, ok := ctx.Deadline(); ok {
		if err := conn.SetDeadline(deadline); err != nil {
			return Response{}, fmt.Errorf("gestures: %w", err)
		}
	}
	stop := context.AfterFunc(ctx, func() { conn.SetDeadline(time.Now()) })
	defer stop()
	if _, err := conn.Write(b); err != nil {
		return Response{}, fmt.Errorf("gestures: %w", err)
	}
	var resp Response
	var answer json.RawMessage
	err = json.NewDecoder(io.LimitReader(conn, MaxResponse)).Decode(&answer)
	if err == nil {
		err = dialect.Unmarshal(answer, &resp, dialect.Both, true)
	}
	if err != nil {
		return Response{}, fmt.Errorf("gestures: unreadable response: %w", err)
	}
	if !resp.OK {
		return resp, &Refusal{Message: resp.Error}
	}
	return resp, nil
}

// Unread says that the gestures closed the connection before reading the whole request: ECONNRESET
// when they close it with bytes unread, EPIPE when they closed it before Call wrote. systemd does
// so to a connection past MaxConnections=1, while it still counts the instance that has just
// answered (docs/admin/certificats.md, § 3.3). Since Call sends nothing beyond the request, the
// gesture did not run, and the same request may go again. A connection closed once the request was
// read gives EOF, which is not Unread: the gesture may have run.
func Unread(err error) bool {
	return errors.Is(err, syscall.ECONNRESET) || errors.Is(err, syscall.EPIPE)
}
