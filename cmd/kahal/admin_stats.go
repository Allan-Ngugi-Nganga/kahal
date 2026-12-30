package main

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/Allan-Ngugi-Nganga/kahal/internal/stats"
)

type statsReporter interface {
	Report(ctx context.Context, now time.Time) (stats.Report, error)
}

// adminStatsHandler is mounted on the loopback-only admin listener. The token
// is required at all times; an unset token disables the endpoint entirely.
func adminStatsHandler(token string, reporter statsReporter) http.HandlerFunc {
	token = strings.TrimSpace(token)
	want := sha256.Sum256([]byte(token))
	return func(w http.ResponseWriter, r *http.Request) {
		if token == "" {
			http.NotFound(w, r)
			return
		}
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", http.MethodGet)
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		auth := strings.TrimSpace(r.Header.Get("Authorization"))
		got := ""
		if strings.HasPrefix(auth, "Bearer ") {
			got = strings.TrimSpace(strings.TrimPrefix(auth, "Bearer "))
		}
		sum := sha256.Sum256([]byte(got))
		if subtle.ConstantTimeCompare(sum[:], want[:]) != 1 {
			w.Header().Set("WWW-Authenticate", "Bearer")
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		if reporter == nil {
			w.Header().Set("Content-Type", "application/json")
			http.Error(w, `{"error":"stats unavailable"}`, http.StatusServiceUnavailable)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()
		report, err := reporter.Report(ctx, time.Now())
		if err != nil {
			w.Header().Set("Content-Type", "application/json")
			http.Error(w, `{"error":"stats unavailable"}`, http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		_ = json.NewEncoder(w).Encode(report)
	}
}
