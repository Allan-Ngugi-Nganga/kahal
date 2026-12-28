// Package ws is the epoll-driven WebSocket layer. Connections are registered
// with internal/netpoll; a fixed worker pool reads ready sockets. There is no
// reader goroutine per idle connection on Linux.
package ws

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"math/big"
	"net"
	"net/http"
	"runtime"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/gobwas/ws"
	"github.com/gobwas/ws/wsutil"

	"github.com/Allan-Ngugi-Nganga/kahal/internal/guard"
	"github.com/Allan-Ngugi-Nganga/kahal/internal/hub"
)

const sendQueueSize = 16

type pollLoop interface {
	add(*client) error
	remove(*client)
	run(context.Context)
	close()
}

type Server struct {
	hub   *hub.Hub
	guard *guard.Guard

	workers int
	loop    pollLoop

	mu      sync.RWMutex
	clients map[int]*client

	nextID   atomic.Uint64
	writerIn chan *client
	cleanup  chan *client
	stop     chan struct{}
	stopOnce sync.Once
}

type client struct {
	server *Server
	id     uint64
	conn   net.Conn
	br     *bufio.Reader
	fd     int

	handle     string
	country    string
	sessionKey string

	send   chan []byte
	queued atomic.Int32
	closed atomic.Bool

	readMu     sync.Mutex
	writeMu    sync.Mutex
	removeOnce sync.Once
}

func NewServer(h *hub.Hub, g *guard.Guard, workers int) *Server {
	if h == nil {
		h = hub.New(nil)
	}
	if g == nil {
		// Callers should pass a guard; this keeps tests simple.
		g, _ = guard.New(guard.Config{TurnstileBypass: true})
	}
	if workers <= 0 {
		workers = runtime.GOMAXPROCS(0) * 2
	}
	s := &Server{
		hub: h, guard: g, workers: workers,
		clients:  make(map[int]*client),
		writerIn: make(chan *client, 2048),
		cleanup:  make(chan *client, 512),
		stop:     make(chan struct{}),
	}
	s.loop = newLoop(s, workers)
	for i := 0; i < workers; i++ {
		go s.writerWorker()
	}
	go s.cleanupWorker()
	return s
}

func (s *Server) Run(ctx context.Context) {
	s.loop.run(ctx)
}

func (s *Server) Close() {
	s.Shutdown("server closing")
	s.stopOnce.Do(func() { close(s.stop) })
	s.loop.close()
}

func (c *client) ID() uint64                { return c.id }
func (c *client) Country() string           { return c.country }
func (s *Server) Connections() int          { return s.hub.PeerCount() }
func (s *Server) Countries() map[string]int { return s.hub.Countries() }

// Send enqueues a pre-framed WebSocket packet. A full queue drops the client
// immediately and reports false so the hub can count slow-consumer drops.
func (c *client) Send(frame []byte) bool {
	if c.closed.Load() {
		return false
	}
	select {
	case c.send <- frame:
		if c.queued.CompareAndSwap(0, 1) {
			select {
			case c.server.writerIn <- c:
			default:
			}
		}
		return true
	default:
		c.dropSlow()
		return false
	}
}

func (c *client) dropSlow() {
	if c.closed.CompareAndSwap(false, true) {
		// Do not close the fd here: hub.fanout may hold a shard lock, and
		// closing/reusing the fd before epoll Del can race with a new socket.
		// The cleanup worker removes it from epoll first, then closes it.
		select {
		case c.server.cleanup <- c:
		default:
		}
	}
}

func (c *client) writeRaw(frame []byte) error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if c.closed.Load() {
		return net.ErrClosed
	}
	_ = c.conn.SetWriteDeadline(time.Now().Add(2 * time.Second))
	for len(frame) > 0 {
		n, err := c.conn.Write(frame)
		if err != nil {
			return err
		}
		frame = frame[n:]
	}
	return nil
}

type clientRW struct{ c *client }

func (w clientRW) Read(p []byte) (int, error) {
	if w.c.br != nil {
		return w.c.br.Read(p)
	}
	return w.c.conn.Read(p)
}

func (w clientRW) Write(p []byte) (int, error) {
	if err := w.c.writeRaw(p); err != nil {
		return 0, err
	}
	return len(p), nil
}

func (s *Server) writerWorker() {
	for {
		select {
		case <-s.stop:
			return
		case c := <-s.writerIn:
			for {
				if c.closed.Load() {
					break
				}
				select {
				case frame := <-c.send:
					if err := c.writeRaw(frame); err != nil {
						s.removeClient(c, false)
						goto next
					}
				default:
					c.queued.Store(0)
					if len(c.send) > 0 && c.queued.CompareAndSwap(0, 1) {
						select {
						case s.writerIn <- c:
						default:
						}
					}
					goto next
				}
			}
		next:
		}
	}
}

func (s *Server) cleanupWorker() {
	for {
		select {
		case <-s.stop:
			return
		case c := <-s.cleanup:
			s.removeClient(c, false)
		}
	}
}

// Upgrade is the /ws HTTP handler.
func (s *Server) Upgrade(w http.ResponseWriter, r *http.Request) {
	token := r.URL.Query().Get("token")
	if err := s.guard.VerifyTurnstile(r.Context(), token); err != nil {
		http.Error(w, "turnstile verification failed", http.StatusForbidden)
		return
	}
	sessionKey, country := s.guard.Identity(r.RemoteAddr, r.Header)
	conn, bufrw, _, err := ws.UpgradeHTTP(r, w)
	if err != nil {
		return
	}
	fd, err := socketFD(conn)
	if err != nil {
		_ = conn.Close()
		return
	}
	c := &client{
		server: s, id: s.nextID.Add(1), conn: conn, fd: fd,
		handle: randomHandle(), country: country, sessionKey: sessionKey,
		send: make(chan []byte, sendQueueSize),
	}
	if bufrw != nil {
		c.br = bufrw.Reader
	}
	s.mu.Lock()
	s.clients[fd] = c
	s.mu.Unlock()

	s.sendJSON(c, map[string]any{
		"type": "welcome", "id": c.id, "handle": c.handle, "country": c.country,
	})
	if backlog := s.hub.Join(c); len(backlog) > 0 {
		c.Send(backlog)
	}
	if err := s.loop.add(c); err != nil {
		s.removeClient(c, false)
	}
}

func socketFD(conn net.Conn) (int, error) {
	sc, ok := conn.(syscall.Conn)
	if !ok {
		return 0, fmt.Errorf("ws: connection does not expose a file descriptor")
	}
	raw, err := sc.SyscallConn()
	if err != nil {
		return 0, err
	}
	var fd int
	var cerr error
	if err := raw.Control(func(u uintptr) { fd = int(u) }); err != nil {
		cerr = err
	}
	if cerr != nil {
		return 0, cerr
	}
	if fd <= 0 {
		return 0, fmt.Errorf("ws: invalid fd")
	}
	return fd, nil
}

func (s *Server) sendJSON(c *client, v any) {
	payload, err := json.Marshal(v)
	if err != nil {
		return
	}
	c.Send(hub.FrameText(payload))
}

func (s *Server) clientByFD(fd int) *client {
	s.mu.RLock()
	c := s.clients[fd]
	s.mu.RUnlock()
	return c
}

// handleReady is called by a worker when epoll reports fd readable. It reads
// one frame, then returns; level-triggered epoll reports the fd again when
// more bytes are pending. A partial frame that does not finish in time is
// closed on Linux rather than retried with a fresh reader.
func (s *Server) handleReady(c *client, closeOnTimeout bool) {
	if c == nil || !c.readMu.TryLock() {
		return
	}
	defer c.readMu.Unlock()
	if c.closed.Load() {
		return
	}
	_ = c.conn.SetReadDeadline(time.Now().Add(500 * time.Millisecond))
	data, op, err := wsutil.ReadClientData(clientRW{c: c})
	if err != nil {
		if ne, ok := err.(net.Error); ok && ne.Timeout() {
			if closeOnTimeout {
				s.removeClient(c, false)
			}
			return
		}
		s.removeClient(c, false)
		return
	}
	if op == ws.OpClose {
		s.removeClient(c, true)
		return
	}
	if op == ws.OpText || op == ws.OpBinary {
		s.handleMessage(c, data)
	}
}

func (s *Server) handleMessage(c *client, raw []byte) {
	var in struct {
		Type string `json:"type"`
		Body string `json:"body"`
		ID   uint64 `json:"id"`
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		return
	}
	now := time.Now()
	switch in.Type {
	case "flag":
		if in.ID != 0 {
			s.guard.Flag(in.ID, c.sessionKey, now)
		}
		return
	case "message":
	default:
		return
	}
	if s.guard.IsMuted(c.sessionKey, now) {
		return
	}
	text, err := s.guard.Sanitize(in.Body)
	if err != nil {
		s.sendJSON(c, map[string]any{"type": "error", "message": err.Error()})
		return
	}
	if !s.guard.AllowMessage(c.sessionKey, now) {
		s.sendJSON(c, map[string]any{"type": "error", "message": "slow mode: wait a moment between messages"})
		return
	}
	id, err := s.hub.Publish(context.Background(), hub.Message{
		Handle: c.handle, Country: c.country, Text: text, TS: now.UnixMilli(),
	})
	if err != nil {
		s.sendJSON(c, map[string]any{"type": "error", "message": "chat is busy, try again"})
		return
	}
	s.guard.RecordMessage(id, c.sessionKey)
}

func (s *Server) removeClient(c *client, sendClose bool) {
	if c == nil {
		return
	}
	c.removeOnce.Do(func() {
		c.closed.Store(true)
		s.mu.Lock()
		delete(s.clients, c.fd)
		s.mu.Unlock()
		// Remove from epoll before closing the fd so a new socket cannot reuse
		// the number and be accidentally deregistered by a delayed Del.
		s.loop.remove(c)
		if sendClose && c.writeMu.TryLock() {
			_ = c.conn.SetWriteDeadline(time.Now().Add(300 * time.Millisecond))
			// Best effort close frame; the connection is closing either way.
			_ = ws.WriteFrame(c.conn, ws.NewCloseFrame(ws.NewCloseFrameBody(ws.StatusGoingAway, "kahal closing")))
			c.writeMu.Unlock()
		}
		_ = c.conn.Close()
		s.hub.Leave(c.id)
	})
}

// Shutdown sends a final system frame and close frames to every connection.
// The HTTP post-mortem page is served by the main handler after this returns.
func (s *Server) Shutdown(reason string) {
	s.hub.BroadcastSystem(reason)
	time.Sleep(150 * time.Millisecond)
	s.mu.RLock()
	clients := make([]*client, 0, len(s.clients))
	for _, c := range s.clients {
		clients = append(clients, c)
	}
	s.mu.RUnlock()
	for _, c := range clients {
		s.removeClient(c, true)
	}
}

var adjectives = []string{"cobalt", "silent", "amber", "swift", "north", "lunar", "iron", "pale", "vivid", "quiet"}
var animals = []string{"otter", "heron", "fox", "wolf", "lynx", "finch", "whale", "moth", "ibis", "panda"}

func randomHandle() string {
	ai, _ := rand.Int(rand.Reader, big.NewInt(int64(len(adjectives))))
	ni, _ := rand.Int(rand.Reader, big.NewInt(int64(len(animals))))
	num, _ := rand.Int(rand.Reader, big.NewInt(90))
	return fmt.Sprintf("%s-%s-%02d", adjectives[ai.Int64()], animals[ni.Int64()], 10+num.Int64())
}

func (s *Server) SlowDrops() uint64 { return s.hub.SlowDrops() }
func (s *Server) Hub() *hub.Hub     { return s.hub }
