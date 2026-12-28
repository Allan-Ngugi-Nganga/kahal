// Package ws is the epoll-driven WebSocket layer. Connections are registered
// with internal/netpoll; a fixed worker pool reads ready sockets. There is no
// reader goroutine per idle connection on Linux.
package ws

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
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
	"github.com/Allan-Ngugi-Nganga/kahal/internal/match"
)

const sendQueueSize = 16

type pollLoop interface {
	add(*client) error
	remove(*client)
	run(context.Context)
	close()
}

type Server struct {
	match *match.Matchmaker
	guard *guard.Guard

	workers int
	loop    pollLoop

	mu      sync.RWMutex
	clients map[int]*client

	nextID    atomic.Uint64
	slowDrops atomic.Uint64
	writerIn  chan *client
	cleanup   chan *client
	stop      chan struct{}
	stopOnce  sync.Once
}

type client struct {
	server *Server
	id     uint64
	conn   net.Conn
	br     *bufio.Reader
	fd     int

	country    string
	sessionKey string

	send   chan []byte
	queued atomic.Int32
	closed atomic.Bool

	readMu     sync.Mutex
	writeMu    sync.Mutex
	removeOnce sync.Once
}

func NewServer(m *match.Matchmaker, g *guard.Guard, workers int) *Server {
	if m == nil {
		m = match.New()
	}
	if g == nil {
		g, _ = guard.New(guard.Config{TurnstileBypass: true})
	}
	if workers <= 0 {
		workers = runtime.GOMAXPROCS(0) * 2
	}
	s := &Server{
		match: m, guard: g, workers: workers,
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

func (s *Server) Run(ctx context.Context) { s.loop.run(ctx) }

func (s *Server) Close() {
	s.Shutdown("server closing")
	s.stopOnce.Do(func() { close(s.stop) })
	s.loop.close()
}

func (c *client) ID() uint64         { return c.id }
func (c *client) Country() string    { return c.country }
func (c *client) SessionKey() string { return c.sessionKey }

func (s *Server) Connections() int              { return s.match.Online() }
func (s *Server) SlowDrops() uint64             { return s.slowDrops.Load() }
func (s *Server) Matchmaker() *match.Matchmaker { return s.match }

// frameText wraps a raw JSON payload once into a WebSocket text frame.
func frameText(payload []byte) []byte {
	var buf bytes.Buffer
	_ = ws.WriteFrame(&buf, ws.NewFrame(ws.OpText, true, payload))
	out := make([]byte, buf.Len())
	copy(out, buf.Bytes())
	return out
}

// Send frames a raw JSON payload and enqueues it. A full queue drops the
// client immediately and reports false.
func (c *client) Send(payload []byte) bool {
	if c.closed.Load() {
		return false
	}
	frame := frameText(payload)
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
		c.server.slowDrops.Add(1)
		c.dropSlow()
		return false
	}
}

func (c *client) dropSlow() {
	if c.closed.CompareAndSwap(false, true) {
		// Do not close the fd here: Send may run while a match lock is held.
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
		country: country, sessionKey: sessionKey,
		send: make(chan []byte, sendQueueSize),
	}
	if bufrw != nil {
		c.br = bufrw.Reader
	}
	s.mu.Lock()
	s.clients[fd] = c
	s.mu.Unlock()
	s.match.Connect(c)
	s.sendJSON(c, map[string]any{
		"type": "welcome", "id": c.id, "country": c.country,
	})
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
	c.Send(payload)
}

func (s *Server) clientByFD(fd int) *client {
	s.mu.RLock()
	c := s.clients[fd]
	s.mu.RUnlock()
	return c
}

func (s *Server) snapshotClients() []*client {
	s.mu.RLock()
	out := make([]*client, 0, len(s.clients))
	for _, c := range s.clients {
		out = append(out, c)
	}
	s.mu.RUnlock()
	return out
}

// BroadcastRaw sends one raw JSON payload to all connected peers.
func (s *Server) BroadcastRaw(payload []byte) {
	for _, c := range s.snapshotClients() {
		c.Send(payload)
	}
}

// BroadcastJSON marshals one application frame and sends it to every peer.
func (s *Server) BroadcastJSON(v any) {
	payload, err := json.Marshal(v)
	if err != nil {
		return
	}
	s.BroadcastRaw(payload)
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
		Type       string          `json:"type"`
		Topic      string          `json:"topic"`
		Key        json.RawMessage `json:"key"`
		IV         string          `json:"iv"`
		Data       string          `json:"data"`
		Ciphertext string          `json:"ciphertext"`
		CT         string          `json:"ct"`
		Typing     bool            `json:"typing"`
		Good       bool            `json:"good"`
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		return
	}
	var err error
	switch in.Type {
	case "find":
		err = s.match.Find(c.id, in.Topic)
	case "key":
		err = s.match.RelayKey(c.id, in.Key)
	case "msg":
		data := in.Data
		if data == "" {
			data = in.Ciphertext
		}
		if data == "" {
			data = in.CT
		}
		err = s.match.RelayMsg(c.id, in.IV, data)
	case "typing":
		err = s.match.RelayTyping(c.id, in.Typing)
	case "skip":
		err = s.match.Skip(c.id)
	case "report":
		err = s.match.Report(c.id)
	case "rate":
		err = s.match.Rate(c.id, in.Good)
	default:
		return
	}
	if err != nil {
		s.sendError(c, err)
	}
}

func (s *Server) sendError(c *client, err error) {
	msg := err.Error()
	switch {
	case errors.Is(err, match.ErrShadowBanned):
		msg = "Matching is temporarily unavailable. Try again later."
	case errors.Is(err, match.ErrNotPaired):
		msg = "You are not in a chat."
	case errors.Is(err, match.ErrInvalidTopic):
		msg = "Unknown topic."
	case errors.Is(err, match.ErrFrameTooLarge):
		msg = "Frame is too large."
	case errors.Is(err, match.ErrBadFrame):
		msg = "Invalid frame."
	case errors.Is(err, match.ErrNotEnoughMessages):
		msg = "Chat is too short to rate."
	case errors.Is(err, match.ErrAlreadyRated):
		msg = "Already rated this chat."
	case errors.Is(err, match.ErrNotFinished):
		msg = "No finished chat to rate."
	}
	s.sendJSON(c, map[string]any{"type": "error", "message": msg})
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
		s.match.Disconnect(c.id)
		if sendClose && c.writeMu.TryLock() {
			_ = c.conn.SetWriteDeadline(time.Now().Add(300 * time.Millisecond))
			_ = ws.WriteFrame(c.conn, ws.NewCloseFrame(ws.NewCloseFrameBody(ws.StatusGoingAway, "kahal closing")))
			c.writeMu.Unlock()
		}
		_ = c.conn.Close()
	})
}

// Shutdown sends a final system frame and close frames to every connection.
func (s *Server) Shutdown(reason string) {
	s.BroadcastJSON(map[string]any{"type": "system", "message": reason, "ts": time.Now().UnixMilli()})
	time.Sleep(150 * time.Millisecond)
	for _, c := range s.snapshotClients() {
		s.removeClient(c, true)
	}
}
