// SPDX-License-Identifier: AGPL-3.0-or-later

package mail

import (
	"fmt"
	"slices"
	"strings"

	"github.com/fluid-ng/modules/front/internal/i18n"
)

// The CSV formats of the address books, converted by the front: the core has none. A format is a list of columns, each with the head it carries in
// the file and what it says of a record; the same table writes and reads.

// CSVThunderbird and CSVOutlook2003 are the other formats the front converts, besides CSVZimbra.
const (
	CSVThunderbird = "thunderbird-csv"
	CSVOutlook2003 = "outlook-2003-csv"
)

// csvLimitRows is the most records a file may hold, as for a vCard file.
const csvLimitRows = 10000

// ErrCSVTooLong says a CSV file holds more records than the front reads.
var ErrCSVTooLong = Say(i18n.New("A CSV file holds 10,000 records at most: split it."))

// csvCol is a column: its head, what a record says in it, what a cell says of a record.
type csvCol struct {
	head string
	get  func(*Contact) string
	set  func(*Contact, string)
}

// names says whether the column gives a name or an address: what is read of it names someone.
func (c csvCol) names() bool {
	var r Contact
	c.set(&r, "x")
	return r.FirstName != "" || r.NameFamily != "" || r.NameFull != "" || slices.ContainsFunc(r.Emails, func(e string) bool { return e != "" })
}

// csvBlank says a record holds nothing: a line whose only known cell was a date that is none (a year alone) makes no card.
func csvBlank(c Contact) bool {
	return c.FirstName == "" && c.NameFamily == "" && c.NameFull == "" && c.Prefix == "" && c.Middle == "" && c.Suffix == "" && c.Maiden == "" &&
		c.Nickname == "" && c.Company == "" && c.Position == "" && c.Service == "" && c.Notes == "" && len(c.Emails) == 0 && len(c.Phones) == 0 &&
		len(c.Addresses) == 0 && len(c.Sites) == 0 && len(c.Dates) == 0
}

func csvField(head string, p func(*Contact) *string) csvCol {
	return csvCol{head, func(c *Contact) string { return *p(c) }, func(c *Contact, v string) { *p(c) = v }}
}

func csvPhone(head, kind string) csvCol {
	return csvCol{head, func(c *Contact) string { return c.Phone(kind) }, func(c *Contact, v string) { c.SetPhone(kind, v) }}
}

// csvEmail is the n-th address (from 0) of the record.
func csvEmail(head string, n int) csvCol {
	return csvCol{head, func(c *Contact) string {
		if n < len(c.Emails) {
			return c.Emails[n]
		}
		return ""
	}, func(c *Contact, v string) {
		for len(c.Emails) <= n {
			c.Emails = append(c.Emails, "")
		}
		c.Emails[n] = v
	}}
}

// csvAddress is a part of the address of a kind. A street may hold several lines: line 1, 2, 3 of it are the lines of its text (0: the whole).
func csvAddress(head, kind string, part func(*PostalAddress) *string, line int) csvCol {
	return csvCol{head, func(c *Contact) string {
		for _, a := range c.Addresses {
			if a.Kind == kind {
				v := *part(&a)
				if line > 1 {
					l := strings.Split(v, "\n")
					if line > len(l) {
						return ""
					}
					return l[line-1]
				}
				return v
			}
		}
		return ""
	}, func(c *Contact, v string) {
		i := slices.IndexFunc(c.Addresses, func(a PostalAddress) bool { return a.Kind == kind })
		if i < 0 {
			c.Addresses = append(c.Addresses, PostalAddress{Kind: kind})
			i = len(c.Addresses) - 1
		}
		p := part(&c.Addresses[i])
		if line > 1 && strings.TrimSpace(v) == "" {
			return // a street line with nothing in it adds nothing
		}
		if line > 1 && *p != "" {
			*p += "\n" + v
		} else {
			*p = v
		}
	}}
}

func csvStreet(a *PostalAddress) *string  { return &a.Street }
func csvPostal(a *PostalAddress) *string  { return &a.PostalCode }
func csvCity(a *PostalAddress) *string    { return &a.City }
func csvState(a *PostalAddress) *string   { return &a.State }
func csvCountry(a *PostalAddress) *string { return &a.Country }

func csvSite(head, kind string) csvCol {
	return csvCol{head, func(c *Contact) string {
		for _, s := range c.Sites {
			if s.Kind == kind {
				return s.URL
			}
		}
		return ""
	}, func(c *Contact, v string) {
		if i := slices.IndexFunc(c.Sites, func(s Site) bool { return s.Kind == kind }); i >= 0 {
			c.Sites[i].URL = v
		} else {
			c.Sites = append(c.Sites, Site{Kind: kind, URL: v})
		}
	}}
}

// csvDate is a date of a kind, whole (YYYY-MM-DD, or --MM-DD without the year), as Zimbra writes it.
func csvDate(head, kind string) csvCol {
	return csvCol{head, func(c *Contact) string {
		for _, d := range c.Dates {
			if d.Kind == kind {
				return d.Date
			}
		}
		return ""
	}, func(c *Contact, v string) {
		if _, _, _, ok := splitDate(v); !ok {
			return // a date the front does not read is left aside
		}
		setDate(c, kind, v)
	}}
}

func setDate(c *Contact, kind, v string) {
	if i := slices.IndexFunc(c.Dates, func(d ContactDate) bool { return d.Kind == kind }); i >= 0 {
		c.Dates[i].Date = v
	} else {
		c.Dates = append(c.Dates, ContactDate{Kind: kind, Date: v})
	}
}

// splitDate reads YYYY-MM-DD or --MM-DD.
func splitDate(v string) (y, m, d string, ok bool) {
	num := func(s string) (int, bool) {
		n := 0
		for _, r := range s {
			if r < '0' || r > '9' {
				return 0, false
			}
			n = n*10 + int(r-'0')
		}
		return n, s != ""
	}
	var ms, ds string
	switch {
	case len(v) == 10 && v[4] == '-' && v[7] == '-':
		if _, good := num(v[:4]); !good {
			return "", "", "", false
		}
		y, ms, ds = v[:4], v[5:7], v[8:]
	case len(v) == 7 && strings.HasPrefix(v, "--") && v[4] == '-':
		ms, ds = v[2:4], v[5:]
	default:
		return "", "", "", false
	}
	mm, ok1 := num(ms)
	dd, ok2 := num(ds)
	if !ok1 || !ok2 || mm < 1 || mm > 12 || dd < 1 || dd > 31 {
		return "", "", "", false
	}
	return y, ms, ds, true
}

// csvBirth is Thunderbird's year, month and day, in three columns: part 0, 1 or 2.
func csvBirth(head string, part int) csvCol {
	return csvCol{head, func(c *Contact) string {
		for _, d := range c.Dates {
			if d.Kind == "birthday" {
				y, m, dd, _ := splitDate(d.Date)
				return []string{y, m, dd}[part]
			}
		}
		return ""
	}, func(c *Contact, v string) {
		// The server writes the whole date in the first of the three columns: a cell that is a date is the birthday.
		if _, _, _, ok := splitDate(strings.TrimSpace(v)); ok {
			setDate(c, "birthday", strings.TrimSpace(v))
			return
		}
		// The three cells come one after the other: they are kept in a date written « Y|M|D » that fixBirth settles.
		parts := []string{"", "", ""}
		if i := slices.IndexFunc(c.Dates, func(d ContactDate) bool { return d.Kind == "birthday" }); i >= 0 {
			if p := strings.Split(c.Dates[i].Date, "|"); len(p) == 3 {
				parts = p
			}
		}
		parts[part] = strings.TrimSpace(v)
		setDate(c, "birthday", strings.Join(parts, "|"))
	}}
}

// fixBirth turns a birthday read in three cells into a date, or drops it when the month or the day is missing or wrong.
func fixBirth(c *Contact) {
	out := c.Dates[:0]
	for _, d := range c.Dates {
		p := strings.Split(d.Date, "|")
		if len(p) != 3 {
			out = append(out, d)
			continue
		}
		var y, m, dd int
		_, _ = fmt.Sscanf(p[0], "%d", &y)
		_, e1 := fmt.Sscanf(p[1], "%d", &m)
		_, e2 := fmt.Sscanf(p[2], "%d", &dd)
		switch {
		case e1 != nil || e2 != nil || m < 1 || m > 12 || dd < 1 || dd > 31:
		case y >= 1000 && y <= 9999:
			d.Date = fmt.Sprintf("%04d-%02d-%02d", y, m, dd)
			out = append(out, d)
		default:
			d.Date = fmt.Sprintf("--%02d-%02d", m, dd)
			out = append(out, d)
		}
	}
	c.Dates = out
}

func csvF(head string, p func(*Contact) *string) csvCol { return csvField(head, p) }

func csvFirst(c *Contact) *string   { return &c.FirstName }
func csvLast(c *Contact) *string    { return &c.NameFamily }
func csvFull(c *Contact) *string    { return &c.NameFull }
func csvPrefix(c *Contact) *string  { return &c.Prefix }
func csvMiddle(c *Contact) *string  { return &c.Middle }
func csvSuffix(c *Contact) *string  { return &c.Suffix }
func csvMaiden(c *Contact) *string  { return &c.Maiden }
func csvNick(c *Contact) *string    { return &c.Nickname }
func csvCompany(c *Contact) *string { return &c.Company }
func csvDept(c *Contact) *string    { return &c.Service }
func csvJob(c *Contact) *string     { return &c.Position }
func csvNotes(c *Contact) *string   { return &c.Notes }

// addressCols are the five columns of the addresses of a kind, with the heads the format gives them: street, city, state, postal code, country.
func addressCols(kind string, heads [5]string) []csvCol {
	return []csvCol{csvAddress(heads[0], kind, csvStreet, 0), csvAddress(heads[1], kind, csvCity, 0), csvAddress(heads[2], kind, csvState, 0),
		csvAddress(heads[3], kind, csvPostal, 0), csvAddress(heads[4], kind, csvCountry, 0)}
}

func zimbraColumns() []csvCol {
	cols := []csvCol{csvF("firstName", csvFirst), csvF("lastName", csvLast), csvF("middleName", csvMiddle), csvF("namePrefix", csvPrefix), csvF("nameSuffix", csvSuffix),
		csvF("maidenName", csvMaiden), csvF("nickname", csvNick), csvF("fullName", csvFull), csvF("company", csvCompany), csvF("department", csvDept),
		csvF("jobTitle", csvJob), csvEmail("email", 0)}
	for n := 2; n <= 5; n++ {
		cols = append(cols, csvEmail(fmt.Sprintf("email%d", n), n-1))
	}
	for _, k := range PhoneKinds {
		cols = append(cols, csvPhone(k, k))
	}
	for _, k := range AddressKinds {
		cols = append(cols, addressCols(k, [5]string{k + "Street", k + "City", k + "State", k + "PostalCode", k + "Country"})...)
	}
	for _, k := range SiteKinds {
		cols = append(cols, csvSite(k, k))
	}
	return append(cols, csvDate("birthday", "birthday"), csvDate("anniversary", "anniversary"), csvF("notes", csvNotes))
}

// csvPhoneLike says a cell is a telephone number, which may start with + or -: it is not a formula.
func csvPhoneLike(v string) bool {
	if v == "" {
		return false
	}
	for i, r := range v {
		switch {
		case r >= '0' && r <= '9', r == ' ', r == '(', r == ')', r == '.', r == '-', r == '/':
		case r == '+' && i == 0:
		default:
			return false
		}
	}
	return true
}

// csvSafe keeps a spreadsheet from running a cell as a formula (a cell that starts with = + - @ or a control character): an apostrophe in front,
// which the front takes off when it reads its own file. A telephone number is no formula.
func csvSafe(v string) string {
	if v == "" || csvPhoneLike(v) {
		return v
	}
	switch v[0] {
	case '=', '+', '-', '@', '\t', '\r':
		return "'" + v
	}
	return v
}

// csvUnsafe takes off the apostrophe csvSafe put.
func csvUnsafe(v string) string {
	if len(v) > 1 && v[0] == '\'' && strings.ContainsRune("=+-@\t\r", rune(v[1])) {
		return v[1:]
	}
	return v
}
