// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/demo"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// metered is the demo whose conversation costs two calls, as a server's would.
type metered struct{ *demo.Store }

func (c metered) Thread(ctx context.Context, id, folder string) (*mail.Thread, error) {
	if m := mail.MeterOf(ctx); m != nil {
		m.Add("GetConv", 3*time.Millisecond)
		m.Add("GetMsg", 2*time.Millisecond)
	}
	return c.Store.Thread(ctx, id, folder)
}

// Measured, an answer says its calls in Server-Timing and in the log; not measured, nothing.
func TestMeasure(t *testing.T) {
	for _, on := range []bool{true, false} {
		var log bytes.Buffer
		s, err := New(metered{demo.New(time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC))}, "/ng", slog.New(slog.NewTextHandler(&log, nil)))
		if err != nil {
			t.Fatal(err)
		}
		s.UseMeasure(on)
		res, _ := get(t, s.Handler(), "/ng/d/2/m/3", map[string]string{"HX-Request": "true", "HX-Target": "lecture"})
		timing := res.Header.Get("Server-Timing")
		if on && (!strings.HasPrefix(timing, `zimbra;dur=5.0;desc="2: GetConv 3.0, GetMsg 2.0", before-render;dur=`) ||
			!strings.Contains(log.String(), `msg=measure request="GET /ng/d/2/m/3" status=200 calls=2 detail="GetConv 3.0, GetMsg 2.0" zimbra_ms=5`)) {
			t.Errorf("mesuré : %q\n%s", timing, log.String())
		}
		if !on && (timing != "" || strings.Contains(log.String(), "measure")) {
			t.Errorf("non mesuré : %q", timing)
		}
	}
}

// The log gives the path without its query: « ?- » says there was one, as nginx logs it.
func TestMeasureWithoutQuery(t *testing.T) {
	var log bytes.Buffer
	s, err := New(metered{demo.New(time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC))}, "/ng", slog.New(slog.NewTextHandler(&log, nil)))
	if err != nil {
		t.Fatal(err)
	}
	s.UseMeasure(true)
	get(t, s.Handler(), "/ng/recherche?q=temoin-secret", nil)
	get(t, s.Handler(), "/ng/d/2/m/3", map[string]string{"HX-Request": "true", "HX-Target": "lecture"})
	if l := log.String(); strings.Contains(l, "temoin-secret") || !strings.Contains(l, `request="GET /ng/recherche?-"`) ||
		!strings.Contains(l, `request="GET /ng/d/2/m/3" `) {
		t.Errorf("%s", l)
	}
}

// A profile's link is a credential for ten minutes: the log says only that one was asked.
func TestMeasureHidesTheProfileLink(t *testing.T) {
	var log bytes.Buffer
	s, err := New(metered{demo.New(time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC))}, "/ng", slog.New(slog.NewTextHandler(&log, nil)))
	if err != nil {
		t.Fatal(err)
	}
	s.UseMeasure(true)
	get(t, s.Handler(), "/ng/profil/temoin-secret", nil)
	if l := log.String(); strings.Contains(l, "temoin-secret") || !strings.Contains(l, `request="GET /ng/profil/-"`) {
		t.Errorf("%s", l)
	}
}
