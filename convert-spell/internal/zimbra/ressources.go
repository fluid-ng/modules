// SPDX-License-Identifier: AGPL-3.0-or-later

package zimbra

import (
	"cmp"
	"context"
	"strconv"
	"strings"
	"time"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// ResourceSettings reads the class of service (GetInfo, attrs). Unset, each is on: those are the
// server's defaults (zimbra-attrs.xml).
func (s *Store) ResourceSettings(ctx context.Context) (mail.ResourceSettings, error) {
	var rep struct {
		Attrs struct {
			Attrs struct {
				Gal    string `json:"zimbraFeatureGalEnabled"`
				Group  string `json:"zimbraFeatureGroupCalendarEnabled"`
				Double string `json:"zimbraCalendarResourceDoubleBookingAllowed"`
			} `json:"_attrs"`
		} `json:"attrs"`
	}
	if err := s.call(ctx, "GetInfo", map[string]any{"_jsns": "urn:zimbraAccount", "sections": "attrs"}, &rep); err != nil {
		return mail.ResourceSettings{}, err
	}
	on := func(v string) bool { return !strings.EqualFold(v, "FALSE") }
	a := rep.Attrs.Attrs
	return mail.ResourceSettings{Rooms: on(a.Gal), Equipment: on(a.Gal) && on(a.Group), DoubleBooking: on(a.Double)}, nil
}

// resourceAttrs: what Classic asks of a resource (ZmAttendeePicker.ATTRS), with the place.
const resourceAttrs = "fullName,email,zimbraCalResType,zimbraCalResCapacity,zimbraCalResSite,zimbraCalResBuilding,zimbraCalResFloor,description"

// SearchResources asks the directory as Classic's picker does (SearchCalendarResources, of the
// account service): the type first, then each field given; the name as the request's own name.
func (s *Store) SearchResources(ctx context.Context, q mail.ResourceSearch) ([]mail.Resource, bool, error) {
	conds := []any{map[string]any{"attr": "zimbraCalResType", "op": "eq", "value": q.Kind}}
	add := func(attr, op, v string) {
		if v = strings.TrimSpace(v); v != "" {
			conds = append(conds, map[string]any{"attr": attr, "op": op, "value": v})
		}
	}
	add("zimbraCalResSite", "has", q.Site)
	add("zimbraCalResBuilding", "has", q.Building)
	add("zimbraCalResFloor", "eq", q.Floor)
	if q.Capacity > 0 {
		add("zimbraCalResCapacity", "ge", strconv.Itoa(q.Capacity))
	}
	body := map[string]any{"_jsns": "urn:zimbraAccount", "attrs": resourceAttrs, "limit": 50, "offset": 0, "needExp": 1,
		"searchFilter": map[string]any{"conds": map[string]any{"cond": conds}}}
	if n := strings.TrimSpace(q.Name); n != "" {
		body["name"] = content{n}
	}
	var rep struct {
		Calresource []struct {
			Name  string            `json:"name"`
			Attrs map[string]string `json:"_attrs"`
		} `json:"calresource"`
		More flag `json:"more"`
	}
	if err := s.call(ctx, "SearchCalendarResources", body, &rep); err != nil {
		return nil, false, err
	}
	var out []mail.Resource
	for _, c := range rep.Calresource {
		a := c.Attrs
		r := mail.Resource{Email: strings.ToLower(cmp.Or(a["email"], c.Name)), Name: a["fullName"], Kind: cmp.Or(a["zimbraCalResType"], q.Kind),
			Site: a["zimbraCalResSite"], Building: a["zimbraCalResBuilding"], Floor: a["zimbraCalResFloor"], Note: a["description"]}
		r.Capacity, _ = strconv.Atoi(a["zimbraCalResCapacity"])
		out = append(out, r)
	}
	return out, bool(rep.More), nil
}

// ResourceConflicts asks the server for the occurrences of the event where the resources are not
// free (CheckRecurConflicts), as Classic does before saving (ZmApptComposeController.checkConflicts):
// the record as it will be written, from its start to the horizon, the event itself excluded.
func (s *Store) ResourceConflicts(ctx context.Context, e mail.Event, addresses []string, until time.Time) ([]mail.Conflict, error) {
	if len(addresses) == 0 {
		return nil, nil
	}
	loc := s.Timezone(ctx)
	end := e.End
	if e.WholeDay {
		end = end.AddDate(0, 0, -1)
	}
	comp := map[string]any{"s": dateOf(e.Start, loc, e.WholeDay), "e": dateOf(end, loc, e.WholeDay)}
	if e.Frequence != "" {
		comp["recur"] = map[string]any{"add": map[string]any{"rule": ruleOf(&e, loc)}}
	}
	var usr []any
	for _, a := range addresses {
		usr = append(usr, map[string]any{"name": a})
	}
	body := map[string]any{"_jsns": nsMail, "s": e.Start.UnixMilli(), "e": until.UnixMilli(), "comp": []any{comp}, "usr": usr}
	if e.UID != "" {
		body["excludeUid"] = e.UID
	}
	var rep struct {
		Inst []struct {
			S   whole `json:"s"`
			Usr []struct {
				Name string `json:"name"`
				Fb   string `json:"fb"`
			} `json:"usr"`
		} `json:"inst"`
	}
	if err := s.call(ctx, "CheckRecurConflicts", body, &rep); err != nil {
		return nil, err
	}
	var out []mail.Conflict
	for _, i := range rep.Inst {
		c := mail.Conflict{Start: time.UnixMilli(int64(i.S))}
		for _, u := range i.Usr {
			c.Busy = append(c.Busy, strings.ToLower(u.Name))
		}
		if len(c.Busy) > 0 {
			out = append(out, c)
		}
	}
	return out, nil
}
