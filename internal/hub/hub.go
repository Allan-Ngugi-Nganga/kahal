// Package hub owns the sharded in-memory presence registry, the 200ms
// coalescing loop and the 50-message ring buffer. Nothing in this package
// touches the disk.
package hub

import (
	"bytes"
	"context"
	"encoding/json"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gobwas/ws"
)

const (
	shardCount    = 64
	ringCapacity  = 50
	coalesceEvery = 200 * time.Millisecond
)

type Message struct {
	ID      uint64 `json:"id"`
	Handle  string `json:"handle"`
	Country string `json:"country"`
	Text    string `json:"text"`
	TS      int64  `json:"ts"`
}

type Envelope struct {
	Type     string    `json:"type"`
	Backlog  bool      `json:"backlog,omitempty"`
	Messages []Message `json:"messages"`
}

// Peer is the minimal client surface the hub needs. Send must never block.
type Peer interface {
	ID() uint64
	Send([]byte) bool
	Country() string
}

type shard struct {
	mu    sync.RWMutex
	peers map[uint64]Peer
}

type Hub struct {
	broker Broker

	shards [shardCount]shard

	ringMu sync.RWMutex
	ring   []Message

	nextID    atomic.Uint64
	accepted  atomic.Uint64
	slowDrops atomic.Uint64

	latMu     sync.Mutex
	latencies []float64

	rateMu   sync.Mutex
	rateRing [1024]int64
	ratePos  int
	rateN    int
}

func New(broker Broker) *Hub {
	if broker == nil {
		broker = NewMemoryBroker(4096)
	}
	h := &Hub{broker: broker, ring: make([]Message, 0, ringCapacity)}
	for i := range h.shards {
		h.shards[i].peers = make(map[uint64]Peer)
	}
	return h
}

func (h *Hub) Broker() Broker { return h.broker }

// Publish assigns an id and hands the message to the broker. The coalescing
// loop serializes a batch exactly once.
func (h *Hub) Publish(ctx context.Context, m Message) (uint64, error) {
	if m.ID == 0 {
		m.ID = h.nextID.Add(1)
	}
	if m.TS == 0 {
		m.TS = time.Now().UnixMilli()
	}
	if err := h.broker.Publish(ctx, m); err != nil {
		return m.ID, err
	}
	h.accepted.Add(1)
	h.noteRate(time.Now())
	return m.ID, nil
}

// Run is the 200ms coalescing loop. It drains everything queued in a tick,
// builds one frame and fans it out.
func (h *Hub) Run(ctx context.Context) {
	ticker := time.NewTicker(coalesceEvery)
	defer ticker.Stop()
	in := h.broker.Messages()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if in == nil {
				continue
			}
			var batch []Message
			for {
				select {
				case m, ok := <-in:
					if !ok {
						in = nil
						goto drained
					}
					batch = append(batch, m)
				default:
					goto drained
				}
			}
		drained:
			if len(batch) > 0 {
				h.flush(batch)
			}
		}
	}
}

func (h *Hub) flush(batch []Message) {
	start := time.Now()
	h.appendRing(batch)
	payload, err := json.Marshal(Envelope{Type: "messages", Messages: batch})
	if err != nil {
		return
	}
	frame := textFrame(payload)
	h.fanout(frame)
	h.latMu.Lock()
	if len(h.latencies) >= 512 {
		copy(h.latencies, h.latencies[1:])
		h.latencies = h.latencies[:511]
	}
	h.latencies = append(h.latencies, float64(time.Since(start).Microseconds())/1000)
	h.latMu.Unlock()
}

func (h *Hub) appendRing(batch []Message) {
	h.ringMu.Lock()
	defer h.ringMu.Unlock()
	h.ring = append(h.ring, batch...)
	if len(h.ring) > ringCapacity {
		h.ring = h.ring[len(h.ring)-ringCapacity:]
	}
}

func (h *Hub) fanout(frame []byte) {
	for i := range h.shards {
		sh := &h.shards[i]
		sh.mu.RLock()
		for _, p := range sh.peers {
			if !p.Send(frame) {
				h.slowDrops.Add(1)
			}
		}
		sh.mu.RUnlock()
	}
}

func textFrame(payload []byte) []byte {
	var buf bytes.Buffer
	_ = ws.WriteFrame(&buf, ws.NewFrame(ws.OpText, true, payload))
	out := make([]byte, buf.Len())
	copy(out, buf.Bytes())
	return out
}

// FrameText is the one place application JSON becomes a pre-framed WebSocket
// packet. The returned slice is immutable and safe to fan out.
func FrameText(payload []byte) []byte { return textFrame(payload) }

// BroadcastPayload frames one application payload once and sends it to all
// peers. Used for telemetry and system notices, which do not enter the ring.
func (h *Hub) BroadcastPayload(payload []byte) {
	h.fanout(textFrame(payload))
}

// BroadcastSystem sends a system JSON frame to every peer.
func (h *Hub) BroadcastSystem(text string) {
	payload, _ := json.Marshal(map[string]any{"type": "system", "message": text, "ts": time.Now().UnixMilli()})
	h.BroadcastPayload(payload)
}

// Join registers p and returns one pre-framed backlog packet (or nil).
func (h *Hub) Join(p Peer) []byte {
	idx := p.ID() % shardCount
	sh := &h.shards[idx]
	sh.mu.Lock()
	sh.peers[p.ID()] = p
	sh.mu.Unlock()

	h.ringMu.RLock()
	if len(h.ring) == 0 {
		h.ringMu.RUnlock()
		return nil
	}
	msgs := make([]Message, len(h.ring))
	copy(msgs, h.ring)
	h.ringMu.RUnlock()
	payload, err := json.Marshal(Envelope{Type: "messages", Backlog: true, Messages: msgs})
	if err != nil {
		return nil
	}
	return textFrame(payload)
}

func (h *Hub) Leave(id uint64) {
	sh := &h.shards[id%shardCount]
	sh.mu.Lock()
	delete(sh.peers, id)
	sh.mu.Unlock()
}

func (h *Hub) PeerCount() int {
	n := 0
	for i := range h.shards {
		h.shards[i].mu.RLock()
		n += len(h.shards[i].peers)
		h.shards[i].mu.RUnlock()
	}
	return n
}

func (h *Hub) Countries() map[string]int {
	out := make(map[string]int)
	for i := range h.shards {
		h.shards[i].mu.RLock()
		for _, p := range h.shards[i].peers {
			c := p.Country()
			if c == "" {
				c = "XX"
			}
			out[c]++
		}
		h.shards[i].mu.RUnlock()
	}
	return out
}

func (h *Hub) SlowDrops() uint64     { return h.slowDrops.Load() }
func (h *Hub) MessagesTotal() uint64 { return h.accepted.Load() }

func (h *Hub) noteRate(now time.Time) {
	h.rateMu.Lock()
	h.rateRing[h.ratePos] = now.UnixNano()
	h.ratePos = (h.ratePos + 1) % len(h.rateRing)
	if h.rateN < len(h.rateRing) {
		h.rateN++
	}
	h.rateMu.Unlock()
}

// MsgPerSec counts accepted messages in the trailing second.
func (h *Hub) MsgPerSec(now time.Time) float64 {
	cutoff := now.Add(-time.Second).UnixNano()
	h.rateMu.Lock()
	defer h.rateMu.Unlock()
	var n int
	for i := 0; i < h.rateN; i++ {
		if h.rateRing[i] >= cutoff {
			n++
		}
	}
	return float64(n)
}

func (h *Hub) P99MS() float64 {
	h.latMu.Lock()
	if len(h.latencies) == 0 {
		h.latMu.Unlock()
		return 0
	}
	cp := append([]float64(nil), h.latencies...)
	h.latMu.Unlock()
	sort.Float64s(cp)
	idx := int(float64(len(cp)-1) * 0.99)
	return cp[idx]
}
