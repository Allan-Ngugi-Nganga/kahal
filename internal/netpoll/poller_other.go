//go:build !linux

// Package netpoll provides a small compatibility stub on non-Linux systems.
// The WebSocket server uses the standard net loop fallback there.
package netpoll

import (
	"errors"
	"time"
)

type Event struct {
	FD  int
	Err bool
	Hup bool
}

type Poller struct{}

func New() (*Poller, error)     { return &Poller{}, nil }
func (p *Poller) Add(int) error { return nil }
func (p *Poller) Del(int) error { return nil }
func (p *Poller) Wait([]Event, time.Duration) (int, error) {
	return 0, errors.New("netpoll: epoll is only available on Linux")
}
func (p *Poller) Close() error { return nil }
