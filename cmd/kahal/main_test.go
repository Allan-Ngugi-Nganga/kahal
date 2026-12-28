package main

import (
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
