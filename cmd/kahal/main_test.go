package main

import (
	"context"
	"encoding/json"
	"html/template"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Allan-Ngugi-Nganga/kahal/internal/stats"
	"github.com/Allan-Ngugi-Nganga/kahal/web"
)

func TestValidateLoopback(t *testing.T) {
	for _, ok := range []string{"127.0.0.1:6060", "localhost:6060", "[::1]:6060"} {
		if err := validateLoopback(ok); err != nil {
			t.Errorf("%q rejected: %v", ok, err)
		}
	}
	for _, bad := range []string{"0.0.0.0:6060", ":6060", "192.0.2.1:6060", "not-an-address"} {
		if err := validateLoopback(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestCountriesString(t *testing.T) {
	if got := countriesString(nil); got != "none connected" {
		t.Fatalf("empty = %q", got)
	}
	got := countriesString(map[string]int{"US": 12, "KE": 14, "DE": 3})
	if !strings.HasPrefix(got, "KE 14, US 12, DE 3") {
		t.Fatalf("countries = %q", got)
	}
}

func TestSecurityHeadersOnEveryResponse(t *testing.T) {
	h := securityHeaders(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "nope", http.StatusForbidden)
	}))
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d", rec.Code)
	}
	want := map[string]string{
		"Content-Security-Policy":    "default-src 'none'; script-src 'self' https://challenges.cloudflare.com https://static.cloudflareinsights.com; frame-src https://challenges.cloudflare.com; connect-src 'self' https://challenges.cloudflare.com https://cloudflareinsights.com; style-src 'self'; img-src 'self' data: blob:; font-src 'self'; media-src 'self' blob:; manifest-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'",
		"Strict-Transport-Security":  "max-age=31536000; includeSubDomains",
		"X-Content-Type-Options":     "nosniff",
		"Referrer-Policy":            "no-referrer",
		"Permissions-Policy":         "camera=(self), microphone=(self), geolocation=(), payment=()",
		"Cross-Origin-Opener-Policy": "same-origin",
	}
	for key, value := range want {
		if got := rec.Header().Get(key); strings.TrimSpace(got) != value {
			t.Errorf("%s = %q, want %q", key, got, value)
		}
	}
}

func TestSupportPageSecurityHeadersAndSponsor(t *testing.T) {
	tmpl, err := template.ParseFS(web.FS, "support.html")
	if err != nil {
		t.Fatal(err)
	}
	headers := map[string]string{
		"Content-Security-Policy":    "default-src 'none'; script-src 'self' https://challenges.cloudflare.com https://static.cloudflareinsights.com; frame-src https://challenges.cloudflare.com; connect-src 'self' https://challenges.cloudflare.com https://cloudflareinsights.com; style-src 'self'; img-src 'self' data: blob:; font-src 'self'; media-src 'self' blob:; manifest-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'",
		"Strict-Transport-Security":  "max-age=31536000; includeSubDomains",
		"X-Content-Type-Options":     "nosniff",
		"Referrer-Policy":            "no-referrer",
		"Permissions-Policy":         "camera=(self), microphone=(self), geolocation=(), payment=()",
		"Cross-Origin-Opener-Policy": "same-origin",
	}
	request := func(data supportData) *httptest.ResponseRecorder {
		h := securityHeaders(serveSupport(tmpl, data))
		req := httptest.NewRequest(http.MethodGet, "/support", nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	empty := request(supportData{})
	if empty.Code != http.StatusOK {
		t.Fatalf("support status = %d", empty.Code)
	}
	if !strings.Contains(empty.Body.String(), "Support Kahal") {
		t.Fatal("support title missing")
	}
	if strings.Contains(empty.Body.String(), "Sponsored by") {
		t.Fatal("sponsor section rendered without config")
	}
	for key, want := range headers {
		if got := empty.Header().Get(key); strings.TrimSpace(got) != want {
			t.Errorf("%s = %q, want %q", key, got, want)
		}
	}

	sponsored := request(supportData{Sponsor: sponsorConfig{
		Name:    "Acme Sponsor",
		URL:     "https://example.com/sponsor",
		LogoURL: "/static/sponsors/acme.png",
	}})
	body := sponsored.Body.String()
	if sponsored.Code != http.StatusOK {
		t.Fatalf("sponsored support status = %d", sponsored.Code)
	}
	for _, want := range []string{"Sponsored by", "Acme Sponsor", "/static/sponsors/acme.png", `rel="sponsored noopener noreferrer"`} {
		if !strings.Contains(body, want) {
			t.Errorf("sponsored support page missing %q", want)
		}
	}
}

func TestSponsorFromEnv(t *testing.T) {
	t.Setenv("KAHAL_SPONSOR_NAME", "")
	t.Setenv("KAHAL_SPONSOR_URL", "")
	t.Setenv("KAHAL_SPONSOR_LOGO", "")
	if got := sponsorFromEnv(); got.Name != "" || got.URL != "" || got.LogoURL != "" {
		t.Fatalf("empty sponsor = %+v", got)
	}

	t.Setenv("KAHAL_SPONSOR_NAME", "Acme")
	t.Setenv("KAHAL_SPONSOR_URL", "https://example.com")
	t.Setenv("KAHAL_SPONSOR_LOGO", "web/static/sponsors/acme.png")
	got := sponsorFromEnv()
	if got.Name != "Acme" || got.URL != "https://example.com" || got.LogoURL != "/static/sponsors/acme.png" {
		t.Fatalf("sponsor = %+v", got)
	}
}

type fakeStatsReporter struct {
	report stats.Report
	err    error
}

func (f fakeStatsReporter) Report(context.Context, time.Time) (stats.Report, error) {
	return f.report, f.err
}

func TestAdminStatsHandlerAuthAndJSON(t *testing.T) {
	rep := fakeStatsReporter{report: stats.Report{
		GeneratedAt: "2026-12-30T12:00:00Z",
		Today:       stats.DayStats{Date: "2026-12-30", LandingViews: 7, QueueJoins: 4, PairsFormed: 2, CountriesSeen: 3},
		Yesterday:   stats.DayStats{Date: "2026-12-29", LandingViews: 1},
		Last7Days:   []stats.DayStats{{Date: "2026-12-30", LandingViews: 7}},
		HourlyEAT:   map[string]map[string]stats.HourBucket{"2026-12-30": {"20": {QueueJoins: 4, PairsFormed: 2}}},
	}}
	h := adminStatsHandler("s3cret", rep)
	call := func(method, auth string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, "/admin/stats", nil)
		if auth != "" {
			req.Header.Set("Authorization", auth)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}
	if rec := call(http.MethodGet, ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("no auth = %d", rec.Code)
	}
	if rec := call(http.MethodGet, "Bearer wrong"); rec.Code != http.StatusUnauthorized {
		t.Fatalf("wrong auth = %d", rec.Code)
	}
	if rec := call(http.MethodPost, "Bearer s3cret"); rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("post = %d", rec.Code)
	}
	rec := call(http.MethodGet, "Bearer s3cret")
	if rec.Code != http.StatusOK {
		t.Fatalf("authorized = %d body=%s", rec.Code, rec.Body.String())
	}
	var got stats.Report
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Today.LandingViews != 7 || got.Today.QueueJoins != 4 || got.Today.CountriesSeen != 3 ||
		got.HourlyEAT["2026-12-30"]["20"].PairsFormed != 2 {
		t.Fatalf("response = %+v", got)
	}

	disabled := adminStatsHandler("", rep)
	req := httptest.NewRequest(http.MethodGet, "/admin/stats", nil)
	rec = httptest.NewRecorder()
	disabled.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("disabled = %d", rec.Code)
	}
	unavailable := adminStatsHandler("s3cret", nil)
	req = httptest.NewRequest(http.MethodGet, "/admin/stats", nil)
	req.Header.Set("Authorization", "Bearer s3cret")
	rec = httptest.NewRecorder()
	unavailable.ServeHTTP(rec, req)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("unavailable = %d", rec.Code)
	}
}

func TestStaticAssetsUseLongCacheHeaders(t *testing.T) {
	for _, name := range []string{"style.css", "app.js", "static/content.css", "static/i18n.js"} {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/static/", nil)
		asset(name, "text/plain")(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("%s status = %d", name, w.Code)
		}
		if got := w.Header().Get("Cache-Control"); got != "public, max-age=31536000, immutable" {
			t.Fatalf("%s Cache-Control = %q", name, got)
		}
	}
}
