// SPDX-License-Identifier: AGPL-3.0-or-later

package console2

import (
	"context"
	"math"
	"net/http"
	"strconv"
	"strings"

	"github.com/fluid-ng/modules/front/internal/i18n"
)

// What the mail of the accounts takes, and the limit that holds, as the core's socket of the console says it (/usage). It
// is read after the administrator's own gesture has succeeded, for the same domain and with the same after and limit, and
// joined to the accounts by their identifiers, never by position: a refusal, an absent core or an account the core does not
// list leaves "—" in its place and the page stands.

// usageOf reads the usage of a page of a domain's accounts, by account; nil when it cannot be read.
func (s *Server) usageOf(ctx context.Context, who Caller, domain, after string) map[string]UsageLine {
	u, err := s.core.Usage(ctx, who.IP, who.Token, domain, "", after, 0)
	if err != nil {
		s.log.Info("the usage could not be read", "err", err)
		return nil
	}
	out := make(map[string]UsageLine, len(u.Accounts))
	for _, l := range u.Accounts {
		out[l.Account] = l
	}
	return out
}

// usageOfAccount reads one account's usage; nil when it cannot be read.
func (s *Server) usageOfAccount(ctx context.Context, who Caller, domain, account string) *UsageLine {
	u, err := s.core.Usage(ctx, who.IP, who.Token, domain, account, "", 0)
	if err != nil || len(u.Accounts) != 1 || u.Accounts[0].Account != account {
		if err != nil {
			s.log.Info("the usage could not be read", "err", err)
		}
		return nil
	}
	return &u.Accounts[0]
}

// The sizes are written with the decimal units, 1 MB being 10^6 bytes, and read the same way in the form of the limit.
const (
	kilo = 1000
	mega = kilo * kilo
	giga = kilo * mega
	tera = kilo * giga
)

var (
	sizeB  = i18n.Mark("%s B")
	sizeKB = i18n.Mark("%s kB")
	sizeMB = i18n.Mark("%s MB")
	sizeGB = i18n.Mark("%s GB")
	sizeTB = i18n.Mark("%s TB")
)

// sizeText writes a number of bytes for a reader: with one decimal at most, in the largest unit that keeps it above 1.
func sizeText(l *i18n.Lang, n int64) string {
	unit, div := sizeB, int64(1)
	switch {
	case n >= tera:
		unit, div = sizeTB, tera
	case n >= giga:
		unit, div = sizeGB, giga
	case n >= mega:
		unit, div = sizeMB, mega
	case n >= kilo:
		unit, div = sizeKB, kilo
	}
	v := strconv.FormatFloat(math.Round(float64(n)/float64(div)*10)/10, 'f', -1, 64)
	return l.Tf(unit, v)
}

var (
	msgLimitNone   = i18n.Mark("no limit")
	msgLimitOwn    = i18n.Mark("its own")
	msgLimitServer = i18n.Mark("the server's")
)

// limitText writes the limit that holds, and whose it is.
func limitText(l *i18n.Lang, u UsageLine) string {
	text := l.T(msgLimitNone)
	if u.Limit > 0 {
		text = sizeText(l, u.Limit)
	}
	if u.Source == "account" {
		return text + " (" + l.T(msgLimitOwn) + ")"
	}
	return text + " (" + l.T(msgLimitServer) + ")"
}

// quotaOf reads the form of an account's limit: "server" takes the account's own away, "none" is no limit, and "set" is a
// number in a unit (MB or GB, decimal). A number that is not one, or out of what the contract takes, is not a limit (ok
// false): nothing is sent.
func quotaOf(mode, value, unit string) (octets *int64, ok bool) {
	switch mode {
	case "server":
		return nil, true
	case "none":
		zero := int64(0)
		return &zero, true
	case "set":
		f, err := strconv.ParseFloat(strings.TrimSpace(strings.ReplaceAll(value, ",", ".")), 64)
		mult := map[string]float64{"MB": mega, "GB": giga}[unit]
		if err != nil || mult == 0 || math.IsNaN(f) || f <= 0 || f*mult > MaxQuota {
			return nil, false
		}
		n := int64(math.Round(f * mult))
		if n < 1 { // a limit smaller than a byte is rounded to 0, which means "no limit": it is not what was asked
			return nil, false
		}
		return &n, true
	}
	return nil, false
}

var msgQuotaSet = i18n.Mark("The limit of %s is changed.")

func (s *Server) accountQuota(w http.ResponseWriter, r *http.Request, se *session) {
	octets, ok := quotaOf(r.PostFormValue("mode"), r.PostFormValue("valeur"), r.PostFormValue("unite"))
	id := idOf(r, "id")
	if id == "" {
		s.notFound(w, r, se)
		return
	}
	if !ok {
		s.setFlash(se, "!"+lang(r).T(RefusalText("bad_quota")))
		http.Redirect(w, r, s.accountBack(id), http.StatusSeeOther)
		return
	}
	s.accountGesture(w, r, se, "", msgQuotaSet, func(ctx context.Context, who Caller, id string) (AccountDocument, error) {
		return s.admin.SetQuota(ctx, who, id, octets)
	})
}
