package guard

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"
)

func testGuard(t *testing.T) *Guard {
	t.Helper()
	g, err := New(Config{TurnstileBypass: true, TrustedCIDRs: []string{"127.0.0.1/32"}})
	if err != nil {
		t.Fatal(err)
	}
	return g
}

func TestSanitize(t *testing.T) {
	g := testGuard(t)
	cases := []struct {
		name string
		in   string
		want string
	}{
		{"plain", "hello   world\n", "hello world"},
		{"controls", "a\x00b\x07c\u202ed\u202c", "abcd"},
		{"zalgo trimmed", "a" + strings.Repeat("\u0301", 10) + "b", "a\u0301\u0301b"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := g.Sanitize(tc.in)
			if err != nil {
				t.Fatal(err)
			}
			if got != tc.want {
				t.Fatalf("got %q want %q", got, tc.want)
			}
		})
	}
	for _, bad := range []string{"", "visit https://example.com", "foo.bar", "fuck this", strings.Repeat("a", 281)} {
		if _, err := g.Sanitize(bad); err == nil {
			t.Errorf("Sanitize(%q) accepted", bad)
		}
	}
	if _, err := g.Sanitize(strings.Repeat("é", 280)); err != nil {
		t.Fatalf("280 runes rejected: %v", err)
	}
}

func TestSanitizeErrors(t *testing.T) {
	g := testGuard(t)
	if _, err := g.Sanitize(""); !errors.Is(err, ErrEmpty) {
		t.Errorf("empty = %v", err)
	}
	if _, err := g.Sanitize("check example.com"); !errors.Is(err, ErrLink) {
		t.Errorf("domain = %v", err)
	}
}

func TestAho(t *testing.T) {
	a := NewAho([]string{"foo", "bar", "baz"})
	for _, s := range []string{"FOO", "xxbarxx", "baz"} {
		if !a.Match(s) {
			t.Errorf("Match(%q) = false", s)
		}
	}
	for _, s := range []string{"hello", "fo", "bazooka"} {
		if s == "bazooka" {
			continue // contains baz, which is intentionally matched
		}
		if a.Match(s) {
			t.Errorf("Match(%q) = true", s)
		}
	}
}

func TestAdaptiveRateLimiter(t *testing.T) {
	l := NewRateLimiter()
	now := time.Unix(1000, 0)
	if !l.Allow("k", now, 1) {
		t.Fatal("first message should be allowed")
	}
	if l.Allow("k", now.Add(500*time.Millisecond), 1) {
		t.Fatal("500ms should be within the 2s cooldown")
	}
	if !l.Allow("k", now.Add(2*time.Second), 1) {
		t.Fatal("2s should refill at low rate")
	}
	// At 25 msg/s the cooldown becomes 5s.
	if !l.Allow("k2", now, 25) {
		t.Fatal("first k2 call should be allowed")
	}
	if l.Allow("k2", now.Add(3*time.Second), 25) {
		t.Fatal("3s should not refill at 25 msg/s")
	}
	if !l.Allow("k2", now.Add(5*time.Second), 25) {
		t.Fatal("5s should refill at 25 msg/s")
	}
	// At 60+ msg/s it becomes 10s.
	if !l.Allow("k3", now, 65) {
		t.Fatal("first k3 call should be allowed")
	}
	if l.Allow("k3", now.Add(9*time.Second), 65) {
		t.Fatal("9s should not refill at 65 msg/s")
	}
	if !l.Allow("k3", now.Add(10*time.Second), 65) {
		t.Fatal("10s should refill at 65 msg/s")
	}
}

func TestShadowMute(t *testing.T) {
	g := testGuard(t)
	now := time.Unix(1000, 0)
	g.RecordMessage(42, "owner")
	for i := 0; i < 4; i++ {
		if g.Flag(42, "reporter-"+string(rune('a'+i)), now) {
			t.Fatal("muted after fewer than 5 distinct flags")
		}
	}
	if g.IsMuted("owner", now) {
		t.Fatal("muted after 4 flags")
	}
	if !g.Flag(42, "reporter-e", now) {
		t.Fatal("fifth distinct flag should mute owner")
	}
	if !g.IsMuted("owner", now.Add(time.Minute)) {
		t.Fatal("owner should be muted")
	}
	if g.IsMuted("owner", now.Add(11*time.Minute)) {
		t.Fatal("mute should expire after 10m")
	}
}

func TestIdentityCountryAndHMACKey(t *testing.T) {
	g := testGuard(t)
	h := http.Header{}
	h.Set("CF-IPCountry", "ke")
	h.Set("X-Forwarded-For", "203.0.113.9")
	key, country := g.Identity("127.0.0.1:1234", h)
	if country != "KE" {
		t.Fatalf("country = %q, want KE", country)
	}
	if len(key) != 64 || strings.Contains(key, "203.0.113.9") {
		t.Fatalf("key = %q", key)
	}
	key2, _ := g.Identity("127.0.0.1:9999", h)
	if key != key2 {
		t.Fatal("key should derive from client IP, not proxy port")
	}
	h2 := http.Header{}
	h2.Set("CF-IPCountry", "US")
	_, country = g.Identity("198.51.100.7:1111", h2)
	if country != "XX" {
		t.Fatalf("untrusted country = %q, want XX", country)
	}
}

func TestTurnstileBypass(t *testing.T) {
	g := testGuard(t)
	if err := g.VerifyTurnstile(context.Background(), ""); err != nil {
		t.Fatalf("bypass rejected: %v", err)
	}
}

func BenchmarkAhoMatch(b *testing.B) {
	a := NewAho(defaultBlocked)
	text := "a perfectly normal message about local-first systems and Go tooling"
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		a.Match(text)
	}
}
