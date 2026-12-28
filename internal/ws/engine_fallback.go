package ws

import (
	"context"
	"sync"
)

// goroutineLoop is the macOS/local-dev fallback. It still avoids a goroutine
// per idle connection only on Linux; this path is intentionally simple.
type goroutineLoop struct {
	s    *Server
	stop chan struct{}
	once sync.Once
	wg   sync.WaitGroup
}

func newGoroutineLoop(s *Server) *goroutineLoop {
	return &goroutineLoop{s: s, stop: make(chan struct{})}
}

func (l *goroutineLoop) add(c *client) error {
	l.wg.Add(1)
	go func() {
		defer l.wg.Done()
		for {
			select {
			case <-l.stop:
				return
			default:
			}
			if c.closed.Load() {
				return
			}
			l.s.handleReady(c, false)
		}
	}()
	return nil
}

func (l *goroutineLoop) remove(c *client) {}
func (l *goroutineLoop) close()           { l.once.Do(func() { close(l.stop) }) }

func (l *goroutineLoop) run(ctx context.Context) {
	select {
	case <-ctx.Done():
	case <-l.stop:
	}
	l.close()
}
