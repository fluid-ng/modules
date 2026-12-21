// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/fluid-ng/modules/front/internal/i18n"
)

// The time zones offered, as Classic's Préférences › Général: the primary ones of the server's list
// (zm-timezones, conf/timezones.ics, X-ZIMBRA-TZ-PRIMARY), the only ones the server sees as its
// own; then Paris and France overseas, which it also knows. An identifier it did not know would
// leave it in UTC (Util.getAccountTimeZone): the front offers no other. The names are ours.
var timezonesOffered = []struct{ ID, Name string }{
	{"Etc/GMT+12", i18n.Mark("International Date Line West")},
	{"Pacific/Midway", i18n.Mark("Midway Islands, American Samoa")},
	{"America/Adak", i18n.Mark("Aleutian Islands")},
	{"Pacific/Honolulu", i18n.Mark("Hawaii")},
	{"Pacific/Marquesas", i18n.Mark("Marquesas Islands")},
	{"America/Anchorage", i18n.Mark("Alaska")},
	{"America/Los_Angeles", i18n.Mark("Pacific Time (US and Canada)")},
	{"America/Tijuana", i18n.Mark("Baja California")},
	{"America/Denver", i18n.Mark("Mountain Time (US and Canada)")},
	{"America/Fort_Nelson", i18n.Mark("Fort Nelson")},
	{"America/Mazatlan", i18n.Mark("La Paz, Mazatlán")},
	{"America/Phoenix", i18n.Mark("Arizona")},
	{"America/Whitehorse", i18n.Mark("Yukon")},
	{"America/Chicago", i18n.Mark("Central Time (US and Canada)")},
	{"America/Chihuahua", i18n.Mark("Chihuahua")},
	{"America/Guatemala", i18n.Mark("Central America")},
	{"America/Mexico_City", i18n.Mark("Guadalajara, Mexico City, Monterrey")},
	{"America/Regina", i18n.Mark("Saskatchewan")},
	{"Pacific/Easter", i18n.Mark("Easter Island")},
	{"America/Bogota", i18n.Mark("Bogotá, Lima, Quito")},
	{"America/Cancun", i18n.Mark("Cancún, Chetumal")},
	{"America/Grand_Turk", i18n.Mark("Turks and Caicos Islands")},
	{"America/Havana", i18n.Mark("Havana")},
	{"America/Indiana/Indianapolis", i18n.Mark("Indiana (East)")},
	{"America/New_York", i18n.Mark("Eastern Time (US and Canada)")},
	{"America/Port-au-Prince", i18n.Mark("Haiti")},
	{"America/Caracas", i18n.Mark("Caracas")},
	{"America/Cuiaba", i18n.Mark("Cuiabá")},
	{"America/Guyana", i18n.Mark("Georgetown")},
	{"America/Halifax", i18n.Mark("Atlantic Time (Canada)")},
	{"America/Santiago", i18n.Mark("Santiago")},
	{"America/St_Johns", i18n.Mark("Newfoundland")},
	{"America/Araguaina", i18n.Mark("Araguaína")},
	{"America/Argentina/Buenos_Aires", i18n.Mark("Buenos Aires")},
	{"America/Asuncion", i18n.Mark("Asunción")},
	{"America/Bahia", i18n.Mark("Salvador")},
	{"America/Cayenne", i18n.Mark("Cayenne, Fortaleza")},
	{"America/Miquelon", i18n.Mark("Saint Pierre and Miquelon")},
	{"America/Montevideo", i18n.Mark("Montevideo")},
	{"America/Punta_Arenas", i18n.Mark("Punta Arenas")},
	{"America/Sao_Paulo", i18n.Mark("Brasília")},
	{"America/Nuuk", i18n.Mark("Greenland")},
	{"Atlantic/South_Georgia", i18n.Mark("South Georgia")},
	{"Atlantic/Azores", i18n.Mark("Azores")},
	{"Atlantic/Cape_Verde", i18n.Mark("Cape Verde")},
	{"Africa/Casablanca", i18n.Mark("Casablanca")},
	{"Africa/Monrovia", i18n.Mark("Monrovia, Reykjavik")},
	{"Africa/Sao_Tome", i18n.Mark("São Tomé")},
	{"Europe/London", i18n.Mark("Dublin, Edinburgh, Lisbon, London")},
	{"UTC", i18n.Mark("Coordinated Universal Time")},
	{"Africa/Algiers", i18n.Mark("Algiers, West Central Africa")},
	{"Europe/Belgrade", i18n.Mark("Belgrade, Bratislava, Budapest, Ljubljana, Prague")},
	{"Europe/Berlin", i18n.Mark("Amsterdam, Berlin, Bern, Rome, Stockholm, Vienna")},
	{"Europe/Brussels", i18n.Mark("Brussels, Copenhagen, Madrid, Paris")},
	{"Europe/Warsaw", i18n.Mark("Sarajevo, Skopje, Warsaw, Zagreb")},
	{"Africa/Cairo", i18n.Mark("Cairo")},
	{"Africa/Harare", i18n.Mark("Harare, Pretoria")},
	{"Africa/Juba", i18n.Mark("Juba")},
	{"Africa/Khartoum", i18n.Mark("Khartoum")},
	{"Africa/Tripoli", i18n.Mark("Tripoli")},
	{"Africa/Windhoek", i18n.Mark("Windhoek")},
	{"Asia/Beirut", i18n.Mark("Beirut")},
	{"Asia/Gaza", i18n.Mark("Gaza, Hebron")},
	{"Asia/Jerusalem", i18n.Mark("Jerusalem")},
	{"Europe/Athens", i18n.Mark("Athens")},
	{"Europe/Bucharest", i18n.Mark("Bucharest")},
	{"Europe/Chisinau", i18n.Mark("Chișinău")},
	{"Europe/Helsinki", i18n.Mark("Helsinki, Kyiv, Riga, Sofia, Tallinn, Vilnius")},
	{"Europe/Kaliningrad", i18n.Mark("Kaliningrad")},
	{"Africa/Nairobi", i18n.Mark("Nairobi")},
	{"Asia/Amman", i18n.Mark("Amman")},
	{"Asia/Baghdad", i18n.Mark("Baghdad")},
	{"Asia/Damascus", i18n.Mark("Damascus")},
	{"Asia/Kuwait", i18n.Mark("Kuwait, Riyadh")},
	{"Europe/Istanbul", i18n.Mark("Istanbul")},
	{"Europe/Minsk", i18n.Mark("Minsk")},
	{"Europe/Moscow", i18n.Mark("Moscow, Saint Petersburg")},
	{"Europe/Volgograd", i18n.Mark("Volgograd")},
	{"Asia/Tehran", i18n.Mark("Tehran")},
	{"Asia/Baku", i18n.Mark("Baku")},
	{"Asia/Muscat", i18n.Mark("Abu Dhabi, Muscat")},
	{"Asia/Tbilisi", i18n.Mark("Tbilisi")},
	{"Asia/Yerevan", i18n.Mark("Yerevan")},
	{"Europe/Astrakhan", i18n.Mark("Astrakhan, Ulyanovsk")},
	{"Europe/Samara", i18n.Mark("Samara, Izhevsk")},
	{"Europe/Saratov", i18n.Mark("Saratov")},
	{"Indian/Mauritius", i18n.Mark("Port Louis")},
	{"Asia/Kabul", i18n.Mark("Kabul")},
	{"Asia/Almaty", i18n.Mark("Astana, Almaty")},
	{"Asia/Karachi", i18n.Mark("Islamabad, Karachi")},
	{"Asia/Qyzylorda", i18n.Mark("Kyzylorda")},
	{"Asia/Tashkent", i18n.Mark("Tashkent")},
	{"Asia/Yekaterinburg", i18n.Mark("Yekaterinburg")},
	{"Asia/Colombo", i18n.Mark("Sri Jayawardenepura")},
	{"Asia/Kolkata", i18n.Mark("Chennai, Kolkata, Mumbai, New Delhi")},
	{"Asia/Kathmandu", i18n.Mark("Kathmandu")},
	{"Asia/Dhaka", i18n.Mark("Dhaka")},
	{"Asia/Omsk", i18n.Mark("Omsk")},
	{"Asia/Yangon", i18n.Mark("Yangon")},
	{"Asia/Bangkok", i18n.Mark("Bangkok, Hanoi, Jakarta")},
	{"Asia/Barnaul", i18n.Mark("Barnaul, Gorno-Altaysk")},
	{"Asia/Hovd", i18n.Mark("Hovd")},
	{"Asia/Krasnoyarsk", i18n.Mark("Krasnoyarsk")},
	{"Asia/Novosibirsk", i18n.Mark("Novosibirsk")},
	{"Asia/Tomsk", i18n.Mark("Tomsk")},
	{"Asia/Hong_Kong", i18n.Mark("Beijing, Chongqing, Hong Kong, Urumqi")},
	{"Asia/Irkutsk", i18n.Mark("Irkutsk")},
	{"Asia/Kuala_Lumpur", i18n.Mark("Kuala Lumpur")},
	{"Asia/Singapore", i18n.Mark("Singapore")},
	{"Asia/Taipei", i18n.Mark("Taipei")},
	{"Asia/Ulaanbaatar", i18n.Mark("Ulaanbaatar")},
	{"Australia/Perth", i18n.Mark("Perth")},
	{"Australia/Eucla", i18n.Mark("Eucla")},
	{"Asia/Chita", i18n.Mark("Chita")},
	{"Asia/Pyongyang", i18n.Mark("Pyongyang")},
	{"Asia/Seoul", i18n.Mark("Seoul")},
	{"Asia/Tokyo", i18n.Mark("Osaka, Sapporo, Tokyo")},
	{"Asia/Yakutsk", i18n.Mark("Yakutsk")},
	{"Australia/Adelaide", i18n.Mark("Adelaide")},
	{"Australia/Darwin", i18n.Mark("Darwin")},
	{"Asia/Vladivostok", i18n.Mark("Vladivostok")},
	{"Australia/Brisbane", i18n.Mark("Brisbane")},
	{"Australia/Hobart", i18n.Mark("Hobart")},
	{"Australia/Sydney", i18n.Mark("Canberra, Melbourne, Sydney")},
	{"Pacific/Guam", i18n.Mark("Guam, Port Moresby")},
	{"Australia/Lord_Howe", i18n.Mark("Lord Howe Island")},
	{"Asia/Magadan", i18n.Mark("Magadan")},
	{"Asia/Sakhalin", i18n.Mark("Sakhalin")},
	{"Asia/Srednekolymsk", i18n.Mark("Chokurdakh")},
	{"Pacific/Bougainville", i18n.Mark("Bougainville")},
	{"Pacific/Guadalcanal", i18n.Mark("Solomon Islands")},
	{"Pacific/Norfolk", i18n.Mark("Norfolk Island")},
	{"Asia/Kamchatka", i18n.Mark("Anadyr, Petropavlovsk-Kamchatsky")},
	{"Pacific/Auckland", i18n.Mark("Auckland, Wellington")},
	{"Pacific/Fiji", i18n.Mark("Fiji")},
	{"Pacific/Chatham", i18n.Mark("Chatham Islands")},
	{"Pacific/Apia", i18n.Mark("Samoa")},
	{"Pacific/Tongatapu", i18n.Mark("Nukuʻalofa")},
	{"Pacific/Kiritimati", i18n.Mark("Kiritimati")},
	// Known to the server, though not primary.
	{"Europe/Paris", i18n.Mark("Paris")},
	{"America/Guadeloupe", i18n.Mark("Guadeloupe")},
	{"America/Martinique", i18n.Mark("Martinique")},
	{"Indian/Reunion", i18n.Mark("Réunion")},
	{"Indian/Mayotte", i18n.Mark("Mayotte")},
	{"Pacific/Noumea", i18n.Mark("Nouméa")},
	{"Pacific/Tahiti", i18n.Mark("Tahiti")},
	{"Pacific/Wallis", i18n.Mark("Wallis and Futuna")},
}

// TimezoneChoice is an entry of the list: « UTC+01:00 · Bruxelles, Copenhague, Madrid, Paris ».
type TimezoneChoice struct {
	ID, Label string
	Selected  bool
	offset    int // standard, in seconds: the list goes from west to east, as Classic's
}

// standardOffset is a zone's offset outside summer time: the smaller of January's and July's,
// whichever hemisphere has its summer. False when the zone cannot be loaded.
func standardOffset(id string, year int) (int, bool) {
	loc, err := time.LoadLocation(id)
	if err != nil {
		return 0, false
	}
	_, jan := time.Date(year, 1, 1, 12, 0, 0, 0, loc).Zone()
	_, jul := time.Date(year, 7, 1, 12, 0, 0, 0, loc).Zone()
	return min(jan, jul), true
}

// offsetLabel writes it as « UTC+05:30 », « UTC−03:00 » (a minus sign), « UTC+00:00 ».
func offsetLabel(seconds int) string {
	sign := "+"
	if seconds < 0 {
		sign, seconds = "−", -seconds
	}
	return fmt.Sprintf("UTC%s%02d:%02d", sign, seconds/3600, seconds%3600/60)
}

// timezoneChoices is the list, the account's zone selected. A zone the list does not have, set
// elsewhere, is added as it is, so that saving untouched keeps it.
func timezoneChoices(l *i18n.Lang, current string, now time.Time) []TimezoneChoice {
	var out []TimezoneChoice
	add := func(id, name string) {
		name = l.T(name)
		c := TimezoneChoice{ID: id, Label: name, Selected: id == current}
		if off, ok := standardOffset(id, now.Year()); ok {
			c.offset, c.Label = off, offsetLabel(off)+" · "+name
		}
		out = append(out, c)
	}
	for _, z := range timezonesOffered {
		add(z.ID, z.Name)
	}
	if current != "" && !timezoneOffered(current) {
		add(current, current)
	}
	slices.SortStableFunc(out, func(a, b TimezoneChoice) int {
		return cmp.Or(cmp.Compare(a.offset, b.offset), cmp.Compare(a.Label, b.Label))
	})
	return out
}

func timezoneOffered(id string) bool {
	return slices.ContainsFunc(timezonesOffered, func(z struct{ ID, Name string }) bool { return z.ID == id })
}

// zoneInUse is the account's time zone as the card shows it: the one it has; for an account that has none, the one the pages are read
// in, so that the card selects it and saving untouched writes what the person saw, not the first of the list.
func (s *Server) zoneInUse(ctx context.Context) (string, error) {
	id, err := s.store.TimezoneID(ctx)
	if err != nil || id != "" {
		return id, err
	}
	if n := s.store.Timezone(ctx).String(); n != "Local" {
		return n, nil
	}
	return "", nil
}
