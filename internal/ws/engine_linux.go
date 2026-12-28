//go:build linux

package ws

import (
	"context"
	"sync"
	"time"

	"github.com/Allan-Ngugi-Nganga/kahal/internal/netpoll"
)

type epollLoop struct {
	s       *Server
	p       *netpoll.Poller
	workers int
}

func newLoop(s *Server, workers int) pollLoop {
	p, err := netpoll.New()
	if err != nil {
		return newGoroutineLoop(s)
	}
	return &epollLoop{s: s, p: p, workers: workers}
}

func (l *epollLoop) add(c *client) error { return l.p.Add(c.fd) }
func (l *epollLoop) remove(c *client)    { _ = l.p.Del(c.fd) }
func (l *epollLoop) close()              { _ = l.p.Close() }

func (l *epollLoop) run(ctx context.Context) {
	var wg sync.WaitGroup
	for i := 0; i < l.workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			events := make([]netpoll.Event, 64)
			for {
				select {
				case <-ctx.Done():
					return
				default:
				}
				n, err := l.p.Wait(events, 500*time.Millisecond)
				if err != nil {
					if ctx.Err() != nil {
						return
					}
					time.Sleep(5 * time.Millisecond)
					continue
				}
				for i := 0; i < n; i++ {
					c := l.s.clientByFD(events[i].FD)
					if c == nil {
						continue
					}
					l.s.handleReady(c, true)
					if events[i].Hup || events[i].Err {
						l.s.removeClient(c, false)
						continue
					}
					if !c.closed.Load() {
						if err := l.p.Rearm(events[i].FD); err != nil {
							l.s.removeClient(c, false)
						}
					}
				}
			}
		}()
	}
	<-ctx.Done()
	l.close()
	wg.Wait()
}
