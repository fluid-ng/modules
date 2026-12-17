// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// UseMeasure has each answer say what it asked of the mail server and how long it took: in the
// Server-Timing header, which the browser's tools show, and in the log. To measure, not in service.
func (s *Server) UseMeasure(on bool) { s.measure = on }

// measured counts the calls of each request to the mail server (mail.Meter). The header gives
// what was known when the answer began: the calls are made before the page is written.
func (s *Server) measured(next http.Handler) http.Handler {
	if !s.measure {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx, m := mail.WithMeter(r.Context())
		start := time.Now()
		mw := &measuredWriter{ResponseWriter: w, meter: m, start: start, status: http.StatusOK}
		next.ServeHTTP(mw, r.WithContext(ctx))
		calls := m.Calls()
		zimbra, detail := described(calls)
		// The path without its query, which may hold what the user typed: « ?- », as nginx logs it.
		path := r.URL.Path
		if strings.HasPrefix(path, s.prefix+"/profil/") { // a profile's link is a credential (clients.go)
			path = s.prefix + "/profil/-"
		}
		if r.URL.RawQuery != "" {
			path += "?-"
		}
		s.log.Info("measure", "request", r.Method+" "+path, "status", mw.status, "calls", len(calls), "detail", detail,
			"zimbra_ms", zimbra.Milliseconds(), "total_ms", time.Since(start).Milliseconds(), "bytes", mw.size)
	})
}

// described adds the calls' times, and says each one: « GetConv 3.1, GetMsg 2.0 », in milliseconds.
func described(calls []mail.MeterCall) (time.Duration, string) {
	var total time.Duration
	var l []string
	for _, c := range calls {
		total += c.Time
		l = append(l, fmt.Sprintf("%s %.1f", c.Name, ms(c.Time)))
	}
	return total, strings.Join(l, ", ")
}

func ms(d time.Duration) float64 { return float64(d.Microseconds()) / 1000 }

// measuredWriter writes the Server-Timing header before the answer.
type measuredWriter struct {
	http.ResponseWriter
	meter  *mail.Meter
	start  time.Time
	status int
	size   int
	sent   bool
}

func (w *measuredWriter) WriteHeader(code int) {
	if !w.sent {
		w.sent, w.status = true, code
		calls := w.meter.Calls()
		zimbra, detail := described(calls)
		w.Header().Add("Server-Timing", fmt.Sprintf(`zimbra;dur=%.1f;desc="%d: %s", before-render;dur=%.1f`,
			ms(zimbra), len(calls), detail, ms(time.Since(w.start))))
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *measuredWriter) Write(b []byte) (int, error) {
	if !w.sent {
		w.WriteHeader(http.StatusOK)
	}
	n, err := w.ResponseWriter.Write(b)
	w.size += n
	return n, err
}

// Unwrap lets http.ResponseController reach the writer below (Flush, deadlines).
func (w *measuredWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }
