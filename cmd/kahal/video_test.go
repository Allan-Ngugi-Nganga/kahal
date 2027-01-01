package main

import (
	"testing"
	"time"
)

func TestVideoScheduleWindow(t *testing.T) {
	s := videoSchedule{enabled: true, start: 20, end: 23, loc: time.FixedZone("EAT", 3*60*60)}
	cases := []struct {
		hour int
		want bool
	}{{19, false}, {20, true}, {22, true}, {23, false}, {0, false}}
	for _, tc := range cases {
		at := time.Date(2027, 1, 2, tc.hour, 0, 0, 0, s.loc)
		if got := s.open(at); got != tc.want {
			t.Fatalf("hour %d: open=%v want %v", tc.hour, got, tc.want)
		}
	}
	s.always = true
	if !s.open(time.Date(2027, 1, 2, 4, 0, 0, 0, s.loc)) {
		t.Fatal("always should be open")
	}
	s.enabled = false
	if s.open(time.Date(2027, 1, 2, 21, 0, 0, 0, s.loc)) {
		t.Fatal("disabled schedule should be closed")
	}
}
