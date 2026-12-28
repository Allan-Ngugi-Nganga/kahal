//go:build linux

package netpoll

import (
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestEpollPipeReadiness(t *testing.T) {
	var fds [2]int
	if err := unix.Pipe(fds[:]); err != nil {
		t.Fatal(err)
	}
	defer unix.Close(fds[0])
	defer unix.Close(fds[1])
	p, err := New()
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	if err := p.Add(fds[0]); err != nil {
		t.Fatal(err)
	}
	if _, err := unix.Write(fds[1], []byte("x")); err != nil {
		t.Fatal(err)
	}
	events := make([]Event, 4)
	n, err := p.Wait(events, 200*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	if n == 0 || events[0].FD != fds[0] {
		t.Fatalf("events = %+v", events[:n])
	}
	if err := p.Del(fds[0]); err != nil {
		t.Fatal(err)
	}
}
