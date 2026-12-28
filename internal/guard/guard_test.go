package guard

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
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

func TestIdentityIgnoresSpoofedLeftmostXFF(t *testing.T) {
	g, err := New(Config{TurnstileBypass: true, TrustedCIDRs: []string{"127.0.0.1/32", "172.18.0.0/16"}})
	if err != nil {
		t.Fatal(err)
	}
	a := http.Header{}
	a.Set("X-Forwarded-For", "198.51.100.9, 203.0.113.7, 172.18.0.1")
	b := http.Header{}
	b.Set("X-Forwarded-For", "192.0.2.55, 203.0.113.7, 172.18.0.1")
	ka, _ := g.Identity("127.0.0.1:1234", a)
	kb, _ := g.Identity("127.0.0.1:5678", b)
	if ka != kb {
		t.Fatal("spoofed leftmost XFF changed session key")
	}
	c := http.Header{}
	c.Set("CF-Connecting-IP", "203.0.113.7")
	kc, _ := g.Identity("127.0.0.1:9999", c)
	if kc != ka {
		t.Fatal("CF-Connecting-IP should match the trusted rightmost XFF client")
	}
}

func TestIdentityIgnoresHeadersFromUntrustedPeer(t *testing.T) {
	g := testGuard(t)
	a := http.Header{}
	a.Set("CF-Connecting-IP", "203.0.113.7")
	a.Set("X-Forwarded-For", "198.51.100.9")
	b := http.Header{}
	b.Set("CF-Connecting-IP", "192.0.2.55")
	b.Set("X-Forwarded-For", "192.0.2.99")
	ka, _ := g.Identity("198.51.100.20:1234", a)
	kb, _ := g.Identity("198.51.100.20:9999", b)
	if ka != kb {
		t.Fatal("untrusted peer headers changed session key")
	}
	kc, _ := g.Identity("198.51.100.21:1234", a)
	if kc == ka {
		t.Fatal("different untrusted peers should have different keys")
	}
}
