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
	BanDuration        = 15 * time.Minute
	MaxCiphertextBytes = 1024
	MaxKeyBytes        = 2048
	MaxIVBytes         = 32
	MaxVoiceChunks     = 12
	MaxVoiceDurationMS = 31000
	MaxVoiceBytes      = 80 << 10
	MaxVoiceNotesPair  = 20
	VoiceNoteRate      = 10 * time.Second
	MaxTextForVoice    = 3
	SkipCooldown       = 10 * time.Second
	// WebRTC signalling is an opaque encrypted blob exchanged before media
	// starts. It is smaller than a voice note but has its own chunk budget.
	MaxSignalBytes  = 32 << 10
	MaxSignalChunks = 32
	SignalChunkSize = 6000
	// Custom stickers are small encrypted images relayed in chunks; nothing is
	// retained after the last chunk.
	MaxStickerBytes  = 64 << 10
	MaxStickerChunks = 16
	// Soft preferences and anti-rematch memory. All of this is RAM-only and
	// disappears when the process or the pair does.
	PrefsFallback     = 10 * time.Second
	RecentPartnerTTL  = 15 * time.Minute
	BlockTTL          = time.Hour
	MaxRecentPartners = 16
	MaxBlockEntries   = 64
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
	ErrVideoClosed       = errors.New("video chat is closed")
	ErrSignalInvalid     = errors.New("invalid video signal")
	ErrSignalTooLarge    = errors.New("video signal exceeds limit")
	ErrInviteClosed      = errors.New("invite room is closed")
	ErrInviteFull        = errors.New("invite queue is full")
	ErrInviteEmpty       = errors.New("no one is waiting")
	ErrInviteBusy        = errors.New("finish the current chat first")
)

var allowedVoiceMimes = map[string]bool{
	"audio/webm;codecs=opus": true,
	"audio/mp4":              true,
	"audio/ogg;codecs=opus":  true,
}

var allowedStickerMimes = map[string]bool{
	"image/webp": true,
	"image/png":  true,
	"image/jpeg": true,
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
	QueueAbandon(wait time.Duration, reason, mode string)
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
	VoiceA, VoiceB bool
	VoiceEnabled   bool
	voiceReadySent bool
	VoiceNotes     int
	VoiceLastA     time.Time
	VoiceLastB     time.Time
	VoiceActive    map[uint64]*voiceNote

	// Video and Voice mark call pairs. Both use the same encrypted text relay
	// and WebRTC signalling; media itself never touches the relay. SignalActive
	// holds only chunk accounting while SDP is in flight.
	Video         bool
	Voice         bool
	SignalActive  map[uint64]*rtcSignal
	StickerActive map[uint64]*rtcSignal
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
	mode       string
	tag        string
	lang       string
}

type voiceNote struct {
	id       string
	chunks   int
	received int
	bytes    int
	seen     map[int]bool
}

type rtcSignal struct {
	id       string
	chunks   int
	received int
	bytes    int
	seen     map[int]bool
}

type pref struct {
	tag  string
	lang string
}

type Matchmaker struct {
	mu sync.Mutex

	peers      map[uint64]Peer
	queue      []*waiter
	videoQueue []*waiter
	voiceQueue []*waiter
	waiters    map[uint64]*waiter
	pairByPeer map[uint64]*Pair
	pairs      map[string]*Pair
	videoGate  func() bool

	// reports[targetSession][reporterSession] = last report time.
	reports  map[string]map[string]time.Time
	banUntil map[string]time.Time
	// recent[peerID][partnerSessionKey] = expiry. Prevents Next from
	// immediately pairing the same two people again.
	recent map[uint64]map[string]time.Time
	// blocks[reporterSession][targetSession] = expiry. A report also blocks
	// that pair from meeting again for an hour, in either direction.
	blocks map[string]map[string]time.Time
	prefs  map[uint64]pref

	invites      map[string]*inviteRoom
	inviteByHost map[uint64]*inviteRoom
	inviteByPeer map[uint64]*inviteRoom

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
		recent:       map[uint64]map[string]time.Time{},
		blocks:       map[string]map[string]time.Time{},
		prefs:        map[uint64]pref{},
		invites:      map[string]*inviteRoom{},
		inviteByHost: map[uint64]*inviteRoom{},
		inviteByPeer: map[uint64]*inviteRoom{},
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

// SetVideoGate installs the schedule check for video chat. It is called while
// the matchmaker lock is held, so the implementation must not block or call
// back into the matchmaker.
func (m *Matchmaker) SetVideoGate(gate func() bool) {
	m.mu.Lock()
	m.videoGate = gate
	m.mu.Unlock()
}

func (m *Matchmaker) videoOpenLocked() bool {
	return m.videoGate != nil && m.videoGate()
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
	delete(m.prefs, id)
	delete(m.inviteByPeer, id)
	if room := m.inviteByHost[id]; room != nil {
		m.closeInviteLocked(room, false)
	}
	if w := m.waiters[id]; w != nil {
		if m.stats != nil {
			m.stats.QueueAbandon(time.Since(w.enqueuedAt), "disconnected", w.mode)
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
			m.lobbyForInviteHostLocked(partner.ID())
		}
	}
}

// Cancel removes a peer from its waiting queue and records an explicit
// cancellation. It is a no-op when the peer is not waiting.
func (m *Matchmaker) Cancel(id uint64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.leaveInviteLocked(id)
	w := m.waiters[id]
	if w == nil {
		return
	}
	if m.stats != nil {
		m.stats.QueueAbandon(time.Since(w.enqueuedAt), "cancelled", w.mode)
	}
	m.removeWaiterLocked(id)
	delete(m.prefs, id)
}

// Find leaves any current match and enqueues the peer in the text queue.
// Old clients may still send a topic field; it is ignored by the WS layer.
func (m *Matchmaker) Find(id uint64) error {
	return m.FindWithPrefs(id, false, "", "")
}

// FindVideo enqueues a peer in the video-night queue. It never matches with a
// text-only waiter and fails when the schedule is closed.
func (m *Matchmaker) FindVideo(id uint64) error {
	return m.FindWithPrefs(id, true, "", "")
}

// FindVoice enqueues a peer in the audio-only voice call queue.
func (m *Matchmaker) FindVoice(id uint64) error {
	return m.FindMode(id, "voice", "", "")
}

// FindWithPrefs is Find with optional soft preferences. Preferences are never
// stored or logged; they are only compared in memory while waiting.
func (m *Matchmaker) FindWithPrefs(id uint64, video bool, tag, lang string) error {
	mode := "text"
	if video {
		mode = "video"
	}
	return m.FindMode(id, mode, tag, lang)
}

// FindMode leaves any current match and enqueues the peer in the queue for
// mode: "text", "video" or "voice". Queues never mix.
func (m *Matchmaker) FindMode(id uint64, mode, tag, lang string) error {
	switch mode {
	case "text", "video", "voice":
	default:
		return ErrBadFrame
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	p := m.peers[id]
	if p == nil {
		return ErrNotConnected
	}
	tag = normaliseTag(tag)
	lang = normaliseLang(lang)
	m.leaveInviteLocked(id)
	m.prefs[id] = pref{tag: tag, lang: lang}
	now := time.Now()
	if m.isBannedLocked(p, now) {
		return ErrShadowBanned
	}
	if pair, ok := m.pairByPeer[id]; ok && !m.canSkipLocked(pair, id, now) {
		return ErrSkipCooldown
	}
	if mode == "video" && !m.videoOpenLocked() {
		return ErrVideoClosed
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
	err := m.findLocked(p, mode, tag, lang)
	if err == nil && m.stats != nil {
		m.stats.QueueJoin()
	}
	return err
}

func (m *Matchmaker) findLocked(p Peer, mode, tag, lang string) error {
	now := time.Now()
	if m.isBannedLocked(p, now) {
		return ErrShadowBanned
	}
	q := &m.queue
	switch mode {
	case "video":
		q = &m.videoQueue
	case "voice":
		q = &m.voiceQueue
	}
	wants := tag != "" || lang != ""
	bestIdx := -1
	bestScore := 0
	for i, w := range *q {
		candidate := w.peer
		if _, ok := m.peers[candidate.ID()]; !ok || candidate.ID() == p.ID() {
			continue
		}
		if m.incompatibleLocked(p, candidate, now) {
			continue
		}
		score := 0
		if !wants && w.tag == "" && w.lang == "" {
			score = 1
		}
		if tag != "" && w.tag == tag {
			score += 3
		}
		if lang != "" && w.lang == lang {
			score += 1
		}
		if score > bestScore {
			bestScore = score
			bestIdx = i
		}
	}
	if bestIdx >= 0 {
		candidate := (*q)[bestIdx]
		*q = append((*q)[:bestIdx], (*q)[bestIdx+1:]...)
		delete(m.waiters, candidate.peer.ID())
		m.createPairLocked(p, candidate.peer, mode)
		return nil
	}
	// No preference match yet. Once the oldest eligible waiter has waited long
	// enough, widen the net so a preference never traps someone in the queue.
	for i, w := range *q {
		if _, ok := m.peers[w.peer.ID()]; !ok || w.peer.ID() == p.ID() {
			continue
		}
		if m.incompatibleLocked(p, w.peer, now) {
			continue
		}
		if now.Sub(w.enqueuedAt) >= PrefsFallback {
			*q = append((*q)[:i], (*q)[i+1:]...)
			delete(m.waiters, w.peer.ID())
			m.createPairLocked(p, w.peer, mode)
			return nil
		}
	}
	w := &waiter{peer: p, enqueuedAt: now, mode: mode, tag: tag, lang: lang}
	m.waiters[p.ID()] = w
	*q = append(*q, w)
	return nil
}

func normaliseTag(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "tech", "music", "football", "faith", "study":
		return strings.ToLower(strings.TrimSpace(raw))
	default:
		return ""
	}
}

func normaliseLang(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "en", "sw", "fr":
		return strings.ToLower(strings.TrimSpace(raw))
	default:
		return ""
	}
}

func peerSessionKey(p Peer) string {
	if p == nil {
		return ""
	}
	if k := p.SessionKey(); k != "" {
		return k
	}
	return "peer:" + formatID(p.ID())
}

func (m *Matchmaker) incompatibleLocked(a, b Peer, now time.Time) bool {
	ka, kb := peerSessionKey(a), peerSessionKey(b)
	if ra := m.recent[a.ID()]; ra != nil {
		if until, ok := ra[kb]; ok && now.Before(until) {
			return true
		}
	}
	if rb := m.recent[b.ID()]; rb != nil {
		if until, ok := rb[ka]; ok && now.Before(until) {
			return true
		}
	}
	return m.blockedLocked(ka, kb, now) || m.blockedLocked(kb, ka, now)
}

func (m *Matchmaker) blockedLocked(a, b string, now time.Time) bool {
	if a == "" || b == "" {
		return false
	}
	set := m.blocks[a]
	if set == nil {
		return false
	}
	until, ok := set[b]
	if !ok {
		return false
	}
	if now.After(until) {
		delete(set, b)
		return false
	}
	return true
}

func (m *Matchmaker) addBlockLocked(a, b string, now time.Time) {
	if a == "" || b == "" {
		return
	}
	set := m.blocks[a]
	if set == nil {
		set = map[string]time.Time{}
		m.blocks[a] = set
	}
	if len(set) >= MaxBlockEntries {
		for key, until := range set {
			if now.After(until) {
				delete(set, key)
			}
		}
	}
	set[b] = now.Add(BlockTTL)
}

func (m *Matchmaker) recordRecentLocked(a, b Peer) {
	now := time.Now()
	add := func(id uint64, other Peer) {
		if id == 0 || other == nil {
			return
		}
		key := peerSessionKey(other)
		if key == "" {
			return
		}
		set := m.recent[id]
		if set == nil {
			set = map[string]time.Time{}
			m.recent[id] = set
		}
		for k, until := range set {
			if now.After(until) {
				delete(set, k)
			}
		}
		set[key] = now.Add(RecentPartnerTTL)
		if len(set) > MaxRecentPartners {
			for k := range set {
				delete(set, k)
				break
			}
		}
	}
	add(a.ID(), b)
	add(b.ID(), a)
}

func (m *Matchmaker) createPairLocked(a, b Peer, mode string) {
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
	pair := &Pair{ID: hex.EncodeToString(idBytes), A: a, B: b, Started: time.Now(), Video: mode == "video", Voice: mode == "voice"}
	delete(m.finished, a.ID())
	delete(m.finished, b.ID())
	m.pairs[pair.ID] = pair
	m.pairByPeer[a.ID()] = pair
	m.pairByPeer[b.ID()] = pair
	m.recordRecentLocked(a, b)

	// Do not send either side's country (or the derived distance), ever.
	matched := map[string]any{"type": "matched", "pair_id": pair.ID}
	if mode == "video" || mode == "voice" {
		matched["mode"] = mode
	}
	send(a, matched)
	send(b, matched)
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
	drop := func(q []*waiter) []*waiter {
		out := q[:0]
		for _, w := range q {
			if w.peer.ID() != peerID {
				out = append(out, w)
			}
		}
		return out
	}
	m.queue = drop(m.queue)
	m.videoQueue = drop(m.videoQueue)
	m.voiceQueue = drop(m.voiceQueue)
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

// RTCStart, RTCChunk and RTCEnd relay an encrypted WebRTC signalling blob
// between the two peers of a video-night pair. The server only checks chunk
// framing and byte caps; it never parses SDP or ICE and keeps no bytes after
// the last chunk is forwarded.
func (m *Matchmaker) RTCStart(id uint64, sigID string, chunks int, ivB64 string) error {
	if !validVoiceNoteID(sigID) || chunks <= 0 || chunks > MaxSignalChunks {
		return ErrSignalInvalid
	}
	iv, err := decodeB64(ivB64)
	if err != nil || len(iv) == 0 || len(iv) > MaxIVBytes {
		return ErrSignalInvalid
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	pair := m.pairByPeer[id]
	if pair == nil {
		return ErrNotPaired
	}
	if !pair.Video && !pair.Voice {
		return ErrSignalInvalid
	}
	if pair.SignalActive == nil {
		pair.SignalActive = map[uint64]*rtcSignal{}
	}
	if pair.SignalActive[id] != nil {
		return ErrSignalInvalid
	}
	partner := pair.other(id)
	if partner == nil {
		return ErrNotPaired
	}
	pair.SignalActive[id] = &rtcSignal{id: sigID, chunks: chunks, seen: map[int]bool{}}
	partner.Send(mustJSON(map[string]any{
		"type": "rtc_start", "id": sigID, "chunks": chunks,
		"iv": base64.StdEncoding.EncodeToString(iv),
	}))
	return nil
}

func (m *Matchmaker) RTCChunk(id uint64, sigID string, seq int, dataB64 string) error {
	data, err := decodeB64(dataB64)
	if err != nil || len(data) == 0 {
		return ErrSignalInvalid
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	pair := m.pairByPeer[id]
	if pair == nil {
		return ErrNotPaired
	}
	if !pair.Video && !pair.Voice {
		return ErrSignalInvalid
	}
	active := pair.SignalActive[id]
	if active == nil || active.id != sigID || seq < 0 || seq >= active.chunks || active.seen[seq] {
		return ErrSignalInvalid
	}
	if active.bytes+len(data) > MaxSignalBytes {
		return ErrSignalTooLarge
	}
	active.bytes += len(data)
	active.seen[seq] = true
	active.received++
	partner := pair.other(id)
	if partner == nil {
		return ErrNotPaired
	}
	partner.Send(mustJSON(map[string]any{
		"type": "rtc_chunk", "id": sigID, "seq": seq,
		"data": base64.StdEncoding.EncodeToString(data),
	}))
	return nil
}

func (m *Matchmaker) RTCEnd(id uint64, sigID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	pair := m.pairByPeer[id]
	if pair == nil {
		return ErrNotPaired
	}
	if !pair.Video && !pair.Voice {
		return ErrSignalInvalid
	}
	active := pair.SignalActive[id]
	if active == nil || active.id != sigID || active.received != active.chunks {
		return ErrSignalInvalid
	}
	delete(pair.SignalActive, id)
	partner := pair.other(id)
	if partner == nil {
		return ErrNotPaired
	}
	partner.Send(mustJSON(map[string]any{"type": "rtc_end", "id": sigID}))
	return nil
}

// StickerStart, StickerChunk and StickerEnd relay an encrypted custom sticker
// image between paired peers. Like media signalling, the server only checks
// framing and byte caps; sticker bytes are never retained or parsed.
func (m *Matchmaker) StickerStart(id uint64, stickerID, mime string, chunks int, ivB64 string) error {
	if !validVoiceNoteID(stickerID) || !allowedStickerMimes[mime] || chunks <= 0 || chunks > MaxStickerChunks {
		return ErrSignalInvalid
	}
	iv, err := decodeB64(ivB64)
	if err != nil || len(iv) == 0 || len(iv) > MaxIVBytes {
		return ErrSignalInvalid
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	pair := m.pairByPeer[id]
	if pair == nil {
		return ErrNotPaired
	}
	if pair.StickerActive == nil {
		pair.StickerActive = map[uint64]*rtcSignal{}
	}
	if pair.StickerActive[id] != nil {
		return ErrSignalInvalid
	}
	partner := pair.other(id)
	if partner == nil {
		return ErrNotPaired
	}
	pair.StickerActive[id] = &rtcSignal{id: stickerID, chunks: chunks, seen: map[int]bool{}}
	partner.Send(mustJSON(map[string]any{
		"type": "stk_start", "id": stickerID, "mime": mime, "chunks": chunks,
		"iv": base64.StdEncoding.EncodeToString(iv),
	}))
	return nil
}

func (m *Matchmaker) StickerChunk(id uint64, stickerID string, seq int, dataB64 string) error {
	data, err := decodeB64(dataB64)
	if err != nil || len(data) == 0 {
		return ErrSignalInvalid
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	pair := m.pairByPeer[id]
	if pair == nil {
		return ErrNotPaired
	}
	active := pair.StickerActive[id]
	if active == nil || active.id != stickerID || seq < 0 || seq >= active.chunks || active.seen[seq] {
		return ErrSignalInvalid
	}
	if active.bytes+len(data) > MaxStickerBytes {
		return ErrSignalTooLarge
	}
	active.bytes += len(data)
	active.seen[seq] = true
	active.received++
	partner := pair.other(id)
	if partner == nil {
		return ErrNotPaired
	}
	partner.Send(mustJSON(map[string]any{
		"type": "stk_chunk", "id": stickerID, "seq": seq,
		"data": base64.StdEncoding.EncodeToString(data),
	}))
	return nil
}

func (m *Matchmaker) StickerEnd(id uint64, stickerID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	pair := m.pairByPeer[id]
	if pair == nil {
		return ErrNotPaired
	}
	active := pair.StickerActive[id]
	if active == nil || active.id != stickerID || active.received != active.chunks {
		return ErrSignalInvalid
	}
	delete(pair.StickerActive, id)
	partner := pair.other(id)
	if partner == nil {
		return ErrNotPaired
	}
	partner.Send(mustJSON(map[string]any{"type": "stk_end", "id": stickerID}))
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
	if pair.Video && !m.videoOpenLocked() {
		return ErrVideoClosed
	}
	m.removeWaiterLocked(id)
	msgs := pair.Msgs
	partner := pair.other(id)
	mode := "text"
	if pair.Video {
		mode = "video"
	} else if pair.Voice {
		mode = "voice"
	}
	m.removePairLocked(pair)
	m.finished[id] = finishedPair{pairID: pair.ID, partnerCountry: country(partner), partnerKey: sessionKey(partner), msgs: msgs}
	if partner != nil && partner.ID() != 0 {
		m.finished[partner.ID()] = finishedPair{pairID: pair.ID, partnerCountry: country(p), partnerKey: p.SessionKey(), msgs: msgs}
		send(partner, map[string]any{"type": "partner_left", "messages": msgs})
		m.lobbyForInviteHostLocked(partner.ID())
	}
	if room := m.inviteByHost[id]; room != nil {
		m.inviteLobbyFrameLocked(room)
		return nil
	}
	pr := m.prefs[id]
	return m.findLocked(p, mode, pr.tag, pr.lang)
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
	m.addBlockLocked(reporterKey, targetKey, now)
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
	for id, set := range m.recent {
		for key, until := range set {
			if now.After(until) {
				delete(set, key)
			}
		}
		if len(set) == 0 {
			delete(m.recent, id)
		}
	}
	for reporter, set := range m.blocks {
		for target, until := range set {
			if now.After(until) {
				delete(set, target)
			}
		}
		if len(set) == 0 {
			delete(m.blocks, reporter)
		}
	}
}

// Waiting returns the number of live waiters in the text and video queues.
func (m *Matchmaker) Waiting() (text, video int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.queue), len(m.videoQueue)
}

// WaitingVoice returns the number of live waiters in the voice call queue.
func (m *Matchmaker) WaitingVoice() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.voiceQueue)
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
