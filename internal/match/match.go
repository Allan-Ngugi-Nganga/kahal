// Package match is the in-memory matchmaker and 1-to-1 relay for Kahal.
// It stores no chat history and never inspects message plaintext: the relay
// only forwards opaque E2EE frames between two paired peers.
package match

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"math"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	BanDuration         = 15 * time.Minute
	MaxCiphertextBytes  = 1024
	MaxKeyBytes         = 2048
	MaxIVBytes          = 32
	MaxVoiceChunks      = 12
	MaxVoiceDurationMS  = 31000
	MaxVoiceBytes       = 80 << 10
	MaxVoiceNotesPair   = 20
	VoiceNoteRate       = 10 * time.Second
	MaxTextForVoice     = 3
	RevealAfterMessages = 3
	SkipCooldown        = 10 * time.Second
)

var (
	ErrNotConnected      = errors.New("not connected")
	ErrNotPaired         = errors.New("not paired")
	ErrSkipCooldown      = errors.New("skip cooldown")
	ErrShadowBanned      = errors.New("matching temporarily unavailable")
	ErrBadFrame          = errors.New("invalid frame")
	ErrFrameTooLarge     = errors.New("frame exceeds limit")
	ErrNotFinished       = errors.New("pair is not finished")
	ErrAlreadyRated      = errors.New("pair already rated")
	ErrNotEnoughMessages = errors.New("pair has fewer than 6 messages")
	ErrVoiceNotReady     = errors.New("voice is not available yet")
	ErrVoiceDisabled     = errors.New("voice is not enabled")
	ErrVoiceRate         = errors.New("voice note rate limit")
	ErrVoiceLimit        = errors.New("voice note pair limit")
	ErrVoiceBusy         = errors.New("voice note already in progress")
	ErrVoiceInvalid      = errors.New("invalid voice note")
	ErrVoiceTooLarge     = errors.New("voice note exceeds limit")
)

var allowedVoiceMimes = map[string]bool{
	"audio/webm;codecs=opus": true,
	"audio/mp4":              true,
	"audio/ogg;codecs=opus":  true,
}

// Peer is the minimal transport surface the matchmaker needs. Send accepts a
// raw JSON payload and must never block.
type Peer interface {
	ID() uint64
	Send(payload []byte) bool
	Country() string
	SessionKey() string
}

// Stats receives aggregate-only events. Implementations must stay in memory
// on the hot path and flush to durable storage asynchronously.
type Stats interface {
	QueueJoin()
	QueueAbandon(wait time.Duration)
	PairFormed()
	MessageRelayed()
	ChatEnded(duration time.Duration)
	CountrySeen(code string)
}

// Pair is one live 1-to-1 match. Voice fields are RAM-only per-pair state;
// no audio bytes are ever retained here.
type Pair struct {
	ID      string
	A, B    Peer
	Started time.Time
	Msgs    int

	TextA, TextB   int
	revealSent     bool
	VoiceA, VoiceB bool
	VoiceEnabled   bool
	voiceReadySent bool
	VoiceNotes     int
	VoiceLastA     time.Time
	VoiceLastB     time.Time
	VoiceActive    map[uint64]*voiceNote
}

// CountryVibe is a RAM-only per-country chat reputation counter.
type CountryVibe struct {
	TotalChats int
	GoodChats  int
}

// TopCountry is the public leaderboard entry exposed in telemetry.
type TopCountry struct {
	Code    string  `json:"code"`
	GoodPct float64 `json:"good_pct"`
	Chats   int     `json:"chats"`
}

type finishedPair struct {
	pairID         string
	partnerCountry string
	partnerKey     string
	msgs           int
	ratingUsed     bool
}

type waiter struct {
	peer       Peer
	enqueuedAt time.Time
}

type voiceNote struct {
	id       string
	chunks   int
	received int
	bytes    int
	seen     map[int]bool
}

type Matchmaker struct {
	mu sync.Mutex

	peers      map[uint64]Peer
	queue      []*waiter
	waiters    map[uint64]*waiter
	pairByPeer map[uint64]*Pair
	pairs      map[string]*Pair

	// reports[targetSession][reporterSession] = last report time.
	reports  map[string]map[string]time.Time
	banUntil map[string]time.Time

	// finished holds the last finished pair for each peer so a single rate
	// frame can be accepted after partner_left. It is cleared on the next pair.
	finished map[uint64]finishedPair

	// countryVibes is boot-lifetime RAM stats; resets on restart.
	countryVibes map[string]*CountryVibe

	nextToken uint64

	latMu     sync.Mutex
	latencies []float64

	relayed     atomic.Uint64
	pairsFormed atomic.Uint64
	stats       Stats
}

func New() *Matchmaker {
	m := &Matchmaker{
		peers:        map[uint64]Peer{},
		waiters:      map[uint64]*waiter{},
		pairByPeer:   map[uint64]*Pair{},
		pairs:        map[string]*Pair{},
		reports:      map[string]map[string]time.Time{},
		banUntil:     map[string]time.Time{},
		finished:     map[uint64]finishedPair{},
		countryVibes: map[string]*CountryVibe{},
		nextToken:    0,
	}
	return m
}

// SetStats installs the optional aggregate stats sink.
func (m *Matchmaker) SetStats(s Stats) {
	m.mu.Lock()
	m.stats = s
	m.mu.Unlock()
}

// Connect registers a live connection. It is called once after a WebSocket
// upgrade and before the first frame is processed.
func (m *Matchmaker) Connect(p Peer) {
	if p == nil {
		return
	}
	m.mu.Lock()
	m.peers[p.ID()] = p
	st := m.stats
	m.mu.Unlock()
	if st != nil {
		st.CountrySeen(country(p))
	}
}

// Disconnect removes a connection, cleans up its queue/pair entry and tells
// its partner that the stranger left. The partner is not auto-requeued.
func (m *Matchmaker) Disconnect(id uint64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.peers[id]; !ok {
		return
	}
	leaving := m.peers[id]
	delete(m.peers, id)
	delete(m.finished, id)
	if w := m.waiters[id]; w != nil {
		if m.stats != nil {
			m.stats.QueueAbandon(time.Since(w.enqueuedAt))
		}
	}
	m.removeWaiterLocked(id)
	if pair, ok := m.pairByPeer[id]; ok {
		partner := pair.other(id)
		msgs := pair.Msgs
		m.removePairLocked(pair)
		if partner != nil && partner.ID() != 0 {
			m.finished[partner.ID()] = finishedPair{
				pairID: pair.ID, partnerCountry: country(leaving), partnerKey: leaving.SessionKey(), msgs: msgs,
			}
			send(partner, map[string]any{"type": "partner_left", "messages": msgs})
		}
	}
}

// Find leaves any current match and enqueues the peer in the single global
// queue. Old clients may still send a topic field; it is ignored by the WS layer.
func (m *Matchmaker) Find(id uint64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	p := m.peers[id]
	if p == nil {
		return ErrNotConnected
	}
	now := time.Now()
	if m.isBannedLocked(p, now) {
		return ErrShadowBanned
	}
	if pair, ok := m.pairByPeer[id]; ok && !m.canSkipLocked(pair, id, now) {
		return ErrSkipCooldown
	}
	m.removeWaiterLocked(id)
	if pair, ok := m.pairByPeer[id]; ok {
		partner := pair.other(id)
		msgs := pair.Msgs
		m.removePairLocked(pair)
		delete(m.finished, id)
		if partner != nil {
			m.finished[partner.ID()] = finishedPair{
				pairID: pair.ID, partnerCountry: country(p), partnerKey: p.SessionKey(), msgs: msgs,
			}
			send(partner, map[string]any{"type": "partner_left", "messages": msgs})
		}
	}
	err := m.findLocked(p)
	if err == nil && m.stats != nil {
		m.stats.QueueJoin()
	}
	return err
}

func (m *Matchmaker) findLocked(p Peer) error {
	if m.isBannedLocked(p, time.Now()) {
		return ErrShadowBanned
	}
	for len(m.queue) > 0 {
		candidate := m.queue[0]
		m.queue = m.queue[1:]
		delete(m.waiters, candidate.peer.ID())
		if _, ok := m.peers[candidate.peer.ID()]; !ok || candidate.peer.ID() == p.ID() {
			continue
		}
		m.createPairLocked(p, candidate.peer)
		return nil
	}
	m.nextToken++
	m.waiters[p.ID()] = &waiter{peer: p, enqueuedAt: time.Now()}
	m.queue = append(m.queue, m.waiters[p.ID()])
	return nil
}

func (m *Matchmaker) createPairLocked(a, b Peer) {
	if a == nil || b == nil || a.ID() == b.ID() {
		return
	}
	// Defensive cleanup if either peer somehow still had a pair.
	if old, ok := m.pairByPeer[a.ID()]; ok {
		m.removePairLocked(old)
	}
	if old, ok := m.pairByPeer[b.ID()]; ok {
		m.removePairLocked(old)
	}
	idBytes := make([]byte, 12)
	if _, err := rand.Read(idBytes); err != nil {
		// crypto/rand failure is practically unreachable on Linux; fall back
		// to a time-derived id rather than failing a match.
		idBytes = []byte(time.Now().UTC().Format("20060102150405.000"))
	}
	pair := &Pair{ID: hex.EncodeToString(idBytes), A: a, B: b, Started: time.Now()}
	delete(m.finished, a.ID())
	delete(m.finished, b.ID())
	m.pairs[pair.ID] = pair
	m.pairByPeer[a.ID()] = pair
	m.pairByPeer[b.ID()] = pair

	// Do not send either side's country (or the derived distance) at match
	// start. It is revealed only after both peers have sent a few messages.
	send(a, map[string]any{"type": "matched", "pair_id": pair.ID})
	send(b, map[string]any{"type": "matched", "pair_id": pair.ID})
	m.pairsFormed.Add(1)
	if m.stats != nil {
		m.stats.PairFormed()
	}
}

func (p *Pair) other(id uint64) Peer {
	if p == nil {
		return nil
	}
	if p.A.ID() == id {
		return p.B
	}
	if p.B.ID() == id {
		return p.A
	}
	return nil
}

func (m *Matchmaker) removePairLocked(p *Pair) {
	if p == nil {
		return
	}
	if _, ok := m.pairs[p.ID]; !ok {
		return
	}
	delete(m.pairs, p.ID)
	delete(m.pairByPeer, p.A.ID())
	delete(m.pairByPeer, p.B.ID())
	if m.stats != nil && !p.Started.IsZero() {
		m.stats.ChatEnded(time.Since(p.Started))
	}
}

func (m *Matchmaker) removeWaiterFromQueueLocked(w *waiter) {
	for i, candidate := range m.queue {
		if candidate == w {
			m.queue = append(m.queue[:i], m.queue[i+1:]...)
			return
		}
	}
}

func (m *Matchmaker) removeWaiterLocked(peerID uint64) {
	if _, ok := m.waiters[peerID]; !ok {
		return
	}
	delete(m.waiters, peerID)
	q := m.queue[:0]
	for _, w := range m.queue {
		if w.peer.ID() != peerID {
			q = append(q, w)
		}
	}
	m.queue = q
}

// RelayKey forwards an opaque ECDH public key to the current partner.
func (m *Matchmaker) RelayKey(id uint64, key json.RawMessage) error {
	if len(key) == 0 {
		return ErrBadFrame
	}
	if len(key) > MaxKeyBytes {
		return ErrFrameTooLarge
	}
	start := time.Now()
	m.mu.Lock()
	defer m.mu.Unlock()
	partner := m.partnerLocked(id)
	if partner == nil {
		return ErrNotPaired
	}
	payload, err := json.Marshal(map[string]any{"type": "key", "key": key})
	if err != nil {
		return ErrBadFrame
	}
	partner.Send(payload)
	m.noteLatency(time.Since(start))
	return nil
}

// RelayMsg validates only framing/size (never plaintext) and forwards the
// ciphertext frame to the current partner. Ciphertext is capped at 1024
// decoded bytes; IV is capped at 32 bytes (the client uses 12).
func (m *Matchmaker) RelayMsg(id uint64, ivB64, ciphertextB64 string) error {
	iv, err := decodeB64(ivB64)
	if err != nil || len(iv) == 0 || len(iv) > MaxIVBytes {
		return ErrBadFrame
	}
	ct, err := decodeB64(ciphertextB64)
	if err != nil || len(ct) == 0 {
		return ErrBadFrame
	}
	if len(ct) > MaxCiphertextBytes {
		return ErrFrameTooLarge
	}
	start := time.Now()
	m.mu.Lock()
	defer m.mu.Unlock()
	partner := m.partnerLocked(id)
	if partner == nil {
		return ErrNotPaired
	}
	pair := m.pairByPeer[id]
	payload, err := json.Marshal(map[string]any{
		"type": "msg",
		"iv":   base64.StdEncoding.EncodeToString(iv),
		"data": base64.StdEncoding.EncodeToString(ct),
	})
	if err != nil {
		return ErrBadFrame
	}
	if partner.Send(payload) {
		if pair != nil {
			pair.Msgs++
			if pair.A.ID() == id {
				pair.TextA++
			} else {
				pair.TextB++
			}
			if !pair.voiceReadySent && pair.TextA >= MaxTextForVoice && pair.TextB >= MaxTextForVoice {
				pair.voiceReadySent = true
				send(pair.A, map[string]any{"type": "voice_ready"})
				send(pair.B, map[string]any{"type": "voice_ready"})
			}
			if !pair.revealSent && pair.TextA >= RevealAfterMessages && pair.TextB >= RevealAfterMessages {
				pair.revealSent = true
				ca, cb := country(pair.A), country(pair.B)
				dist := math.Round(DistanceKm(ca, cb)*10) / 10
				send(pair.A, map[string]any{"type": "reveal", "peer_country": cb, "distance_km": dist})
				send(pair.B, map[string]any{"type": "reveal", "peer_country": ca, "distance_km": dist})
			}
		}
		m.relayed.Add(1)
		if m.stats != nil {
			m.stats.MessageRelayed()
		}
	}
	m.noteLatency(time.Since(start))
	return nil
}

// VoiceOK records one side's consent; voice is enabled only once both sides
// have consented. Only per-pair booleans are kept in RAM.
func (m *Matchmaker) VoiceOK(id uint64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	pair := m.pairByPeer[id]
	if pair == nil {
		return ErrNotPaired
	}
	if pair.TextA < MaxTextForVoice || pair.TextB < MaxTextForVoice {
		return ErrVoiceNotReady
	}
	if pair.A.ID() == id {
		pair.VoiceA = true
	} else {
		pair.VoiceB = true
	}
	pair.VoiceEnabled = pair.VoiceA && pair.VoiceB
	sendVoiceState(pair)
	return nil
}

func sendVoiceState(pair *Pair) {
	if pair == nil {
		return
	}
	if pair.A != nil {
		send(pair.A, map[string]any{
			"type": "voice_ok", "enabled": pair.VoiceEnabled,
			"you": pair.VoiceA, "peer": pair.VoiceB,
		})
	}
	if pair.B != nil {
		send(pair.B, map[string]any{
			"type": "voice_ok", "enabled": pair.VoiceEnabled,
			"you": pair.VoiceB, "peer": pair.VoiceA,
		})
	}
}

// VoiceOff disables voice for the pair and hides the mic for both peers.
func (m *Matchmaker) VoiceOff(id uint64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	pair := m.pairByPeer[id]
	if pair == nil {
		return ErrNotPaired
	}
	pair.VoiceEnabled = false
	pair.VoiceA = false
	pair.VoiceB = false
	pair.VoiceActive = nil
	send(pair.A, map[string]any{"type": "voice_off"})
	send(pair.B, map[string]any{"type": "voice_off"})
	return nil
}

// VoiceStart validates note metadata and relays only the start header. Audio
// is never stored or decoded by the server.
func (m *Matchmaker) VoiceStart(id uint64, noteID, mime string, durMS, chunks int, ivB64 string) error {
	if !validVoiceNoteID(noteID) || !allowedVoiceMimes[mime] || durMS < 0 || durMS > MaxVoiceDurationMS || chunks <= 0 || chunks > MaxVoiceChunks {
		return ErrVoiceInvalid
	}
	iv, err := decodeB64(ivB64)
	if err != nil || len(iv) == 0 || len(iv) > MaxIVBytes {
		return ErrBadFrame
	}
	now := time.Now()
	m.mu.Lock()
	defer m.mu.Unlock()
	pair := m.pairByPeer[id]
	if pair == nil {
		return ErrNotPaired
	}
	if !pair.VoiceEnabled {
		return ErrVoiceDisabled
	}
	partner := pair.other(id)
	if partner == nil {
		return ErrNotPaired
	}
	isA := pair.A.ID() == id
	if pair.VoiceActive != nil && pair.VoiceActive[id] != nil {
		return ErrVoiceBusy
	}
	last := pair.VoiceLastA
	if !isA {
		last = pair.VoiceLastB
	}
	if !last.IsZero() && now.Sub(last) < VoiceNoteRate {
		return ErrVoiceRate
	}
	if pair.VoiceNotes >= MaxVoiceNotesPair {
		return ErrVoiceLimit
	}
	if pair.VoiceActive == nil {
		pair.VoiceActive = map[uint64]*voiceNote{}
	}
	pair.VoiceNotes++
	if isA {
		pair.VoiceLastA = now
	} else {
		pair.VoiceLastB = now
	}
	pair.VoiceActive[id] = &voiceNote{id: noteID, chunks: chunks, seen: map[int]bool{}}
	start := time.Now()
	partner.Send(mustJSON(map[string]any{
		"type": "vn_start", "id": noteID, "mime": mime,
		"dur_ms": durMS, "chunks": chunks,
		"iv": base64.StdEncoding.EncodeToString(iv),
	}))
	m.noteLatency(time.Since(start))
	return nil
}

// VoiceChunk validates one opaque ciphertext chunk and forwards it without
// retaining its bytes.
func (m *Matchmaker) VoiceChunk(id uint64, noteID string, seq int, dataB64 string) error {
	data, err := decodeB64(dataB64)
	if err != nil || len(data) == 0 {
		return ErrBadFrame
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	pair := m.pairByPeer[id]
	if pair == nil {
		return ErrNotPaired
	}
	if !pair.VoiceEnabled {
		return ErrVoiceDisabled
	}
	active := pair.VoiceActive[id]
	if active == nil || active.id != noteID {
		return ErrVoiceInvalid
	}
	if seq < 0 || seq >= active.chunks {
		return ErrVoiceInvalid
	}
	if active.seen[seq] {
		return nil
	}
	if active.bytes+len(data) > MaxVoiceBytes {
		return ErrVoiceTooLarge
	}
	active.bytes += len(data)
	active.seen[seq] = true
	active.received++
	partner := pair.other(id)
	if partner == nil {
		return ErrNotPaired
	}
	partner.Send(mustJSON(map[string]any{
		"type": "vn_chunk", "id": noteID, "seq": seq,
		"data": base64.StdEncoding.EncodeToString(data),
	}))
	return nil
}

// VoiceEnd closes the active note metadata after relaying the end frame.
func (m *Matchmaker) VoiceEnd(id uint64, noteID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	pair := m.pairByPeer[id]
	if pair == nil {
		return ErrNotPaired
	}
	if !pair.VoiceEnabled {
		return ErrVoiceDisabled
	}
	active := pair.VoiceActive[id]
	if active == nil || active.id != noteID {
		return ErrVoiceInvalid
	}
	delete(pair.VoiceActive, id)
	partner := pair.other(id)
	if partner == nil {
		return ErrNotPaired
	}
	partner.Send(mustJSON(map[string]any{"type": "vn_end", "id": noteID}))
	return nil
}

func validVoiceNoteID(id string) bool {
	if len(id) != 16 {
		return false
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F') {
			return false
		}
	}
	return true
}

// RelayTyping forwards a boolean typing indicator.
func (m *Matchmaker) RelayTyping(id uint64, typing bool) error {
	start := time.Now()
	m.mu.Lock()
	defer m.mu.Unlock()
	partner := m.partnerLocked(id)
	if partner == nil {
		return ErrNotPaired
	}
	partner.Send(mustJSON(map[string]any{"type": "typing", "typing": typing}))
	m.noteLatency(time.Since(start))
	return nil
}

// Skip tears down the current pair, notifies the partner with partner_left,
// and re-queues the sender in the single global queue.
func (m *Matchmaker) Skip(id uint64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	p := m.peers[id]
	if p == nil {
		return ErrNotConnected
	}
	now := time.Now()
	if m.isBannedLocked(p, now) {
		return ErrShadowBanned
	}
	pair, ok := m.pairByPeer[id]
	if !ok {
		return ErrNotPaired
	}
	if !m.canSkipLocked(pair, id, now) {
		return ErrSkipCooldown
	}
	m.removeWaiterLocked(id)
	msgs := pair.Msgs
	partner := pair.other(id)
	m.removePairLocked(pair)
	m.finished[id] = finishedPair{pairID: pair.ID, partnerCountry: country(partner), partnerKey: sessionKey(partner), msgs: msgs}
	if partner != nil && partner.ID() != 0 {
		m.finished[partner.ID()] = finishedPair{pairID: pair.ID, partnerCountry: country(p), partnerKey: p.SessionKey(), msgs: msgs}
		send(partner, map[string]any{"type": "partner_left", "messages": msgs})
	}
	return m.findLocked(p)
}

// canSkipLocked reports whether a paired peer has met the skip cooldown:
// ten seconds since the match started, or one received message. TextA counts
// ciphertext frames from A successfully relayed to B, and TextB the reverse.
func (m *Matchmaker) canSkipLocked(pair *Pair, id uint64, now time.Time) bool {
	if pair == nil {
		return true
	}
	if now.Sub(pair.Started) >= SkipCooldown {
		return true
	}
	if pair.A != nil && pair.A.ID() == id {
		return pair.TextB >= 1
	}
	if pair.B != nil && pair.B.ID() == id {
		return pair.TextA >= 1
	}
	return true
}

// Report records a distinct-session report against the current partner.
// Three distinct reporter session keys ban the target session for 15 minutes.
func (m *Matchmaker) Report(id uint64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	p := m.peers[id]
	if p == nil {
		return ErrNotConnected
	}
	targetKey := ""
	targetID := uint64(0)
	now := time.Now()
	if pair, ok := m.pairByPeer[id]; ok {
		target := pair.other(id)
		if target == nil {
			return ErrNotPaired
		}
		targetID = target.ID()
		targetKey = target.SessionKey()
		if targetKey == "" {
			targetKey = "peer:" + formatID(target.ID())
		}
	} else if f, ok := m.finished[id]; ok && f.partnerKey != "" {
		targetKey = f.partnerKey
	} else {
		return ErrNotPaired
	}
	reporterKey := p.SessionKey()
	if reporterKey == "" {
		reporterKey = "peer:" + formatID(p.ID())
	}
	set := m.reports[targetKey]
	if set == nil {
		set = map[string]time.Time{}
		m.reports[targetKey] = set
	}
	set[reporterKey] = now
	if len(set) >= 3 {
		m.banUntil[targetKey] = now.Add(BanDuration)
		// A shadow-banned peer must not remain discoverable in queues.
		if targetID != 0 {
			if w := m.waiters[targetID]; w != nil {
				m.removeWaiterLocked(targetID)
			}
		}
	}
	send(p, map[string]any{"type": "reported"})
	return nil
}

// RunCleanup periodically removes stale report entries and expired bans so
// the RAM-only maps cannot grow forever.
func (m *Matchmaker) RunCleanup(ctx context.Context) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			m.cleanupReports(now)
		}
	}
}

const reportTTL = time.Hour

func (m *Matchmaker) cleanupReports(now time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for target, reporters := range m.reports {
		for reporter, at := range reporters {
			if now.Sub(at) > reportTTL {
				delete(reporters, reporter)
			}
		}
		if len(reporters) == 0 {
			delete(m.reports, target)
		}
	}
	for key, until := range m.banUntil {
		if now.After(until) {
			delete(m.banUntil, key)
		}
	}
}

func sessionKey(p Peer) string {
	if p == nil {
		return ""
	}
	return p.SessionKey()
}

// Rate records one post-chat rating for the last finished pair. It is accepted
// at most once per peer per finished pair, only after the pair ended, and only
// when at least 6 ciphertext messages were exchanged. The partner's country
// code receives the credit.
func (m *Matchmaker) Rate(id uint64, good bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	p := m.peers[id]
	if p == nil {
		return ErrNotConnected
	}
	if _, paired := m.pairByPeer[id]; paired {
		return ErrNotFinished
	}
	f, ok := m.finished[id]
	if !ok {
		return ErrNotFinished
	}
	if f.ratingUsed {
		return ErrAlreadyRated
	}
	if f.msgs < 6 {
		return ErrNotEnoughMessages
	}
	f.ratingUsed = true
	m.finished[id] = f
	code := strings.ToUpper(f.partnerCountry)
	if len(code) == 2 && code != "XX" {
		v := m.countryVibes[code]
		if v == nil {
			v = &CountryVibe{}
			m.countryVibes[code] = v
		}
		v.TotalChats++
		if good {
			v.GoodChats++
		}
	}
	send(p, map[string]any{"type": "rated", "good": good})
	return nil
}

// ActiveCountries returns the sorted ISO-2 codes of countries currently
// represented by connected peers. Unknown XX peers are omitted.
func (m *Matchmaker) ActiveCountries() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	seen := map[string]struct{}{}
	for _, p := range m.peers {
		c := strings.ToUpper(country(p))
		if len(c) == 2 && c != "XX" {
			seen[c] = struct{}{}
		}
	}
	out := make([]string, 0, len(seen))
	for c := range seen {
		out = append(out, c)
	}
	sort.Strings(out)
	return out
}

// TopCountries returns up to five countries with at least three rated chats,
// sorted by good_pct descending and then chats descending.
func (m *Matchmaker) TopCountries() []TopCountry {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]TopCountry, 0, 5)
	for code, v := range m.countryVibes {
		if v == nil || v.TotalChats < 3 {
			continue
		}
		pct := math.Round(float64(v.GoodChats)*1000/float64(v.TotalChats)) / 10
		out = append(out, TopCountry{Code: code, GoodPct: pct, Chats: v.TotalChats})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].GoodPct != out[j].GoodPct {
			return out[i].GoodPct > out[j].GoodPct
		}
		if out[i].Chats != out[j].Chats {
			return out[i].Chats > out[j].Chats
		}
		return out[i].Code < out[j].Code
	})
	if len(out) > 5 {
		out = out[:5]
	}
	return out
}

// CountryVibes returns a copy of the RAM-only per-country counters.
func (m *Matchmaker) CountryVibes() map[string]CountryVibe {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make(map[string]CountryVibe, len(m.countryVibes))
	for code, v := range m.countryVibes {
		if v != nil {
			out[code] = *v
		}
	}
	return out
}

func (m *Matchmaker) partnerLocked(id uint64) Peer {
	pair := m.pairByPeer[id]
	if pair == nil {
		return nil
	}
	return pair.other(id)
}

func (m *Matchmaker) isBannedLocked(p Peer, now time.Time) bool {
	key := p.SessionKey()
	if key == "" {
		key = "peer:" + formatID(p.ID())
	}
	until, ok := m.banUntil[key]
	if !ok {
		return false
	}
	if now.After(until) {
		delete(m.banUntil, key)
		return false
	}
	return true
}

// IsBanned reports whether a boot-salted session key is currently shadow-banned.
func (m *Matchmaker) IsBanned(sessionKey string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	until, ok := m.banUntil[sessionKey]
	if !ok {
		return false
	}
	if time.Now().After(until) {
		delete(m.banUntil, sessionKey)
		return false
	}
	return true
}

func (m *Matchmaker) noteLatency(d time.Duration) {
	m.latMu.Lock()
	if len(m.latencies) >= 512 {
		copy(m.latencies, m.latencies[1:])
		m.latencies = m.latencies[:511]
	}
	m.latencies = append(m.latencies, float64(d.Microseconds())/1000)
	m.latMu.Unlock()
}

func (m *Matchmaker) P99MS() float64 {
	m.latMu.Lock()
	if len(m.latencies) == 0 {
		m.latMu.Unlock()
		return 0
	}
	cp := append([]float64(nil), m.latencies...)
	m.latMu.Unlock()
	sort.Float64s(cp)
	idx := int(math.Ceil(float64(len(cp))*0.99)) - 1
	if idx < 0 {
		idx = 0
	}
	if idx >= len(cp) {
		idx = len(cp) - 1
	}
	return cp[idx]
}

func (m *Matchmaker) Online() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.peers)
}

func (m *Matchmaker) ActivePairs() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.pairs)
}

func (m *Matchmaker) CountriesCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	seen := map[string]struct{}{}
	for _, p := range m.peers {
		seen[country(p)] = struct{}{}
	}
	return len(seen)
}

func (m *Matchmaker) Countries() map[string]int {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := map[string]int{}
	for _, p := range m.peers {
		out[country(p)]++
	}
	return out
}

func (m *Matchmaker) QueueLen() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.queue)
}

func (m *Matchmaker) RelayedMessages() uint64 { return m.relayed.Load() }
func (m *Matchmaker) PairsFormed() uint64     { return m.pairsFormed.Load() }

func country(p Peer) string {
	if p == nil {
		return "XX"
	}
	c := p.Country()
	if len(c) != 2 {
		return "XX"
	}
	return c
}

func send(p Peer, v any) {
	if p == nil {
		return
	}
	p.Send(mustJSON(v))
}

func mustJSON(v any) []byte {
	b, _ := json.Marshal(v)
	return b
}

func decodeB64(s string) ([]byte, error) {
	if b, err := base64.StdEncoding.DecodeString(s); err == nil {
		return b, nil
	}
	return base64.RawStdEncoding.DecodeString(s)
}

func formatID(id uint64) string {
	const digits = "0123456789abcdef"
	var buf [16]byte
	for i := 15; i >= 0; i-- {
		buf[i] = digits[id&0xf]
		id >>= 4
	}
	return string(buf[:])
}
