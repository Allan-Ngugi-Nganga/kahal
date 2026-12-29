package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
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
		"Content-Security-Policy":    "default-src 'none'; script-src 'self' https://challenges.cloudflare.com; frame-src https://challenges.cloudflare.com; connect-src 'self' https://challenges.cloudflare.com; style-src 'self'; img-src 'self' data: blob:; font-src 'self'; media-src 'self' blob:; manifest-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'",
		"Strict-Transport-Security":  "max-age=31536000; includeSubDomains",
		"X-Content-Type-Options":     "nosniff",
		"Referrer-Policy":            "no-referrer",
		"Permissions-Policy":         "camera=(), microphone=(self), geolocation=(), payment=()",
		"Cross-Origin-Opener-Policy": "same-origin",
	}
	for key, value := range want {
		if got := rec.Header().Get(key); strings.TrimSpace(got) != value {
			t.Errorf("%s = %q, want %q", key, got, value)
		}
	}
}
