// SPDX-License-Identifier: AGPL-3.0-or-later

package console2

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
)

// fakeSettings is the state of the settings that the core holds, which the gestures change as the core does: the retention
// and the age of the cold tier (refused with not_tiered when the store has one tier), the target the backup writes to, the
// targets left and kept, those ready, and the move that the agent carries on. The reading answers from it, so a page read
// after a gesture says what the gesture did. It never says a secret key: it keeps none (a test looks for the ones it was
// given in everything the console wrote).
type fakeSettings struct {
	Retention int
	Cold      *int // nil: a store of one tier

	Bound string   // the target the backup writes to; "": none
	Ready []string // targets whose access the core holds and the backup never wrote to
	Left  []string // targets the backup left, kept
	Known map[string]bool

	// The move: it settles after SettleAfter readings of the settings. With Stuck the binding never changes; with Dead it
	// changes with no line in the journal (the agent died after the commit); with Interrupted it ends in that outcome with
	// no change.
	SettleAfter int
	Stuck       bool
	Dead        bool
	Interrupted bool
	pending     string
	pendingRID  string
	reads       int
	Lines       []string // the lines of the journal, newest first, as JSON
	Seen        []string // the target keys and moves asked, for a test
}

func (s *fakeSettings) access(id string) string {
	return `{"endpoint":"https://s3.example.test","region":"eu","bucket":"b-` + id + `","prefix":"p/","ca":false,"access_key":"AK-` + id + `","secret":true,"changed_at":"2026-12-01T00:00:00Z"}`
}

func (s *fakeSettings) doc() string {
	store := `{"kind":"disk","dir":"/srv/mail","spool":"/srv/spool","s3":null,"cold_days":null,"id":null,"cold_id":null}`
	if s.Cold != nil {
		c, _ := json.Marshal(*s.Cold)
		store = `{"kind":"tiered","dir":"","spool":"/srv/spool","s3":{"bucket":"hot"},"cold_days":` + string(c) + `,"id":"s1","cold_id":"s2"}`
	}
	target := "null"
	if s.Bound != "" {
		target = `{"target":"` + s.Bound + `","key_id":"k-` + s.Bound + `","bound_at":"2026-11-01T00:00:00Z","access":` + s.access(s.Bound) + `}`
	}
	var left, ready []string
	for _, id := range s.Left {
		left = append(left, `{"target":"`+id+`","key_id":"k-`+id+`","bound_at":"2026-01-01T00:00:00Z","left_at":"2026-10-01T00:00:00Z","keep_until":"2027-01-15T00:00:00Z"}`)
	}
	for _, id := range s.Ready {
		ready = append(ready, `{"target":"`+id+`","key_id":"k-`+id+`","access":`+s.access(id)+`}`)
	}
	move := "null"
	if s.pending != "" {
		move = `{"target":"` + s.pending + `","requested_at":"2026-12-17T09:00:00Z"}`
	}
	state := "off"
	if s.Bound != "" {
		state = "on"
	}
	r, _ := json.Marshal(s.Retention)
	return `{"store":` + store + `,"backup":{"state":"` + state + `","target":` + target + `,"targets":[` + strings.Join(left, ",") + `],"ready":[` + strings.Join(ready, ",") +
		`],"key_file_id":"kf","retention_days":` + string(r) + `,"effective_days":` + string(r) + `,"until":null,"beat":{"at":null,"first_left":0,"down_since":null,"down_kind":""},` +
		`"move_request":` + move + `},"db_backup":{}}`
}

func (s *fakeSettings) settle() {
	if s.pending == "" || s.Stuck || s.reads < s.SettleAfter {
		return
	}
	rid, target := s.pendingRID, s.pending
	s.pending, s.pendingRID = "", ""
	if s.Interrupted {
		s.Lines = append([]string{s.end(rid, target, "interrupted")}, s.Lines...)
		return
	}
	if s.Bound != "" {
		s.Left = append(s.Left, s.Bound)
	}
	s.Ready = drop(s.Ready, target)
	s.Left = drop(s.Left, target)
	s.Bound = target
	if !s.Dead {
		s.Lines = append([]string{s.end(rid, target, "ok")}, s.Lines...)
	}
}

func (s *fakeSettings) end(rid, target, outcome string) string {
	return fmt.Sprintf(`{"seq":%d,"at":"2026-12-17T09:01:00Z","actor":"agent","gesture":"backup-move-end","target":"%s","outcome":"%s","request":"%s"}`, 900+len(s.Lines), target, outcome, rid)
}

func drop(l []string, id string) []string {
	var out []string
	for _, x := range l {
		if x != id {
			out = append(out, x)
		}
	}
	return out
}

func has(l []string, id string) bool {
	for _, x := range l {
		if x == id {
			return true
		}
	}
	return false
}

func (s *fakeSettings) refuse(w http.ResponseWriter, status int, code string) bool {
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(map[string]string{"error": code, "message": "in English"})
	return true
}

func (s *fakeSettings) serve(w http.ResponseWriter, r *http.Request, id string, raw []byte) bool {
	var in struct {
		Days      int    `json:"days"`
		Target    string `json:"target"`
		Bucket    string `json:"bucket"`
		AccessKey string `json:"access_key"`
	}
	_ = json.Unmarshal(raw, &in)
	path := r.URL.Path
	switch id {
	case "settings":
		s.reads++
		s.settle()
		w.Write([]byte(s.doc()))
		return true
	case "journal":
		w.Write([]byte(`{"lines":[` + strings.Join(s.Lines, ",") + `],"next":null}`))
		return true
	case "backup-retention":
		if in.Days < 1 || in.Days > 3650 {
			break
		}
		s.Retention = in.Days
		r, _ := json.Marshal(in.Days)
		w.Write([]byte(`{"retention_days":` + string(r) + `,"effective_days":` + string(r) + `,"until":null}`))
		return true
	case "store-cold-days":
		if s.Cold == nil {
			return s.refuse(w, http.StatusConflict, "not_tiered")
		}
		if in.Days < 1 || in.Days > 3650 {
			break
		}
		s.Cold = &in.Days
		r, _ := json.Marshal(in.Days)
		w.Write([]byte(`{"cold_days":` + string(r) + `}`))
		return true
	case "store-keys":
		s.Seen = append(s.Seen, "store-keys:"+in.AccessKey)
		w.Write([]byte(`{"store_id":"s1","tier":"hot","applies":"at the next start"}`))
		return true
	case "backup-target-add":
		t := "t-" + in.Bucket
		if s.Known[t] || t == s.Bound || has(s.Ready, t) || has(s.Left, t) {
			return s.refuse(w, http.StatusConflict, "known_target")
		}
		s.Ready = append(s.Ready, t)
		w.Write([]byte(`{"target":"` + t + `","key_id":"k-` + t + `","new":true,"clock_skew_ms":null}`))
		return true
	case "backup-target-keys":
		t := strings.TrimSuffix(strings.TrimPrefix(path, "/admin/v1/backup/targets/"), "/keys")
		if t != s.Bound && !has(s.Ready, t) && !has(s.Left, t) {
			return s.refuse(w, http.StatusConflict, "no_access")
		}
		s.Seen = append(s.Seen, "target-keys:"+t)
		w.Write([]byte(`{"target":"` + t + `","key_id":"k-` + t + `","new":false,"clock_skew_ms":null}`))
		return true
	case "backup-start":
		if !has(s.Ready, in.Target) {
			return s.refuse(w, http.StatusConflict, "no_access")
		}
		s.Ready = drop(s.Ready, in.Target)
		s.Bound = in.Target
		w.Write([]byte(`{"target":"` + in.Target + `","key_id":"k-` + in.Target + `","state":"on"}`))
		return true
	case "backup-move":
		switch {
		case in.Target == s.Bound:
			return s.refuse(w, http.StatusConflict, "same_target")
		case !has(s.Ready, in.Target) && !has(s.Left, in.Target):
			return s.refuse(w, http.StatusConflict, "no_access")
		case s.pending != "":
			return s.refuse(w, http.StatusConflict, "busy")
		}
		s.pending, s.pendingRID, s.reads = in.Target, r.Header.Get("X-Request-Id"), 0
		s.Seen = append(s.Seen, "move:"+in.Target+":"+s.pendingRID)
		w.WriteHeader(http.StatusAccepted)
		w.Write([]byte(`{"accepted":true,"requested_at":"2026-12-17T09:00:00Z"}`))
		return true
	}
	return false
}
