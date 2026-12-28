package hub

import (
	"bytes"
	"context"
	"encoding/json"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gobwas/ws"
)

type fakePeer struct {
	id      uint64
	country string
	ch      chan []byte
}

func (p *fakePeer) ID() uint64      { return p.id }
func (p *fakePeer) Country() string { return p.country }
func (p *fakePeer) Send(f []byte) bool {
	select {
	case p.ch <- f:
		return true
	default:
		return false
	}
}

func decodeText(t *testing.T, raw []byte) []byte {
	t.Helper()
	f, err := ws.ReadFrame(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("read frame: %v", err)
	}
	f = ws.UnmaskFrameInPlace(f)
	if f.Header.OpCode != ws.OpText {
		t.Fatalf("opcode = %v, want text", f.Header.OpCode)
	}
	return f.Payload
}

func TestCoalescesAmessagesIntoOneFrame(t *testing.T) {
	mb := NewMemoryBroker(16)
	h := New(mb)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go h.Run(ctx)
	p := &fakePeer{id: 1, country: "KE", ch: make(chan []byte, 4)}
	h.Join(p)
	for i := 0; i < 3; i++ {
		if _, err := h.Publish(ctx, Message{Handle: "cobalt-otter-19", Country: "KE", Text: "hi"}); err != nil {
			t.Fatal(err)
		}
	}
	select {
	case f := <-p.ch:
		payload := decodeText(t, f)
		var env Envelope
		if err := json.Unmarshal(payload, &env); err != nil {
			t.Fatal(err)
		}
		if env.Type != "messages" || len(env.Messages) != 3 {
			t.Fatalf("envelope = %+v", env)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no coalesced frame")
	}
}

func TestRingIsBoundedAndBacklogIsSentOnJoin(t *testing.T) {
	h := New(NewMemoryBroker(128))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go h.Run(ctx)
	p := &fakePeer{id: 1, ch: make(chan []byte, 16)}
	h.Join(p)
	for i := 0; i < 60; i++ {
		_, _ = h.Publish(ctx, Message{Handle: "a", Text: "m"})
	}
	// Drain the live broadcasts and wait for the coalescer to append the ring.
	deadline := time.After(2 * time.Second)
	for {
		select {
		case <-p.ch:
		case <-deadline:
			t.Fatal("timed out draining")
		default:
			h.ringMu.RLock()
			n := len(h.ring)
			h.ringMu.RUnlock()
			if n == 50 {
				goto ready
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
ready:
	p2 := &fakePeer{id: 2, ch: make(chan []byte, 16)}
	backlog := h.Join(p2)
	if backlog == nil {
		t.Fatal("expected backlog frame")
	}
	var env Envelope
	if err := json.Unmarshal(decodeText(t, backlog), &env); err != nil {
		t.Fatal(err)
	}
	if !env.Backlog || len(env.Messages) != 50 {
		t.Fatalf("backlog = %+v", env)
	}
}

func TestValkeyBrokerIsStubbed(t *testing.T) {
	b := &ValkeyBroker{}
	if err := b.Publish(context.Background(), Message{}); err != ErrNotImplemented {
		t.Fatalf("err = %v", err)
	}
}

type benchPeer struct {
	id uint64
	n  atomic.Uint64
}

func (p *benchPeer) ID() uint64       { return p.id }
func (p *benchPeer) Country() string  { return "KE" }
func (p *benchPeer) Send([]byte) bool { p.n.Add(1); return true }

func BenchmarkFanoutZeroAlloc(b *testing.B) {
	h := New(nil)
	for i := 0; i < 512; i++ {
		h.Join(&benchPeer{id: uint64(i + 1)})
	}
	frame := FrameText([]byte(`{"type":"messages","messages":[]}`))
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		h.fanout(frame)
	}
}
