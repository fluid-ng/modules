// SPDX-License-Identifier: AGPL-3.0-or-later

package grant

import (
	"bytes"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"
)

// ErrRefused is what every refusal of a token wraps.
var ErrRefused = errors.New("grant: refused")

// Reason is why a token was refused. It goes to the door's log, never to the client.
type Reason string

const (
	ReasonMalformed Reason = "malformed" // not a token
	ReasonUnknown   Reason = "unknown"   // no grant of this identifier: never one, or revoked
	ReasonSecret    Reason = "secret"    // the secret is not the grant's
	ReasonTampered  Reason = "tampered"  // the secret is the grant's, the seal does not open: the file was edited
	ReasonDead      Reason = "dead"      // the mailbox server refused the application password
	ReasonExpired   Reason = "expired"   // past its end date
	ReasonAddress   Reason = "address"   // presented from outside its allowed network
	ReasonDoor      Reason = "door"      // the door is closed for the account
	// The grant is out of the account's current activation: made before it, under the door's first
	// format among others, or revoked and its file put back. It never serves again.
	ReasonBeforeActivation Reason = "before_activation"
	ReasonCeiling          Reason = "ceiling"       // past the bound of its domain's ceiling (Door.End)
	ReasonDomainPolicy     Reason = "domain_policy" // it reaches shares its domain no longer offers
)

// Refusal is a refused token. ID is the grant the token named, when it named one. Account and Name
// are the grant's once its secret and its seal are verified: for a refusal past ReasonTampered,
// which only the holder of the grant's secret meets.
type Refusal struct {
	Reason  Reason
	ID      string
	Account Account
	Name    string
}

func (r *Refusal) Error() string { return "grant: refused (" + string(r.Reason) + ")" }
func (r *Refusal) Unwrap() error { return ErrRefused }

// ErrNotFound says an administrator's command named no grant.
var ErrNotFound = errors.New("grant: no such grant")

// ErrOtherAccount says RevokeOf was asked for a grant of another account than the one it names.
var ErrOtherAccount = errors.New("grant: the grant is another account's")

// ErrDoorClosed says the door is closed for the account a grant is asked for.
var ErrDoorClosed = errors.New("grant: the door is closed for this account")

// ErrOverCeiling says a grant asked for would end past the bound of its domain's ceiling.
var ErrOverCeiling = errors.New("grant: the lifetime goes past the domain's ceiling")

// ErrSharesForbidden says a grant asked for reaches the shares its domain does not offer.
var ErrSharesForbidden = errors.New("grant: the domain does not offer shares")

// ErrNameTaken says the account already has a grant of that name.
var ErrNameTaken = errors.New("grant: the account already has a grant of this name")

// ErrNotLive says a grant is dead, past its end or its domain's ceiling, or not made during its
// account's current activation: a renewal would bring back what has ended.
var ErrNotLive = errors.New("grant: the grant is dead or past its end")

// maxFile bounds a grant's or an activation's file: they weigh about a kilobyte; an activation
// grows by some forty bytes with each grant of its account the store holds.
const maxFile = 64 << 10

// maxDoor bounds the door's file: its domains and its closures, about a hundred bytes each.
const maxDoor = 1 << 20

// bound is the size a file of the store may have: the store writes none larger, and refuses one
// larger as corrupt.
func bound(name string) int {
	if name == doorFile {
		return maxDoor
	}
	return maxFile
}

// ErrTooLarge says a change would write a file larger than the store reads: it is refused, and
// nothing is written.
var ErrTooLarge = errors.New("grant: the change would write a file larger than the store reads")

// bounded refuses a file larger than the store reads.
func bounded(name string, data []byte) error {
	if len(data) > bound(name) {
		return fmt.Errorf("%w: %s, %d bytes, %d at most", ErrTooLarge, name, len(data), bound(name))
	}
	return nil
}

// maxDead bounds the cause of a grant's death.
const maxDead = 120

// The causes the door writes when it marks a grant dead (MarkDead).
const (
	DeadRefused      = "the authentication port refused the application password or its account"
	DeadOtherAccount = "the application password opened another account"
	DeadInactive     = "the account cannot be used: the mailbox server refused its session"
	// DeadPasswordChanged: the account's password change date is no longer the one sealed at
	// creation, or the account no longer gives it.
	DeadPasswordChanged = "the account's password changed since the grant was made"
)

// touchEvery spaces the writes of the last use.
const touchEvery = time.Minute

// Store is the gateway's grants and door, in one directory that belongs to the gateway's system
// user and is closed to everyone else:
//
//	grants/<id>.json  one file per grant
//	door.json         the door; missing, it is closed for everyone
//	opaque.key        the key of the opaque identifiers, made at the gateway's first start (OpaqueKey)
//	lock              the lock every change holds
//
// Every file is written whole, to a temporary file synced then renamed: a reader sees the old file
// or the new one, never a part.
//
// Root runs the administrator's commands in a directory the gateway's user owns, and may write
// in it: a gateway that runs code not its own could put links there. Every file is reached under
// the directory opened once (os.Root): a link that leads out of it is refused, and so is a link
// at the end of a name. What is opened is checked before it is used: a regular file of one link,
// of the directory's owner or of the user running. What root writes, it hands to the directory's
// owner through the file it holds open, never by its name.
type Store struct {
	dir   string
	root  *os.Root // the directory, opened once: every file is reached under it
	owner int      // the directory's owner, -1 when not known
	now   func() time.Time
	// give hands a file or a directory root just made to the directory's owner, through the file
	// open on it; path names it, for what is written. Nil when the store is not run by root.
	give func(f *os.File, path string) error
}

// Open opens the store in dir. dir must exist, be a directory and not a link, and be closed to the
// group and to others; grants/ is made in it when missing. When root opens it, the files it writes
// go to the directory's owner, so that the gateway goes on reading and writing them. A directory
// root itself owns is left as it is: the gateway, if it runs as another user, cannot open it, and
// says so, rather than finding a door it cannot read.
func Open(dir string) (*Store, error) {
	s := &Store{dir: dir, now: time.Now}
	info, err := closedDir(dir)
	if err != nil {
		return nil, err
	}
	if os.Geteuid() == 0 {
		if uid, gid, ok := ownerOf(info); ok && uid != 0 {
			s.give = func(f *os.File, _ string) error { return f.Chown(uid, gid) }
		}
	}
	if err := s.init(); err != nil {
		return nil, err
	}
	return s, nil
}

// init opens the directory, makes grants/ and activations/ when they are missing, and checks them.
func (s *Store) init() error {
	if s.root == nil {
		info, err := closedDir(s.dir)
		if err != nil {
			return err
		}
		root, err := openRoot(s.dir)
		if err != nil {
			return err
		}
		// The directory opened is the one checked, not another put in its place in between.
		if opened, err := root.Stat("."); err != nil || !os.SameFile(info, opened) {
			root.Close()
			return fmt.Errorf("grant: %s changed while it was opened", s.dir)
		}
		s.root, s.owner = root, -1
		if uid, _, ok := ownerOf(info); ok {
			s.owner = uid
		}
	}
	for _, name := range []string{"grants", activationsDir} {
		if err := s.makeDir(name); err != nil {
			return err
		}
	}
	return nil
}

// makeDir makes a directory of the store when it is missing, given to the owner, and checks it.
func (s *Store) makeDir(name string) error {
	if err := s.root.Mkdir(name, 0o700); err == nil {
		d, err := s.root.Open(name)
		if err != nil {
			return err
		}
		err = s.giveTo(d, name)
		d.Close()
		if err != nil {
			return err
		}
	} // otherwise it exists, or the check below says why it cannot be used
	info, err := s.root.Lstat(name)
	switch {
	case err != nil:
		return err
	case !info.IsDir():
		return fmt.Errorf("grant: %s is not a directory", filepath.Join(s.dir, name))
	case info.Mode().Perm()&0o077 != 0:
		return fmt.Errorf("grant: %s is open to others (%04o): chmod 700", filepath.Join(s.dir, name), info.Mode().Perm())
	}
	return nil
}

// openRoot is os.OpenRoot, opened a step after each opening of a file, and removing a step before
// each removal: the tests put a directory or a file in the place of the one checked or read, at the
// moment between the two. linked counts a file's names, and the tests answer it.
var (
	openRoot = os.OpenRoot
	opened   = func(name string) {}
	removing = func(name string) {}
	linked   = links
)

// openTries is how many times open() looks again at a name replaced under it, giving up the processor
// between two. A replacement is a rename a writer holding the lock does at its own pace: a reader
// that goes round at once, on a machine busy with writers, can meet the next one again and again.
// Measured with 16 callers writing and reading, 6 more loads of writers and 8 spinning loops behind
// them: 8 tries failed 57 calls in 1500, 64 still 6, and the worst reader needed 128. A try is a
// few microseconds, paid only by a reader that lost one, so the budget is generous.
const openTries = 1024

func closedDir(dir string) (os.FileInfo, error) {
	info, err := os.Lstat(dir)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("grant: %s is not a directory", dir)
	}
	if perm := info.Mode().Perm(); perm&0o077 != 0 {
		return nil, fmt.Errorf("grant: %s is open to others (%04o): chmod 700", dir, perm)
	}
	return info, nil
}

func (s *Store) giveTo(f *os.File, name string) error {
	if s.give == nil {
		return nil
	}
	return s.give(f, filepath.Join(s.dir, name))
}

// path is a grant's file, in full; grantFile, under the directory.
func (s *Store) path(id string) string { return filepath.Join(s.dir, grantFile(id)) }

func grantFile(id string) string { return filepath.Join("grants", id+".json") }

const (
	doorFile = "door.json"
	lockName = "lock"
)

// open opens a file of the store under its directory, never through a link at the end of its name,
// and checks what it opened: a regular file of one link, of the directory's owner or of the user
// running. A file root makes is its own until it is given. It opens without waiting: a named pipe
// put in the place of a file would hold the command at its opening, before any check.
func (s *Store) open(name string, flag int) (*os.File, error) {
	for try := range openTries {
		if try > 0 {
			runtime.Gosched()
		}
		f, err := s.root.OpenFile(name, flag|noFollow|noBlock, 0o600)
		if err != nil {
			return nil, err
		}
		opened(name)
		// os.Root follows a link that stays under the directory: the name must be the file itself.
		// A file renamed over the name meanwhile, as every write does, is opened again.
		info, err := f.Stat()
		var named os.FileInfo
		if err == nil {
			named, err = s.root.Lstat(name)
		}
		switch {
		case err != nil:
		case named.Mode()&fs.ModeSymlink != 0:
			err = fmt.Errorf("%w %s: a link", ErrCorrupt, filepath.Base(name))
		case !os.SameFile(info, named):
			f.Close()
			continue
		case !info.Mode().IsRegular():
			err = fmt.Errorf("%w %s: not a regular file", ErrCorrupt, filepath.Base(name))
		case linked(info) == 0:
			// Replaced after the name was looked up and before the file was read: no name is left to
			// it, and the name now is another file. It is opened again.
			f.Close()
			continue
		case linked(info) != 1:
			err = fmt.Errorf("%w %s: %d links", ErrCorrupt, filepath.Base(name), linked(info))
		default:
			if uid, _, ok := ownerOf(info); ok && uid != s.owner && uid != os.Geteuid() {
				err = fmt.Errorf("%w %s: owned by %d", ErrCorrupt, filepath.Base(name), uid)
			}
		}
		if err != nil {
			f.Close()
			return nil, err
		}
		return f, nil
	}
	return nil, fmt.Errorf("grant: %s changed while it was opened", name)
}

// openOrMake opens a file of the store, and makes it when it is missing: made alone (O_EXCL), which
// never follows a link; one another process made meanwhile is opened. os.Root's create without
// O_EXCL may answer that the file does not exist when two make it at once (macOS).
func (s *Store) openOrMake(name string) (*os.File, error) {
	for range 8 {
		f, err := s.open(name, os.O_RDWR)
		if !errors.Is(err, fs.ErrNotExist) {
			return f, err
		}
		f, err = s.open(name, os.O_RDWR|os.O_CREATE|os.O_EXCL)
		if !errors.Is(err, fs.ErrExist) {
			return f, err
		}
	}
	return nil, fmt.Errorf("grant: %s neither opened nor made", name)
}

// locked runs fn holding the store's lock.
func (s *Store) locked(fn func() error) error {
	f, err := s.openOrMake(lockName)
	if err != nil {
		return err
	}
	defer f.Close()
	if err := s.giveTo(f, lockName); err != nil {
		return err
	}
	if err := lockFile(f); err != nil {
		return err
	}
	defer unlockFile(f)
	return fn()
}

// write replaces a file whole: a temporary file in the same directory, made new, synced, handed to
// the owner, renamed over the old one, and the directory synced. A file larger than the store reads
// is not written (ErrTooLarge).
func (s *Store) write(name string, data []byte) error {
	if err := bounded(name, data); err != nil {
		return err
	}
	return s.writeWhole(name, data)
}

// writeWhole is write, the size of data checked by the caller.
func (s *Store) writeWhole(name string, data []byte) (err error) {
	dir := filepath.Dir(name)
	var b [8]byte
	rand.Read(b[:])
	tmp := filepath.Join(dir, ".tmp-"+hex.EncodeToString(b[:]))
	f, err := s.root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL|noFollow, 0o600)
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			s.root.Remove(tmp)
		}
	}()
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	if err == nil {
		err = s.giveTo(f, tmp)
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = s.root.Rename(tmp, name)
	}
	if err != nil {
		return err
	}
	return s.syncDir(dir)
}

func (s *Store) syncDir(dir string) error {
	d, err := s.root.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}

// remove deletes a file, and syncs the directory.
func (s *Store) remove(name string) error {
	removing(name)
	if err := s.root.Remove(name); err != nil {
		return err
	}
	return s.syncDir(filepath.Dir(name))
}

// readSmall reads a file of the store, bounded. A missing file is fs.ErrNotExist.
func (s *Store) readSmall(name string) ([]byte, error) { return s.readUpTo(name, bound(name)) }

// readUpTo reads a file of the store, of limit bytes at most.
func (s *Store) readUpTo(name string, limit int) ([]byte, error) {
	f, err := s.open(name, os.O_RDONLY)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, int64(limit)+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > limit {
		return nil, fmt.Errorf("%w %s: larger than %d bytes", ErrCorrupt, filepath.Base(name), limit)
	}
	return raw, nil
}

// load reads one grant. A grant that does not exist is ErrNotFound.
func (s *Store) load(id string) (*Grant, error) {
	if !validID(id) {
		return nil, ErrNotFound
	}
	raw, err := s.readSmall(grantFile(id))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return decode(id, raw)
}

// save writes a grant back, and only what it reads back: a state its reader would find corrupt (a
// period started before the creation, the clock gone back since) is not written, and the file stays
// as it was. The error is not ErrCorrupt: the store is not damaged.
func (s *Store) save(g *Grant) error {
	data, err := g.encode()
	if err != nil {
		return err
	}
	if _, err := decode(g.ID, data); err != nil {
		return fmt.Errorf("grant %s: not written, it would not read back: %s", g.ID, strings.TrimPrefix(err.Error(), ErrCorrupt.Error()+" "))
	}
	return s.write(grantFile(g.ID), data)
}

// Create writes a new grant and returns its token. The token is not kept: whoever asked for it
// sees it once. password is the application password the grant logs in with; it is sealed, then
// cleared. The account's door must be open, and the account must have no grant of that name: an
// application password of that name would not be its own.
//
// The door lists the grant in the account's activation before its file is written: a file is never
// there without its listing, which a reader of the store, reading the file then the door, relies
// on; a listing whose file could not be written serves nothing. An activation listing more grants
// than its file may hold refuses a new one (ErrTooLarge).
//
// The grant is written in version 2: its period starts at its creation, in the lifetime's zone.
func (s *Store) Create(terms Terms, password []byte, life Lifetime) (Token, *Grant, error) {
	defer clear(password)
	if len(password) == 0 || len(password) > 256 {
		return Token{}, nil, invalid("application password: 1 to 256 bytes")
	}
	now := s.now().UTC().Truncate(time.Second)
	expires, zone, err := life.end(now)
	if err != nil {
		return Token{}, nil, err
	}
	terms.Created = now
	if err := terms.normalize(); err != nil {
		return Token{}, nil, err
	}
	raw, err := json.Marshal(terms)
	if err != nil {
		return Token{}, nil, err
	}
	tok := NewToken()
	sum := tok.sum()
	g := &Grant{ID: tok.ID, Terms: terms, Expires: expires, PeriodStart: now, Zone: zone, version: fileVersion,
		terms: raw, sum: sum[:], sealed: seal(tok, raw, password)}
	err = s.locked(func() error {
		door, err := s.doorFor(terms.Account)
		if err != nil {
			return err
		}
		if !door.OpensFor(terms.Account, terms.Address) {
			return ErrDoorClosed
		}
		if err := door.Allows(g); err != nil {
			return err
		}
		before := door.clone()
		all, _, err := s.list()
		if err != nil {
			return err
		}
		for _, o := range all {
			if o.Account == terms.Account && o.Name == terms.Name {
				return fmt.Errorf("%w: %s", ErrNameTaken, o.ID)
			}
		}
		if _, err := s.root.Lstat(grantFile(g.ID)); !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("grant: %s exists already", g.ID) // 128 drawn bits: never expected
		}
		door.made(terms.Account, g.ID, func(id string) bool {
			_, err := s.root.Lstat(grantFile(id))
			return !errors.Is(err, fs.ErrNotExist)
		})
		w, err := s.prepareDoor(before, door, false)
		if err != nil {
			return err
		}
		if err := s.applyDoor(w); err != nil {
			return err
		}
		return s.save(g)
	})
	if err != nil {
		tok.Clear()
		return Token{}, nil, err
	}
	return tok, g, nil
}

// Check verifies a token presented from an address, in the order of the framing: the grant, the
// secret's digest compared in constant time, the seal, then the end date, the allowed network, the
// door, and the activation the grant was made in. Every refusal is a *Refusal; any other error says
// the store could not be read. The returned token serves Password and Touch; the caller clears it.
//
// The seal is opened at every check, even when the caller keeps a Zimbra token for the grant: a
// file edited to widen the terms is refused at once, not at the next login. The password it gives
// is cleared on the spot. An unknown identifier is answered sooner than a wrong secret: identifiers
// are drawn on 128 bits, and knowing that one exists opens nothing.
func (s *Store) Check(presented string, from netip.Addr) (*Grant, Token, error) {
	tok, err := ParseToken(presented)
	if err != nil {
		return nil, Token{}, &Refusal{Reason: ReasonMalformed}
	}
	refuse := func(r Reason) (*Grant, Token, error) {
		tok.Clear()
		return nil, Token{}, &Refusal{Reason: r, ID: tok.ID}
	}
	g, err := s.load(tok.ID)
	if errors.Is(err, ErrNotFound) {
		return refuse(ReasonUnknown)
	}
	if err != nil {
		tok.Clear()
		return nil, Token{}, err
	}
	sum := tok.sum()
	if subtle.ConstantTimeCompare(sum[:], g.sum) != 1 {
		return refuse(ReasonSecret)
	}
	password, err := g.unseal(tok)
	clear(password)
	if err != nil {
		return refuse(ReasonTampered)
	}
	// From here, the token holds the grant's secret: the refusal names its account.
	known := func(r Reason) (*Grant, Token, error) {
		tok.Clear()
		return nil, Token{}, &Refusal{Reason: r, ID: g.ID, Account: Account{ID: g.Account, Address: g.Address}, Name: g.Name}
	}
	now := s.now()
	switch {
	case g.Dead != "":
		return known(ReasonDead)
	case !now.Before(g.Expires):
		return known(ReasonExpired)
	case !g.Allows(from):
		return known(ReasonAddress)
	}
	// A door that cannot be read is no closed door: the call is refused as an error, and the grant is
	// not judged, so that nothing of it is forgotten. The door is read after the grant's file.
	door, err := s.DoorFor(g.Account)
	if err != nil {
		tok.Clear()
		return nil, Token{}, err
	}
	switch {
	case !door.OpensFor(g.Account, g.Address):
		return known(ReasonDoor)
	case !door.MadeDuring(g.Account, g.ID):
		return known(ReasonBeforeActivation)
	case door.SharesWithdrawn(g):
		return known(ReasonDomainPolicy)
	case !now.Before(door.End(g)):
		return known(ReasonCeiling)
	}
	return g, tok, nil
}

// Password unseals the application password of a grant Check accepted, with the token it
// returned. The caller clears it as soon as it is sent.
func (s *Store) Password(g *Grant, tok Token) ([]byte, error) {
	if g.ID != tok.ID {
		return nil, &Refusal{Reason: ReasonSecret, ID: g.ID}
	}
	p, err := g.unseal(tok)
	if err != nil {
		return nil, &Refusal{Reason: ReasonTampered, ID: g.ID}
	}
	return p, nil
}

// Touch notes a use: its date, and the address it came from. It writes at most once a minute per
// grant, whatever the address: a token used from two addresses in turn would otherwise rewrite the
// grant's file at every request. The address written is the last one seen
// at that write; the door compares each use with it (its new_address alert). A use without an
// address keeps the last address known. A grant revoked meanwhile stays revoked.
func (s *Store) Touch(id string, from netip.Addr) error {
	return s.update(id, func(g *Grant) bool {
		now := s.now().UTC().Truncate(time.Second)
		addr := g.LastFrom
		if from.IsValid() {
			addr = from.Unmap().String()
		}
		if now.Sub(g.LastUsed) < touchEvery {
			return false
		}
		g.LastUsed, g.LastFrom = now, addr
		return true
	})
}

// Holds says whether the grant of this identifier is still there and live: not revoked, not dead,
// not past its end, its door open and its account's activation listing it. The door asks again once
// a login of the grant is counted (door.login).
func (s *Store) Holds(id string) bool {
	g, err := s.load(id)
	if err != nil || !g.Live(s.now()) {
		return false
	}
	door, err := s.doorFor(g.Account)
	return err == nil && door.OpensFor(g.Account, g.Address) && door.MadeDuring(g.Account, g.ID)
}

// MarkDead notes that the grant can no longer serve, for the cause why: the mailbox server refused
// its application password (revoked in the account, or the second factor turned off), or its
// account, or the account's password changed. The grant is refused from then on, until revoked.
func (s *Store) MarkDead(id, why string) error {
	why = strings.Map(func(r rune) rune {
		if r < ' ' || r > '~' {
			return '?'
		}
		return r
	}, why)
	if why == "" {
		why = "refused"
	}
	if len(why) > maxDead {
		why = why[:maxDead]
	}
	return s.update(id, func(g *Grant) bool {
		if g.Dead != "" {
			return false
		}
		g.Dead = why
		return true
	})
}

// update changes a grant under the lock, when it still exists. change says whether to write.
func (s *Store) update(id string, change func(*Grant) bool) error {
	return s.locked(func() error {
		g, err := s.load(id)
		if errors.Is(err, ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		if !change(g) {
			return nil
		}
		return s.save(g)
	})
}

// Unreadable is a file of the grants' directory that cannot be read as a grant, as List and a
// closure name it.
type Unreadable struct {
	Name string // its name in the directory
	Err  error  // why it cannot be read
}

func (u *Unreadable) Error() string { return u.Err.Error() }
func (u *Unreadable) Unwrap() error { return u.Err }

// ID is the identifier its name gives, which RevokeFile takes, or "" when the name is not one the
// store writes.
func (u *Unreadable) ID() string {
	if id, ok := strings.CutSuffix(u.Name, ".json"); ok && validID(id) {
		return id
	}
	return ""
}

// List reads every grant, by address then creation. A file that cannot be read is named in
// problems, an *Unreadable, and the others are still listed.
func (s *Store) List() (grants []*Grant, problems []error, err error) {
	return s.list()
}

func (s *Store) list() ([]*Grant, []error, error) {
	entries, err := s.readDir("grants")
	if err != nil {
		return nil, nil, err
	}
	var out []*Grant
	var problems []error
	for _, e := range entries {
		id, ok := strings.CutSuffix(e.Name(), ".json")
		if !ok || strings.HasPrefix(e.Name(), ".tmp-") {
			continue
		}
		if !e.Type().IsRegular() {
			problems = append(problems, &Unreadable{e.Name(), fmt.Errorf("%w %s: not a regular file", ErrCorrupt, e.Name())})
			continue
		}
		g, err := s.load(id)
		if err != nil {
			problems = append(problems, &Unreadable{e.Name(), fmt.Errorf("%s: %w", e.Name(), err)})
			continue
		}
		out = append(out, g)
	}
	// The directory is read in name order: grants of one account created in the same second
	// keep the order of their identifiers.
	slices.SortStableFunc(out, func(a, b *Grant) int {
		if c := strings.Compare(a.Address, b.Address); c != 0 {
			return c
		}
		return a.Created.Compare(b.Created)
	})
	return out, problems, nil
}

// Revoke deletes one grant, at once: its next call is refused. Its account's activation stops
// listing it first: a file put back serves nothing.
func (s *Store) Revoke(id string) (*Grant, error) {
	var g *Grant
	err := s.locked(func() error {
		var err error
		if g, err = s.load(id); err != nil {
			return err
		}
		if err := s.unlist(g.Account, id); err != nil {
			return err
		}
		return s.remove(grantFile(id))
	})
	return g, err
}

// RevokeFile deletes the file of the grant of this identifier, at once, whether it can be read or
// not: a file a closure could not read goes too. It returns the grant when its file could be read;
// when not, g is nil and unreadable says why. A grant that does not exist is ErrNotFound. An
// identifier not written as the store writes them is refused, and nothing is touched: the name is
// never a path. The activation listing the identifier stops listing it first: that of the grant's
// account, or, its file unreadable, any.
func (s *Store) RevokeFile(id string) (g *Grant, unreadable error, err error) {
	if !validID(id) {
		return nil, nil, invalid("grant identifier %q: %d lowercase hexadecimal digits", id, idLen)
	}
	err = s.locked(func() error {
		var lerr error
		switch g, lerr = s.load(id); {
		case errors.Is(lerr, ErrNotFound):
			return lerr
		case lerr != nil:
			g, unreadable = nil, &Unreadable{id + ".json", lerr}
		}
		if g != nil {
			if err := s.unlist(g.Account, id); err != nil {
				return err
			}
		} else if err := s.unlistAnywhere(id); err != nil {
			return err
		}
		return s.remove(grantFile(id))
	})
	if err != nil {
		return nil, nil, err
	}
	return g, unreadable, nil
}

// RevokeOf deletes one grant of an account, at once, as Revoke does. A grant that does not exist
// is ErrNotFound, and one of another account ErrOtherAccount: that one is left as it is. account is
// the core's identifier, never an address: an address can pass from one account to another.
func (s *Store) RevokeOf(id, account string) (*Grant, error) {
	var g *Grant
	err := s.locked(func() error {
		var err error
		if g, err = s.load(id); err != nil {
			return err
		}
		if g.Account != account {
			return ErrOtherAccount
		}
		if err := s.unlist(g.Account, id); err != nil {
			return err
		}
		return s.remove(grantFile(id))
	})
	if err != nil {
		return nil, err
	}
	return g, nil
}

// Renew moves the end of a live grant of an account to the end of life, counted from now; its terms
// and its secret stay. A grant of version 2 starts a new period at now, in life's zone, with its
// notice and its reminder still to send; one of version 1 moves its end only. A grant that does not
// exist is ErrNotFound, one of another account ErrOtherAccount, a dead or ended one ErrNotLive (past
// its end date, or past the bound of its domain's ceiling, Door.End), one whose door has closed
// since ErrDoorClosed, and one not made during its account's current activation ErrNotLive:
// renewing never revives it. A new end past the ceiling is ErrOverCeiling, and a grant reaching the
// shares its domain no longer offers ErrSharesForbidden (Door.Allows). Those are left as they are.
// account is the core's identifier, as for RevokeOf.
func (s *Store) Renew(id, account string, life Lifetime) (*Grant, error) {
	now := s.now().UTC().Truncate(time.Second)
	expires, zone, err := life.end(now)
	if err != nil {
		return nil, err
	}
	var g *Grant
	err = s.locked(func() error {
		var err error
		if g, err = s.load(id); err != nil {
			return err
		}
		if g.Account != account {
			return ErrOtherAccount
		}
		if !g.Live(now) {
			return ErrNotLive
		}
		door, err := s.doorFor(g.Account)
		if err != nil {
			return err
		}
		if !door.OpensFor(g.Account, g.Address) {
			return ErrDoorClosed
		}
		if !door.MadeDuring(g.Account, g.ID) || !now.Before(door.End(g)) {
			return ErrNotLive
		}
		renewed := *g
		renewed.Expires, renewed.PeriodStart, renewed.Zone = expires, now, zone
		if err := door.Allows(&renewed); err != nil {
			return err
		}
		g.Expires = expires
		if g.version >= 2 {
			g.PeriodStart, g.Zone, g.NoticeSent, g.ReminderSent = now, zone, time.Time{}, time.Time{}
		}
		return s.save(g)
	})
	if err != nil {
		return nil, err
	}
	return g, nil
}

// RevokeAccount deletes every grant of the account of this identifier in the core, whatever its
// address has become, and returns them. Its activation stops listing any first: those whose file
// cannot be read too, which are left, and named in problems: RevokeFile removes them.
func (s *Store) RevokeAccount(id string) (revoked []*Grant, problems []error, err error) {
	if err := validAccountID(id); err != nil {
		return nil, nil, err
	}
	err = s.locked(func() error {
		var all []*Grant
		all, problems, err = s.list()
		if err != nil {
			return err
		}
		if err := s.unlistAll(id); err != nil {
			return err
		}
		for _, g := range all {
			if g.Account != id {
				continue
			}
			if err := s.remove(grantFile(g.ID)); err != nil {
				return err
			}
			revoked = append(revoked, g)
		}
		return nil
	})
	return revoked, problems, err
}

// RevokeAll deletes every grant, the files that cannot be read and the temporary files left by a
// crash included. It returns the grants it could read and removed: on an error, those removed
// before it, and no other. The files go first, all at once; then every activation stops listing
// any, those that cannot be read excepted, whose accounts are closed: an error there does not stop
// the others, and is returned with them.
func (s *Store) RevokeAll() ([]*Grant, error) {
	var revoked []*Grant
	err := s.locked(func() error {
		all, _, err := s.list()
		if err != nil {
			return err
		}
		for _, g := range all {
			if err := s.root.Remove(grantFile(g.ID)); err != nil {
				return errors.Join(err, s.syncDir("grants"))
			}
			revoked = append(revoked, g)
		}
		entries, err := s.readDir("grants")
		if err != nil {
			return err
		}
		for _, e := range entries {
			if err := s.root.Remove(filepath.Join("grants", e.Name())); err != nil {
				return err
			}
		}
		if err := s.syncDir("grants"); err != nil {
			return err
		}
		active, _, err := s.activations()
		if err != nil {
			return err
		}
		var errs []error
		for _, a := range active {
			if len(a.Grants) > 0 {
				a.Grants = nil
				errs = append(errs, s.writeActivation(a))
			}
		}
		return errors.Join(errs...)
	})
	return revoked, err
}

// Door reads the door, and every activation. Missing, the door is closed for everyone. On an error,
// the door returned is the zero door, closed for everyone too. An activation that cannot be read is
// named in Unreadable, and its account stays closed.
func (s *Store) Door() (Door, error) { return s.door() }

// DoorFor reads the door, and the activation of one account alone: what that account's requests
// are judged on. An activation that cannot be read is an error: the door is closed for the account.
func (s *Store) DoorFor(account string) (Door, error) { return s.doorFor(account) }

// door reads the door's file and every activation. A door of the first format has none: the files
// left under activations/, by a return to that format and back, are not read, and go at the first
// change (saveDoor).
func (s *Store) door() (Door, error) {
	d, err := s.readDoor()
	if err != nil || d.firstFormat {
		return d, err
	}
	if d.Active, d.Unreadable, err = s.activations(); err != nil {
		return Door{}, err
	}
	return d, nil
}

// doorFor reads the door's file and the activation of one account; for "", none.
func (s *Store) doorFor(account string) (Door, error) {
	d, err := s.readDoor()
	if err != nil || d.firstFormat || account == "" {
		return d, err
	}
	a, err := s.activation(account)
	if err != nil {
		return Door{}, err
	}
	if a != nil {
		d.Active = []Activation{*a}
	}
	return d, nil
}

// doorClosing reads the door's file and the activation of the account a closure ends: one that
// cannot be read is ended all the same, under its identifier alone. A closure never waits for a
// file.
func (s *Store) doorClosing(account string) (Door, error) {
	d, err := s.readDoor()
	if err != nil || d.firstFormat {
		return d, err
	}
	switch a, err := s.activation(account); {
	case err != nil:
		d.Active = []Activation{{Account: Account{ID: account}}}
	case a != nil:
		d.Active = []Activation{*a}
	}
	return d, nil
}

// readDoor reads the door's file, of this format or of the first, which had no version (doorV1).
// Any other version is an error: the door is then closed for everyone.
func (s *Store) readDoor() (Door, error) {
	raw, err := s.readSmall(doorFile)
	if errors.Is(err, fs.ErrNotExist) {
		return Door{}, nil
	}
	if err != nil {
		return Door{}, err
	}
	var probe struct {
		Version *int            `json:"version"`
		Active  json.RawMessage `json:"active"`
	}
	if err := json.Unmarshal(raw, &probe); err != nil {
		return Door{}, fmt.Errorf("%w door.json: %v", ErrCorrupt, err)
	}
	var d Door
	switch {
	case probe.Version == nil:
		var v1 doorV1
		if err := strictJSON(raw, &v1); err != nil {
			return Door{}, fmt.Errorf("%w door.json: %v", ErrCorrupt, err)
		}
		if err := validDoorV1(v1); err != nil {
			return Door{}, err
		}
		d = v1.door()
	case *probe.Version == DoorVersion && probe.Active != nil:
		return Door{}, fmt.Errorf("%w door.json: active: each activation is in its own file, under %s/", ErrCorrupt, activationsDir)
	case *probe.Version == DoorVersion:
		if err := strictJSON(raw, &d); err != nil {
			return Door{}, fmt.Errorf("%w door.json: %v", ErrCorrupt, err)
		}
	default:
		return Door{}, fmt.Errorf("%w door.json: version %d", ErrCorrupt, *probe.Version)
	}
	seen := map[string]bool{}
	for _, x := range d.Domains {
		if n, err := NormalizeDomain(x.Name); err != nil || n != x.Name || seen[n] {
			return Door{}, fmt.Errorf("%w door.json: domain %q", ErrCorrupt, x.Name)
		}
		seen[x.Name] = true
		if err := x.Policy.valid(); err != nil {
			return Door{}, fmt.Errorf("%w door.json: domain %q: %v", ErrCorrupt, x.Name, err)
		}
	}
	if err := validAddresses(d.Closed); err != nil {
		return Door{}, err
	}
	if err := validAccounts(d.ClosedByID); err != nil {
		return Door{}, err
	}
	return d, nil
}

// validDoorV1 checks a door of the first format as that format did.
func validDoorV1(v doorV1) error {
	for _, x := range v.Domains {
		if n, err := NormalizeDomain(x); err != nil || n != x {
			return fmt.Errorf("%w door.json: domain %q", ErrCorrupt, x)
		}
	}
	if err := validAddresses(v.Accounts, v.Closed); err != nil {
		return err
	}
	return validAccounts(v.AccountsByID, v.ClosedByID)
}

func validAddresses(lists ...[]string) error {
	for _, list := range lists {
		for _, a := range list {
			if n, err := NormalizeAddress(a); err != nil || n != a {
				return fmt.Errorf("%w door.json: address %q", ErrCorrupt, a)
			}
		}
	}
	return nil
}

func validAccounts(lists ...[]Account) error {
	for _, list := range lists {
		for _, a := range list {
			if n, err := namedAccount(a.ID, a.Address); err != nil || n != a {
				return fmt.Errorf("%w door.json: account %q %q", ErrCorrupt, a.ID, a.Address)
			}
		}
	}
	return nil
}

// changeDoor changes the door under the lock, as view reads it, then writes what changed
// (saveDoor). A door that cannot be read is not rewritten: the administrator repairs or removes the
// file. When change refuses, nothing is written.
func (s *Store) changeDoor(view func() (Door, error), change func(*Door) error) error {
	return s.locked(func() error {
		d, err := view()
		if err != nil {
			return err
		}
		before := d.clone()
		if err := change(&d); err != nil {
			return err
		}
		return s.saveDoor(before, d)
	})
}

// doorOnly is the view of a change of the door's file alone.
func (s *Store) doorOnly() (Door, error) { return s.doorFor("") }

// saveDoor writes what a change made of the door, the lock held (prepareDoor, then applyDoor), the
// door's file always.
func (s *Store) saveDoor(before, after Door) error {
	w, err := s.prepareDoor(before, after, true)
	if err != nil {
		return err
	}
	return s.applyDoor(w)
}

// doorWrites are the writes of a change of the door, made and bounded before any is done: a change
// that would write a file larger than the store reads (ErrTooLarge) leaves every file as it was.
type doorWrites struct {
	stale   bool     // the door was of the first format: the activations' files it left go first
	ended   []string // the accounts whose activation ends
	written map[string][]byte
	order   []string // the accounts of written, in order
	door    []byte   // the door's file, nil when it is not written again
}

// prepareDoor makes the writes of a change of the door: the activations that end, those that begin
// or change, and the door's file, in this format always: when always says so, or when it changes,
// is missing, or was of the first format. A grant made writes its account's activation alone.
func (s *Store) prepareDoor(before, after Door, always bool) (*doorWrites, error) {
	w := &doorWrites{stale: before.firstFormat, written: map[string][]byte{}}
	for _, a := range before.Active {
		if !slices.ContainsFunc(after.Active, activeID(a.ID)) {
			w.ended = append(w.ended, a.ID)
		}
	}
	for _, a := range after.Active {
		if i := slices.IndexFunc(before.Active, activeID(a.ID)); i >= 0 && sameActivation(before.Active[i], a) {
			continue
		}
		data, err := activationData(a)
		if err != nil {
			return nil, err
		}
		if err := bounded(activationFile(a.ID), data); err != nil {
			return nil, err
		}
		w.written[a.ID] = data
		w.order = append(w.order, a.ID)
	}
	was, err := doorData(before)
	if err != nil {
		return nil, err
	}
	now, err := doorData(after)
	if err != nil {
		return nil, err
	}
	if _, err := s.root.Lstat(doorFile); always || before.firstFormat || !bytes.Equal(was, now) || errors.Is(err, fs.ErrNotExist) {
		if err := bounded(doorFile, now); err != nil {
			return nil, err
		}
		w.door = now
	}
	return w, nil
}

// applyDoor writes a change of the door, the lock held: first it removes the activations that
// ended, then it writes those that began or changed, then the door's file. What closes goes first:
// a change stopped half way leaves the door closed where it closes, never open where it should not
// be, and the same change, asked again, ends it. Each file is written whole or not at all.
//
// A door of the first format had no activation: the files a return to that format left are removed
// before anything is written, so that none comes back with the door's file of this format.
func (s *Store) applyDoor(w *doorWrites) error {
	if w.stale {
		if err := s.removeActivations(); err != nil {
			return err
		}
	}
	for _, id := range w.ended {
		if err := s.removeActivation(id); err != nil {
			return err
		}
	}
	for _, id := range w.order {
		if err := s.write(activationFile(id), w.written[id]); err != nil {
			return err
		}
	}
	if w.door != nil {
		return s.write(doorFile, w.door)
	}
	return nil
}

// doorData is the door's file, in this format.
func doorData(d Door) ([]byte, error) {
	d.Version = DoorVersion
	return json.MarshalIndent(d, "", "\t")
}

// Revocation says why a closure revoked grants. It goes to the audit log, one line per grant.
type Revocation string

const (
	RevokedDomainClosed  Revocation = "domain_closed"  // the administrator closed the grant's domain
	RevokedAccountClosed Revocation = "account_closed" // the administrator closed the grant's account
	RevokedDeactivated   Revocation = "deactivated"    // MCP was deactivated for the grant's account
	RevokedDomainPolicy  Revocation = "domain_policy"  // the grant's domain no longer offers the shares it reaches
)

// Closure is what a closure did: the accounts it deactivated, the grants it revoked, and why. The
// files that could not be read are left as they are, and named in Problems: one could be a grant
// the closure would have revoked, refused all the same, and RevokeFile removes it. Activations whose
// file could not be read, when every one was read, are named in Activations: their accounts stay
// closed.
type Closure struct {
	Why         Revocation
	Deactivated []Account
	Revoked     []*Grant
	Problems    []error
	Activations []error
}

// closeDoor closes, under one lock: change changes the door, as view reads it, and says which grants
// fall with it, which are revoked; then the door is written (saveDoor), the activations it ends
// first. The grants go first: when one cannot be removed, the door is not changed, and the same
// closure, asked again, finds the same grants. Those it removed before are in Revoked all the same.
// A closure never waits for a file that cannot be read. When change refuses, nothing is written.
func (s *Store) closeDoor(c *Closure, view func() (Door, error), change func(*Door) (falls func(*Grant) bool, err error)) error {
	return s.locked(func() error {
		d, err := view()
		if err != nil {
			return err
		}
		c.Activations = d.Unreadable
		before := d.clone()
		falls, err := change(&d)
		if err != nil {
			return err
		}
		all, problems, err := s.list()
		if err != nil {
			return err
		}
		c.Problems = problems
		var fallen []*Grant
		for _, g := range all {
			if falls(g) {
				fallen = append(fallen, g)
			}
		}
		// A grant that falls leaves the activation that stays, of an account renamed out of the
		// domain closed: its file put back serves nothing.
		for i := range d.Active {
			d.Active[i].Grants = slices.DeleteFunc(d.Active[i].Grants, func(id string) bool {
				return slices.ContainsFunc(fallen, func(g *Grant) bool { return g.ID == id })
			})
		}
		w, err := s.prepareDoor(before, d, true)
		if err != nil {
			return err
		}
		for _, g := range fallen {
			if err := s.remove(grantFile(g.ID)); err != nil {
				return err
			}
			c.Revoked = append(c.Revoked, g)
		}
		return s.applyDoor(w)
	})
}

// OpenDomain opens the door for a domain, under a policy. A domain open under the same policy is
// left as it is; under another, it is refused (ErrDomainOpen). It returns the accounts of the
// domain that stay closed, one by one.
func (s *Store) OpenDomain(domain string, p Policy) (stillClosed []string, err error) {
	d, err := NormalizeDomain(domain)
	if err != nil {
		return nil, err
	}
	if err := p.valid(); err != nil {
		return nil, err
	}
	err = s.changeDoor(s.doorOnly, func(door *Door) (err error) {
		stillClosed, err = door.openDomain(d, p)
		return err
	})
	return stillClosed, err
}

// ChangePolicy changes the policy of an open domain, and returns the policy before and after. A
// policy that no longer offers shares revokes, under the same lock, the grants of the domain that
// reach them (RevokedDomainPolicy), which c names. A lower ceiling revokes nothing: each call
// judges a grant by it (Door.End), and a higher one gives back the days a lower one took.
func (s *Store) ChangePolicy(domain string, change func(Policy) Policy) (before, after Policy, c Closure, err error) {
	d, err := NormalizeDomain(domain)
	if err != nil {
		return Policy{}, Policy{}, Closure{}, err
	}
	c = Closure{Why: RevokedDomainPolicy}
	err = s.closeDoor(&c, s.door, func(door *Door) (func(*Grant) bool, error) {
		var err error
		before, err = door.changePolicy(d, change)
		after, _ = door.Policy(d)
		return func(g *Grant) bool { return domainOf(g.Address) == d && g.Shares && !after.Shares }, err
	})
	if err != nil {
		return Policy{}, Policy{}, c, err
	}
	return before, after, c, nil
}

// namedAccount checks an account the door names.
func namedAccount(id, address string) (Account, error) {
	a, err := NormalizeAddress(address)
	if err != nil {
		return Account{}, err
	}
	if err := validAccountID(id); err != nil {
		return Account{}, err
	}
	return Account{ID: id, Address: a}, nil
}

// CloseDomain closes the door for a domain, deactivates its accounts, and revokes the grants of the
// domain: those written for an address in it, and those of the accounts it deactivates. Reopening
// the domain gives none of them back.
func (s *Store) CloseDomain(domain string) (Closure, error) {
	d, err := NormalizeDomain(domain)
	if err != nil {
		return Closure{}, err
	}
	c := Closure{Why: RevokedDomainClosed}
	err = s.closeDoor(&c, s.door, func(door *Door) (func(*Grant) bool, error) {
		c.Deactivated = door.closeDomain(d)
		return func(g *Grant) bool {
			return domainOf(g.Address) == d || slices.ContainsFunc(c.Deactivated, hasID(g.Account))
		}, nil
	})
	return c, err
}

// CloseAccount closes the door for one account, by its identifier in the core, until ReopenAccount
// lifts the closure; address is the one it has now. It deactivates the account, and revokes every
// grant of its identifier, whatever address it was written for: reopening it gives none back.
func (s *Store) CloseAccount(id, address string) (Closure, error) {
	a, err := namedAccount(id, address)
	if err != nil {
		return Closure{}, err
	}
	c := Closure{Why: RevokedAccountClosed}
	err = s.closeDoor(&c, func() (Door, error) { return s.doorClosing(a.ID) }, func(door *Door) (func(*Grant) bool, error) {
		c.Deactivated = door.closeAccount(a)
		return func(g *Grant) bool { return g.Account == a.ID }, nil
	})
	return c, err
}

// ReopenAccount lifts the closure of one account, by its identifier in the core and by the address
// it has now, and says whether it had one. The account stays inactive until its user activates MCP.
func (s *Store) ReopenAccount(id, address string) (wasClosed bool, err error) {
	a, err := namedAccount(id, address)
	if err != nil {
		return false, err
	}
	err = s.changeDoor(s.doorOnly, func(door *Door) error { wasClosed = door.reopenAccount(a); return nil })
	return wasClosed, err
}

// Activate activates MCP for one account, by its identifier in the core, with the address it has
// now: its domain must be open, and the account not closed (ErrDoorClosed). Activating gives no
// grant: one is still made, by its user.
func (s *Store) Activate(id, address string) error {
	a, err := namedAccount(id, address)
	if err != nil {
		return err
	}
	return s.changeDoor(func() (Door, error) { return s.doorFor(a.ID) }, func(door *Door) error { return door.activate(a) })
}

// Deactivate deactivates MCP for one account, active or not, and revokes every grant of its
// identifier: activating it again gives none back. why is RevokedDeactivated when its user
// deactivates MCP, RevokedDomainClosed when its domain closed while the door knew the account by an
// address in another one.
func (s *Store) Deactivate(id string, why Revocation) (Closure, error) {
	if err := validAccountID(id); err != nil {
		return Closure{}, err
	}
	if why != RevokedDeactivated && why != RevokedDomainClosed {
		return Closure{}, invalid("deactivation for %q", why)
	}
	c := Closure{Why: why}
	err := s.closeDoor(&c, func() (Door, error) { return s.doorClosing(id) }, func(door *Door) (func(*Grant) bool, error) {
		c.Deactivated = door.deactivateIf(hasID(id))
		return func(g *Grant) bool { return g.Account == id }, nil
	})
	return c, err
}

// readDir lists a directory under the store's, in name order.
func (s *Store) readDir(name string) ([]fs.DirEntry, error) {
	d, err := s.root.Open(name)
	if err != nil {
		return nil, err
	}
	defer d.Close()
	entries, err := d.ReadDir(-1)
	slices.SortFunc(entries, func(a, b fs.DirEntry) int { return strings.Compare(a.Name(), b.Name()) })
	return entries, err
}
