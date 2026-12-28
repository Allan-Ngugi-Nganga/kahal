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
	FallbackAfter      = 6 * time.Second
	BanDuration        = 15 * time.Minute
	MaxCiphertextBytes = 1024
	MaxKeyBytes        = 2048
	MaxIVBytes         = 32
)

var (
	ErrInvalidTopic      = errors.New("unknown topic")
	ErrNotConnected      = errors.New("not connected")
	ErrNotPaired         = errors.New("not paired")
	ErrShadowBanned      = errors.New("matching temporarily unavailable")
	ErrBadFrame          = errors.New("invalid frame")
	ErrFrameTooLarge     = errors.New("frame exceeds limit")
	ErrNotFinished       = errors.New("pair is not finished")
	ErrAlreadyRated      = errors.New("pair already rated")
	ErrNotEnoughMessages = errors.New("pair has fewer than 6 messages")
)

var allowedTopics = map[string]bool{
	"": true, "late-night": true, "builders": true, "music": true, "tech": true, "vent": true,
}

// Peer is the minimal transport surface the matchmaker needs. Send accepts a
// raw JSON payload and must never block.
type Peer interface {
	ID() uint64
	Send(payload []byte) bool
	Country() string
	SessionKey() string
}

// Pair is one live 1-to-1 match.
type Pair struct {
	ID      string
	Topic   string
	A, B    Peer
	Started time.Time
	Msgs    int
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
	peer  Peer
	topic string
	token uint64
	timer *time.Timer
}

type Matchmaker struct {
	mu sync.Mutex

	peers      map[uint64]Peer
	queues     map[string][]*waiter
	waiters    map[uint64]*waiter
	pairByPeer map[uint64]*Pair
	pairs      map[string]*Pair

	fallbackAfter time.Duration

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
}

func New() *Matchmaker {
	m := &Matchmaker{
		peers:         map[uint64]Peer{},
		queues:        map[string][]*waiter{},
		waiters:       map[uint64]*waiter{},
		pairByPeer:    map[uint64]*Pair{},
		pairs:         map[string]*Pair{},
		reports:       map[string]map[string]time.Time{},
		banUntil:      map[string]time.Time{},
		finished:      map[uint64]finishedPair{},
		countryVibes:  map[string]*CountryVibe{},
		fallbackAfter: FallbackAfter,
	}
	for t := range allowedTopics {
		m.queues[t] = nil
	}
	return m
}

// SetFallbackAfter changes the topic-to-global fallback delay. It is useful
// in tests; callers should set it before pairing starts.
func (m *Matchmaker) SetFallbackAfter(d time.Duration) {
	if d > 0 {
		m.fallbackAfter = d
	}
}

// Connect registers a live connection. It is called once after a WebSocket
// upgrade and before the first frame is processed.
func (m *Matchmaker) Connect(p Peer) {
	if p == nil {
		return
	}
	m.mu.Lock()
	m.peers[p.ID()] = p
	m.mu.Unlock()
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

// Find validates a topic, leaves any current match, and enqueues the peer.
// If another peer is already waiting in that queue they are paired at once.
func (m *Matchmaker) Find(id uint64, topic string) error {
	if !allowedTopics[topic] {
		return ErrInvalidTopic
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	p := m.peers[id]
	if p == nil {
		return ErrNotConnected
	}
	if m.isBannedLocked(p, time.Now()) {
		return ErrShadowBanned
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
	return m.findLocked(p, topic)
}

func (m *Matchmaker) findLocked(p Peer, topic string) error {
	if m.isBannedLocked(p, time.Now()) {
		return ErrShadowBanned
	}
	q := m.queues[topic]
	for len(q) > 0 {
		candidate := q[0]
		q = q[1:]
		m.queues[topic] = q
		delete(m.waiters, candidate.peer.ID())
		if candidate.timer != nil {
			candidate.timer.Stop()
		}
		if _, ok := m.peers[candidate.peer.ID()]; !ok || candidate.peer.ID() == p.ID() {
			continue
		}
		m.createPairLocked(p, candidate.peer, topic)
		return nil
	}
	token := m.nextToken + 1
	m.nextToken = token
	w := &waiter{peer: p, topic: topic, token: token}
	m.waiters[p.ID()] = w
	m.queues[topic] = append(m.queues[topic], w)
	if topic != "" {
		delay := m.fallbackAfter
		w.timer = time.AfterFunc(delay, func() { m.fallback(p.ID(), token, topic) })
	}
	return nil
}

func (m *Matchmaker) fallback(peerID, token uint64, oldTopic string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	w := m.waiters[peerID]
	if w == nil || w.token != token || w.topic != oldTopic {
		return
	}
	m.removeWaiterFromQueueLocked(w)
	delete(m.waiters, peerID)
	if w.timer != nil {
		w.timer.Stop()
	}
	p := m.peers[peerID]
	if p == nil || m.isBannedLocked(p, time.Now()) {
		return
	}
	if _, paired := m.pairByPeer[peerID]; paired {
		return
	}
	send(p, map[string]any{
		"type": "topic_fallback", "topic": oldTopic,
		"message": "No one is in that topic right now. Searching globally.",
	})
	_ = m.findLocked(p, "")
}

func (m *Matchmaker) createPairLocked(a, b Peer, topic string) {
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
	pair := &Pair{ID: hex.EncodeToString(idBytes), Topic: topic, A: a, B: b, Started: time.Now()}
	delete(m.finished, a.ID())
	delete(m.finished, b.ID())
	m.pairs[pair.ID] = pair
	m.pairByPeer[a.ID()] = pair
	m.pairByPeer[b.ID()] = pair

	ca, cb := country(a), country(b)
	dist := DistanceKm(ca, cb)
	// Round to a tenth of a kilometre; the UI displays whole km.
	dist = math.Round(dist*10) / 10
	send(a, map[string]any{
		"type": "matched", "pair_id": pair.ID, "topic": topic,
		"peer_country": cb, "distance_km": dist,
	})
	send(b, map[string]any{
		"type": "matched", "pair_id": pair.ID, "topic": topic,
		"peer_country": ca, "distance_km": dist,
	})
	m.pairsFormed.Add(1)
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
	delete(m.pairs, p.ID)
	delete(m.pairByPeer, p.A.ID())
	delete(m.pairByPeer, p.B.ID())
}

func (m *Matchmaker) removeWaiterFromQueueLocked(w *waiter) {
	q := m.queues[w.topic]
	for i, candidate := range q {
		if candidate == w {
			m.queues[w.topic] = append(q[:i], q[i+1:]...)
			return
		}
	}
}

func (m *Matchmaker) removeWaiterLocked(peerID uint64) {
	w := m.waiters[peerID]
	if w == nil {
		return
	}
	m.removeWaiterFromQueueLocked(w)
	delete(m.waiters, peerID)
	if w.timer != nil {
		w.timer.Stop()
	}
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
		}
		m.relayed.Add(1)
	}
	m.noteLatency(time.Since(start))
	return nil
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
// and re-queues the sender in the same topic.
func (m *Matchmaker) Skip(id uint64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	p := m.peers[id]
	if p == nil {
		return ErrNotConnected
	}
	m.removeWaiterLocked(id)
	pair, ok := m.pairByPeer[id]
	if !ok {
		return ErrNotPaired
	}
	topic := pair.Topic
	msgs := pair.Msgs
	partner := pair.other(id)
	m.removePairLocked(pair)
	m.finished[id] = finishedPair{pairID: pair.ID, partnerCountry: country(partner), partnerKey: sessionKey(partner), msgs: msgs}
	if partner != nil && partner.ID() != 0 {
		m.finished[partner.ID()] = finishedPair{pairID: pair.ID, partnerCountry: country(p), partnerKey: p.SessionKey(), msgs: msgs}
		send(partner, map[string]any{"type": "partner_left", "messages": msgs})
	}
	if m.isBannedLocked(p, time.Now()) {
		return ErrShadowBanned
	}
	return m.findLocked(p, topic)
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

func (m *Matchmaker) QueueLen(topic string) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.queues[topic])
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
