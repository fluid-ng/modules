// SPDX-License-Identifier: AGPL-3.0-or-later

package mail

import (
	"context"
	netmail "net/mail"
	"strings"
	"time"
)

// The server's calendar resources: its rooms and its equipment (zimbraCalResType), invited to an
// event as Classic does (ZmApptEditView, ZmAttendeePicker). A resource answers by itself
// (zimbraCalResAutoAcceptDecline): it accepts, or declines when it is busy.
const (
	ResourceRoom      = "Location"
	ResourceEquipment = "Equipment"
)

// Resource is one of them, as the directory describes it.
type Resource struct {
	Email, Name, Kind           string
	Capacity                    int // rooms: 0 when unknown
	Site, Building, Floor, Note string
}

// Label is its name, else its address.
func (r Resource) Label() string {
	if r.Name != "" {
		return r.Name
	}
	return r.Email
}

// ResourceSearch is what Classic's « Rechercher emplacements » takes: every given field must
// match, the capacity as a minimum.
type ResourceSearch struct {
	Kind                        string
	Name, Site, Building, Floor string
	Capacity                    int
}

// ResourceSettings is what the class of service allows. Rooms need the directory
// (zimbraFeatureGalEnabled), equipment the group calendar too (zimbraFeatureGroupCalendarEnabled);
// DoubleBooking lets an event keep a resource that is busy
// (zimbraCalendarResourceDoubleBookingAllowed), which Classic asks to confirm.
type ResourceSettings struct {
	Rooms, Equipment, DoubleBooking bool
}

// Conflict is an occurrence of an event for which resources are not free.
type Conflict struct {
	Start time.Time
	Busy  []string // their addresses
}

// Resources finds and checks them.
type Resources interface {
	ResourceSettings(ctx context.Context) (ResourceSettings, error)
	// SearchResources gives at most fifty, and says whether there are more.
	SearchResources(ctx context.Context, q ResourceSearch) ([]Resource, bool, error)
	// ResourceConflicts lists the occurrences of the event, until the given time, where one of
	// the addresses is not free; the event itself does not count (CheckRecurConflicts).
	ResourceConflicts(ctx context.Context, e Event, addresses []string, until time.Time) ([]Conflict, error)
}

// ConflictHorizon is how far the occurrences of a series are checked: four of its periods, as
// Classic does (ZmTimeSuggestionPrefDialog.DEFAULT_NUM_RECURRENCE), up to its last day; a single
// event, to its end.
func ConflictHorizon(e Event) time.Time {
	n := 4 * max(1, e.Interval)
	var end time.Time
	switch e.Frequence {
	case "":
		return e.End
	case "DAI":
		end = e.Start.AddDate(0, 0, n)
	case "WEE":
		end = e.Start.AddDate(0, 0, 7*n)
	case "MON":
		end = e.Start.AddDate(0, n, 0)
	default:
		end = e.Start.AddDate(n, 0, 0)
	}
	if !e.EndSeries.IsZero() && e.EndSeries.AddDate(0, 0, 1).Before(end) {
		end = e.EndSeries.AddDate(0, 0, 1)
	}
	return end
}

// PlaceOf writes the location as Classic does: each room as an address, then what was typed, the
// whole separated by « ; » (ZmAddressInputField.getValue). Classic tells a room from equipment by
// finding it there.
func PlaceOf(rooms []Participant, typed string) string {
	var parts []string
	for _, p := range rooms {
		parts = append(parts, (&netmail.Address{Name: p.Name, Address: p.Email}).String())
	}
	if typed = strings.TrimSpace(typed); typed != "" {
		parts = append(parts, typed)
	}
	return strings.Join(parts, "; ")
}

// TypedPlace is the location without the rooms it names: what a person typed.
func TypedPlace(place string, rooms []Participant) string {
	var kept []string
	for _, part := range strings.Split(place, ";") {
		part = strings.TrimSpace(part)
		if part == "" || namesRoom(part, rooms) {
			continue
		}
		kept = append(kept, part)
	}
	return strings.Join(kept, "; ")
}

func namesRoom(part string, rooms []Participant) bool {
	a, err := netmail.ParseAddress(part)
	for _, r := range rooms {
		if err == nil && strings.EqualFold(a.Address, r.Email) || strings.EqualFold(part, r.Email) || r.Name != "" && part == r.Name {
			return true
		}
	}
	return false
}

// IsRoom says whether a resource is a room: Classic's rule, the location names it.
func IsRoom(place string, p Participant) bool {
	low := strings.ToLower(place)
	return strings.Contains(low, strings.ToLower(p.Email)) || p.Name != "" && strings.Contains(place, p.Name)
}

// People are the guests that are persons.
func (e Event) People() []Participant {
	var out []Participant
	for _, p := range e.Participants {
		if p.Resource == "" {
			out = append(out, p)
		}
	}
	return out
}

// Rooms are the rooms it holds.
func (e Event) Rooms() []Participant { return e.resources(ResourceRoom) }

// Equipment is the equipment it holds.
func (e Event) Equipment() []Participant { return e.resources(ResourceEquipment) }

func (e Event) resources(kind string) []Participant {
	var out []Participant
	for _, p := range e.Participants {
		if p.Resource == kind {
			out = append(out, p)
		}
	}
	return out
}

// ResourceAddresses are the addresses of its resources, to check them.
func (e Event) ResourceAddresses() []string {
	var out []string
	for _, p := range e.Participants {
		if p.Resource != "" {
			out = append(out, p.Email)
		}
	}
	return out
}

// PlaceLabel is the location to display: each room by its name, as Classic shows its bubbles.
func PlaceLabel(place string) string {
	var out []string
	for _, part := range strings.Split(place, ";") {
		if part = strings.TrimSpace(part); part == "" {
			continue
		}
		if a, err := netmail.ParseAddress(part); err == nil && strings.Contains(part, "<") {
			part = a.Address
			if a.Name != "" {
				part = a.Name
			}
		}
		out = append(out, part)
	}
	return strings.Join(out, "; ")
}
