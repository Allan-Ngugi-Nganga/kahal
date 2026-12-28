//go:build linux

// Package netpoll is the Linux epoll layer used by the WebSocket server.
package netpoll

import (
	"errors"
	"sync/atomic"
	"time"

	"golang.org/x/sys/unix"
)

type Event struct {
	FD  int
	Err bool
	Hup bool
}

type Poller struct {
	epfd atomic.Int32
}

func New() (*Poller, error) {
	fd, err := unix.EpollCreate1(unix.EPOLL_CLOEXEC)
	if err != nil {
		return nil, err
	}
	p := &Poller{}
	p.epfd.Store(int32(fd))
	return p, nil
}

func (p *Poller) fd() int {
	if p == nil {
		return -1
	}
	return int(p.epfd.Load())
}

const eventMask = unix.EPOLLIN | unix.EPOLLERR | unix.EPOLLHUP | unix.EPOLLRDHUP | unix.EPOLLONESHOT

func (p *Poller) Add(fd int) error {
	// One-shot: an event wakes exactly one worker. After handling, the worker
	// rearms the fd. This avoids level-triggered thundering herds where a
	// second worker tries to read an already drained socket.
	ev := unix.EpollEvent{Events: eventMask, Fd: int32(fd)}
	return unix.EpollCtl(p.fd(), unix.EPOLL_CTL_ADD, fd, &ev)
}

// Rearm enables a one-shot fd after its event was handled.
func (p *Poller) Rearm(fd int) error {
	ev := unix.EpollEvent{Events: eventMask, Fd: int32(fd)}
	return unix.EpollCtl(p.fd(), unix.EPOLL_CTL_MOD, fd, &ev)
}

func (p *Poller) Del(fd int) error {
	return unix.EpollCtl(p.fd(), unix.EPOLL_CTL_DEL, fd, nil)
}

func (p *Poller) Wait(events []Event, timeout time.Duration) (int, error) {
	ms := int(timeout / time.Millisecond)
	if ms < 0 {
		ms = 0
	}
	buf := make([]unix.EpollEvent, len(events))
	n, err := unix.EpollWait(p.fd(), buf, ms)
	if err != nil {
		if errors.Is(err, unix.EINTR) {
			return 0, nil
		}
		return 0, err
	}
	for i := 0; i < n; i++ {
		events[i] = Event{
			FD:  int(buf[i].Fd),
			Err: buf[i].Events&unix.EPOLLERR != 0,
			Hup: buf[i].Events&(unix.EPOLLHUP|unix.EPOLLRDHUP) != 0,
		}
	}
	return n, nil
}

func (p *Poller) Close() error {
	if p == nil {
		return nil
	}
	fd := int(p.epfd.Swap(-1))
	if fd < 0 {
		return nil
	}
	return unix.Close(fd)
}
