//go:build !linux

package ws

// newLoop returns the standard net-loop fallback used for local development on
// macOS and other non-epoll systems.
func newLoop(s *Server, workers int) pollLoop { return newGoroutineLoop(s) }
