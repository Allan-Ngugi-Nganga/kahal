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
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/gobwas/ws"
	"github.com/gobwas/ws/wsutil"

	"github.com/Allan-Ngugi-Nganga/kahal/internal/guard"
	"github.com/Allan-Ngugi-Nganga/kahal/internal/match"
)

const (
	sendQueueSize        = 16
	maxMessageSize       = 8 << 10
	frameRate            = 5.0
	frameBurst           = 10.0
	frameDropDisconnect  = 50
	chunkRate            = 15.0
	chunkBurst           = 15.0
	findSkipLimit        = 20
	findSkipWindow       = time.Minute
	defaultMaxConn       = 5000
	defaultMaxConnPerIP  = 8
	defaultIdleTimeout   = 10 * time.Minute
	defaultIdleSweep     = 30 * time.Second
	defaultAllowedOrigin = "https://kahal.space"
)

// ConfigureLimits installs the websocket frame and message caps. Call once at
// process startup before accepting connections.
func ConfigureLimits() {
	wsutil.SetMaxMessageSize(maxMessageSize)
	wsutil.SetMaxFrameSize(maxMessageSize)
}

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

	allowedOrigins map[string]struct{}
	maxConn        int
	maxConnPerIP   int
	pendingTotal   int
	pendingByKey   map[string]int

	findMu    sync.Mutex
	findSkips map[string][]time.Time

	idleTimeout     time.Duration
	idleSweepPeriod time.Duration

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

	lastActivity atomic.Int64
	frameTokens  float64
	frameLast    time.Time
	frameDrops   int
	chunkTokens  float64
	chunkLast    time.Time
}

func (c *client) touch() {
	c.lastActivity.Store(time.Now().UnixNano())
}

// allowFrame applies a 5 frames/sec token bucket with a burst of 10. Frames
// over the budget are dropped; the 50th drop requests a disconnect.
func (c *client) allowFrame(now time.Time) (allowed, disconnect bool) {
	if c.frameLast.IsZero() {
		c.frameLast = now
		c.frameTokens = frameBurst
	}
	if elapsed := now.Sub(c.frameLast).Seconds(); elapsed > 0 {
		c.frameTokens += elapsed * frameRate
		if c.frameTokens > frameBurst {
			c.frameTokens = frameBurst
		}
		c.frameLast = now
	}
	if c.frameTokens >= 1 {
		c.frameTokens--
		return true, false
	}
	c.frameDrops++
	return false, c.frameDrops >= frameDropDisconnect
}

// allowChunk applies the voice-note chunk bucket (15 chunks/sec, burst 15),
// separate from the normal text/control frame bucket.
func (c *client) allowChunk(now time.Time) bool {
	if c.chunkLast.IsZero() {
		c.chunkLast = now
		c.chunkTokens = chunkBurst
	}
	if elapsed := now.Sub(c.chunkLast).Seconds(); elapsed > 0 {
		c.chunkTokens += elapsed * chunkRate
		if c.chunkTokens > chunkBurst {
			c.chunkTokens = chunkBurst
		}
		c.chunkLast = now
	}
	if c.chunkTokens >= 1 {
		c.chunkTokens--
		return true
	}
	return false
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
		clients:         make(map[int]*client),
		allowedOrigins:  map[string]struct{}{defaultAllowedOrigin: {}},
		maxConn:         defaultMaxConn,
		maxConnPerIP:    defaultMaxConnPerIP,
		pendingByKey:    make(map[string]int),
		findSkips:       make(map[string][]time.Time),
		idleTimeout:     defaultIdleTimeout,
		idleSweepPeriod: defaultIdleSweep,
		writerIn:        make(chan *client, 2048),
		cleanup:         make(chan *client, 512),
		stop:            make(chan struct{}),
	}
	s.loop = newLoop(s, workers)
	for i := 0; i < workers; i++ {
		go s.writerWorker()
	}
	go s.cleanupWorker()
	return s
}

func (s *Server) SetAllowedOrigins(origins []string) {
	m := make(map[string]struct{}, len(origins))
	for _, origin := range origins {
		origin = strings.TrimSpace(origin)
		if origin != "" {
			m[origin] = struct{}{}
		}
	}
	if len(m) == 0 {
		m[defaultAllowedOrigin] = struct{}{}
	}
	s.mu.Lock()
	s.allowedOrigins = m
	s.mu.Unlock()
}

func (s *Server) SetConnectionLimits(maxConn, maxPerIP int) {
	s.mu.Lock()
	if maxConn > 0 {
		s.maxConn = maxConn
	}
	if maxPerIP > 0 {
		s.maxConnPerIP = maxPerIP
	}
	s.mu.Unlock()
}

func (s *Server) originAllowed(origin string) bool {
	s.mu.RLock()
	_, ok := s.allowedOrigins[origin]
	s.mu.RUnlock()
	return ok
}

func (s *Server) reserveConnection(sessionKey string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.maxConn > 0 && len(s.clients)+s.pendingTotal >= s.maxConn {
		return false
	}
	if s.maxConnPerIP > 0 {
		count := s.pendingByKey[sessionKey]
		for _, c := range s.clients {
			if c.sessionKey == sessionKey {
				count++
			}
		}
		if count >= s.maxConnPerIP {
			return false
		}
	}
	s.pendingTotal++
	s.pendingByKey[sessionKey]++
	return true
}

func (s *Server) cancelReservation(sessionKey string) {
	s.mu.Lock()
	s.pendingTotal--
	if n := s.pendingByKey[sessionKey] - 1; n <= 0 {
		delete(s.pendingByKey, sessionKey)
	} else {
		s.pendingByKey[sessionKey] = n
	}
	s.mu.Unlock()
}

func (s *Server) registerClient(c *client) {
	s.mu.Lock()
	s.clients[c.fd] = c
	s.pendingTotal--
	if n := s.pendingByKey[c.sessionKey] - 1; n <= 0 {
		delete(s.pendingByKey, c.sessionKey)
	} else {
		s.pendingByKey[c.sessionKey] = n
	}
	s.mu.Unlock()
}

func (s *Server) allowFindSkip(sessionKey string, now time.Time) bool {
	if sessionKey == "" {
		sessionKey = "unknown"
	}
	cutoff := now.Add(-findSkipWindow)
	s.findMu.Lock()
	defer s.findMu.Unlock()
	list := s.findSkips[sessionKey]
	i := 0
	for i < len(list) && !list[i].After(cutoff) {
		i++
	}
	list = list[i:]
	if len(list) >= findSkipLimit {
		s.findSkips[sessionKey] = list
		return false
	}
	list = append(list, now)
	s.findSkips[sessionKey] = list
	if len(s.findSkips) > 50000 {
		for key, times := range s.findSkips {
			if len(times) == 0 || times[len(times)-1].Before(cutoff) {
				delete(s.findSkips, key)
			}
		}
	}
	return true
}

func (s *Server) idleLoop(ctx context.Context) {
	ticker := time.NewTicker(s.idleSweepPeriod)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-s.stop:
			return
		case <-ticker.C:
			now := time.Now().UnixNano()
			limit := s.idleTimeout.Nanoseconds()
			for _, c := range s.snapshotClients() {
				last := c.lastActivity.Load()
				if last > 0 && now-last > limit {
					s.removeClient(c, true)
				}
			}
		}
	}
}

func (s *Server) Run(ctx context.Context) {
	go s.idleLoop(ctx)
	s.loop.run(ctx)
}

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
	var n int
	var err error
	if w.c.br != nil {
		n, err = w.c.br.Read(p)
	} else {
		n, err = w.c.conn.Read(p)
	}
	if n > 0 {
		w.c.touch()
	}
	return n, err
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
	origin := strings.TrimSpace(r.Header.Get("Origin"))
	if !s.originAllowed(origin) {
		http.Error(w, "origin not allowed", http.StatusForbidden)
		return
	}
	sessionKey, country := s.guard.Identity(r.RemoteAddr, r.Header)
	if !s.reserveConnection(sessionKey) {
		http.Error(w, "connection limit reached", http.StatusServiceUnavailable)
		return
	}
	reserved := true
	defer func() {
		if reserved {
			s.cancelReservation(sessionKey)
		}
	}()
	token := r.URL.Query().Get("token")
	if err := s.guard.VerifyTurnstile(r.Context(), token); err != nil {
		http.Error(w, "turnstile verification failed", http.StatusForbidden)
		return
	}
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
	c.touch()
	if bufrw != nil {
		c.br = bufrw.Reader
	}
	s.registerClient(c)
	reserved = false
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
	for {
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
		if c.closed.Load() {
			return
		}
		// A burst of small frames (for example a voice-note chunk batch) may
		// arrive in one TCP read and sit in bufio. Drain it before returning
		// to epoll, which would otherwise never report already-buffered bytes.
		if c.br == nil || c.br.Buffered() == 0 {
			return
		}
	}
}

func (s *Server) handleMessage(c *client, raw []byte) {
	var in struct {
		Type       string          `json:"type"`
		Topic      string          `json:"topic"`
		Tag        string          `json:"tag"`
		Lang       string          `json:"lang"`
		Key        json.RawMessage `json:"key"`
		IV         string          `json:"iv"`
		Data       string          `json:"data"`
		Ciphertext string          `json:"ciphertext"`
		CT         string          `json:"ct"`
		Typing     bool            `json:"typing"`
		Good       bool            `json:"good"`
		ID         string          `json:"id"`
		Mime       string          `json:"mime"`
		DurMS      int             `json:"dur_ms"`
		Mode       string          `json:"mode"`
		Public     bool            `json:"public"`
		Name       string          `json:"name"`
		Token      string          `json:"token"`
		Policy     string          `json:"policy"`
		Chunks     int             `json:"chunks"`
		Seq        int             `json:"seq"`
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		return
	}
	now := time.Now()
	if in.Type == "vn_chunk" || in.Type == "rtc_chunk" || in.Type == "stk_chunk" {
		if !c.allowChunk(now) {
			return
		}
	} else {
		allowed, disconnect := c.allowFrame(now)
		if disconnect {
			s.removeClient(c, true)
			return
		}
		if !allowed {
			return
		}
	}
	var err error
	switch in.Type {
	case "find":
		if !s.allowFindSkip(c.sessionKey, time.Now()) {
			return
		}
		err = s.match.FindWithPrefs(c.id, false, in.Tag, in.Lang)
	case "find_video":
		if !s.allowFindSkip(c.sessionKey, time.Now()) {
			return
		}
		err = s.match.FindWithPrefs(c.id, true, in.Tag, in.Lang)
	case "find_voice":
		if !s.allowFindSkip(c.sessionKey, time.Now()) {
			return
		}
		err = s.match.FindVoice(c.id)
	case "cancel":
		s.match.Cancel(c.id)
	case "invite_create":
		err = s.match.CreateInvite(c.id, in.Mode, in.Public, in.Name)
	case "invite_join":
		err = s.match.JoinInvite(c.id, in.Token)
	case "invite_next":
		err = s.match.InviteNext(c.id, in.Policy)
	case "invite_close":
		err = s.match.CloseInvite(c.id)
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
		if !s.allowFindSkip(c.sessionKey, time.Now()) {
			return
		}
		err = s.match.Skip(c.id)
	case "report":
		err = s.match.Report(c.id)
	case "rate":
		err = s.match.Rate(c.id, in.Good)
	case "voice_ok":
		err = s.match.VoiceOK(c.id)
	case "voice_off":
		err = s.match.VoiceOff(c.id)
	case "vn_start":
		err = s.match.VoiceStart(c.id, in.ID, in.Mime, in.DurMS, in.Chunks, in.IV)
	case "vn_chunk":
		err = s.match.VoiceChunk(c.id, in.ID, in.Seq, in.Data)
	case "vn_end":
		err = s.match.VoiceEnd(c.id, in.ID)
	case "rtc_start":
		err = s.match.RTCStart(c.id, in.ID, in.Chunks, in.IV)
	case "rtc_chunk":
		err = s.match.RTCChunk(c.id, in.ID, in.Seq, in.Data)
	case "rtc_end":
		err = s.match.RTCEnd(c.id, in.ID)
	case "stk_start":
		err = s.match.StickerStart(c.id, in.ID, in.Mime, in.Chunks, in.IV)
	case "stk_chunk":
		err = s.match.StickerChunk(c.id, in.ID, in.Seq, in.Data)
	case "stk_end":
		err = s.match.StickerEnd(c.id, in.ID)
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
	case errors.Is(err, match.ErrSkipCooldown):
		msg = "You can skip after 10 seconds or once you receive a message."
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
	case errors.Is(err, match.ErrVoiceNotReady):
		msg = "Send a few more messages before using voice."
	case errors.Is(err, match.ErrVoiceDisabled):
		msg = "Voice is not enabled for this chat."
	case errors.Is(err, match.ErrVoiceRate):
		msg = "Wait a few seconds before recording again."
	case errors.Is(err, match.ErrVoiceLimit):
		msg = "This chat has reached its voice note limit."
	case errors.Is(err, match.ErrVoiceBusy):
		msg = "A voice note is already being sent."
	case errors.Is(err, match.ErrVoiceInvalid):
		msg = "Invalid voice note."
	case errors.Is(err, match.ErrVoiceTooLarge):
		msg = "Voice note is too large."
	case errors.Is(err, match.ErrVideoClosed):
		msg = "Video chat is closed right now."
	case errors.Is(err, match.ErrSignalInvalid), errors.Is(err, match.ErrSignalTooLarge):
		msg = "Video could not connect."
	case errors.Is(err, match.ErrInviteClosed):
		msg = "This invite link has ended."
	case errors.Is(err, match.ErrInviteFull):
		msg = "This room is full right now."
	case errors.Is(err, match.ErrInviteEmpty):
		msg = "No one is waiting yet."
	case errors.Is(err, match.ErrInviteBusy):
		msg = "Finish the current chat first."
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
