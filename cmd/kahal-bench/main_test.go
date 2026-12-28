package main

import (
	"testing"
	"time"
)

func TestIntervalForRate(t *testing.T) {
	if got := intervalForRate(2); got != 500*time.Millisecond {
		t.Fatalf("rate 2 = %v", got)
	}
	if got := intervalForRate(0); got != time.Second {
		t.Fatalf("rate 0 fallback = %v", got)
	}
}
