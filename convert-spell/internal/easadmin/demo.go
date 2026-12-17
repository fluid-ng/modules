// SPDX-License-Identifier: AGPL-3.0-or-later

package easadmin

import (
	"context"
	"crypto/sha256"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/fluid-ng/modules/front/internal/admin"
)

// CheckRight answers as Zimbra's CheckRightRequest would, for the administrator holding token: the
// demo makes it from its directory.
type CheckRight func(ctx context.Context, token, targetType, target, right string) (bool, error)

// DirectoryCheck makes CheckRight from a directory, as the demo has one: a global administrator
// holds every right; for the others, set.<type>.<attr> is setting that attribute, modifyAccount and
// modifyDomain setting every attribute of the target, which is what they give in Zimbra, and getDomain
// reading every attribute of the domain.
func DirectoryCheck(dir admin.Directory) CheckRight {
	return func(ctx context.Context, token, targetType, target, right string) (bool, error) {
		ctx = admin.WithToken(ctx, token)
		who, err := dir.Whoami(ctx)
		if err != nil {
			return false, err
		}
		if who.Global {
			return true, nil
		}
		rg, err := dir.Rights(ctx, targetType, target)
		if err != nil {
			return false, err
		}
		if attr, ok := strings.CutPrefix(right, "set."+targetType+"."); ok {
			return rg.Known && (rg.SetAll || rg.Set[attr]), nil
		}
		switch right {
		case "modifyAccount", "modifyDomain":
			return rg.Known && rg.SetAll, nil
		case "getDomain":
			return rg.Known && rg.GetAll, nil
		}
		return rg.Known && rg.Presets[right], nil
	}
}

// Demo is EAS in memory, for the console's demo: a few devices per account, made from its name,
// and domains that allow remote wipe or not. It judges as EAS does: RightAccountDevices on the
// account, RightReadDomain or RightModifyDomain on the domain, then the domain's opt-in, then the
// device.
type Demo struct {
	mu      sync.Mutex
	check   CheckRight
	now     time.Time
	devices map[string][]Device // by account, made at the first look
	allow   map[string]bool     // by domain
}

// NewDemo makes the demo EAS; allowed are the domains that start with remote wipe allowed.
func NewDemo(now time.Time, check CheckRight, allowed ...string) *Demo {
	d := &Demo{check: check, now: now, devices: map[string][]Device{}, allow: map[string]bool{}}
	for _, dom := range allowed {
		d.allow[strings.ToLower(dom)] = true
	}
	return d
}

func (d *Demo) Available() bool { return true }

func (d *Demo) Health(context.Context) error { return nil }

var demoTypes = []string{"iPhone", "Android", "Outlook", "iPad"}

// made gives an account its devices, the same ones at every start: none, one or two.
func (d *Demo) made(account string) []Device {
	if list, ok := d.devices[account]; ok {
		return list
	}
	h := sha256.Sum256([]byte(account))
	var list []Device
	for i := range int(h[0]) % 3 {
		b := h[1+i*4 : 5+i*4]
		list = append(list, Device{ID: fmt.Sprintf("%X%X", b, h[20+i:24+i]), Type: demoTypes[int(b[0])%len(demoTypes)],
			First: d.now.Add(-time.Duration(30+int(b[1])%300) * 24 * time.Hour).Truncate(time.Second),
			Last:  d.now.Add(-time.Duration(1+int(b[2])%2000) * time.Minute).Truncate(time.Second)})
	}
	d.devices[account] = list
	return list
}

func domainOf(account string) string {
	if i := strings.LastIndex(account, "@"); i >= 0 {
		return account[i+1:]
	}
	return account
}

func (d *Demo) judge(ctx context.Context, c Caller, targetType, target, right string) error {
	ok, err := d.check(ctx, c.Token, targetType, target, right)
	if err != nil {
		return &Error{Status: http.StatusBadGateway, Reason: ReasonCheck}
	}
	if !ok {
		return &Error{Status: http.StatusForbidden, Reason: ReasonRight, Right: right}
	}
	return nil
}

func (d *Demo) Devices(ctx context.Context, c Caller, account string) (Devices, error) {
	account = strings.ToLower(account)
	if err := d.judge(ctx, c, "account", account, RightAccountDevices); err != nil {
		return Devices{}, err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	return Devices{List: append([]Device(nil), d.made(account)...), WipeAllowed: d.allow[domainOf(account)]}, nil
}

func (d *Demo) Wipe(ctx context.Context, c Caller, account, device, kind string) error {
	account = strings.ToLower(account)
	if err := d.judge(ctx, c, "account", account, RightAccountDevices); err != nil {
		return err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.allow[domainOf(account)] {
		return &Error{Status: http.StatusForbidden, Reason: ReasonDomain}
	}
	switch kind {
	case KindFull:
	case KindAccountOnly:
		return &Error{Status: http.StatusConflict, Reason: ReasonProtocol}
	default:
		return &Error{Status: http.StatusBadRequest, Reason: ReasonKind}
	}
	list := d.made(account)
	for i := range list {
		if list[i].ID == device {
			list[i].Wipe = kind
			return nil
		}
	}
	return &Error{Status: http.StatusNotFound, Reason: ReasonDevice}
}

func (d *Demo) DomainWipe(ctx context.Context, c Caller, domain string) (bool, error) {
	domain = strings.ToLower(domain)
	if err := d.judge(ctx, c, "domain", domain, RightReadDomain); err != nil {
		return false, err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.allow[domain], nil
}

func (d *Demo) SetDomainWipe(ctx context.Context, c Caller, domain string, allow bool) error {
	domain = strings.ToLower(domain)
	if err := d.judge(ctx, c, "domain", domain, RightModifyDomain); err != nil {
		return err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.allow[domain] = allow
	return nil
}
