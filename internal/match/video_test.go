package match

import (
	"encoding/base64"
	"errors"
	"testing"
	"time"
)

func pairVideo(t *testing.T, m *Matchmaker, a, b *fakePeer) {
	t.Helper()
	if err := m.FindVideo(a.id); err != nil {
		t.Fatal(err)
	}
	if err := m.FindVideo(b.id); err != nil {
		t.Fatal(err)
	}
	for _, p := range []*fakePeer{a, b} {
		got := p.next(t, "matched")
		if got["pair_id"] == "" || got["mode"] != "video" {
			t.Fatalf("video matched frame: %v", got)
		}
	}
}

func TestVideoQueueIsSeparateAndMarked(t *testing.T) {
	m := New()
	m.SetVideoGate(func() bool { return true })
	a, b, c := newFake(1, "KE", "sa"), newFake(2, "US", "sb"), newFake(3, "KE", "sc")
	for _, p := range []*fakePeer{a, b, c} {
		m.Connect(p)
	}
	if err := m.FindVideo(a.id); err != nil {
		t.Fatal(err)
	}
	if err := m.Find(b.id); err != nil {
		t.Fatal(err)
	}
	// A text waiter must not match a video waiter.
	b.none(t, 30*time.Millisecond)
	a.none(t, 10*time.Millisecond)
	if err := m.FindVideo(c.id); err != nil {
		t.Fatal(err)
	}
	am := a.next(t, "matched")
	cm := c.next(t, "matched")
	if am["pair_id"] != cm["pair_id"] || am["mode"] != "video" {
		t.Fatalf("video pair frames: %v / %v", am, cm)
	}
	if m.ActivePairs() != 1 {
		t.Fatalf("active pairs = %d, want 1 video pair", m.ActivePairs())
	}
}

func TestVideoSkipRequeuesIntoVideoQueue(t *testing.T) {
	m := New()
	m.SetVideoGate(func() bool { return true })
	a, b, c := newFake(1, "KE", "sa"), newFake(2, "US", "sb"), newFake(3, "KE", "sc")
	for _, p := range []*fakePeer{a, b, c} {
		m.Connect(p)
	}
	pairVideo(t, m, a, b)
	if err := m.FindVideo(c.id); err != nil {
		t.Fatal(err)
	}
	m.mu.Lock()
	m.pairByPeer[a.id].Started = time.Now().Add(-SkipCooldown - time.Second)
	m.mu.Unlock()
	if err := m.Skip(a.id); err != nil {
		t.Fatal(err)
	}
	b.next(t, "partner_left")
	if got := a.next(t, "matched"); got["mode"] != "video" {
		t.Fatalf("skip requeued as text: %v", got)
	}
	if got := c.next(t, "matched"); got["mode"] != "video" {
		t.Fatalf("video waiter frame: %v", got)
	}
}

func TestVideoGateClosed(t *testing.T) {
	m := New()
	m.SetVideoGate(func() bool { return false })
	a := newFake(1, "KE", "sa")
	m.Connect(a)
	if err := m.FindVideo(a.id); !errors.Is(err, ErrVideoClosed) {
		t.Fatalf("FindVideo closed = %v, want ErrVideoClosed", err)
	}
	m.SetVideoGate(func() bool { return true })
	if err := m.FindVideo(a.id); err != nil {
		t.Fatalf("FindVideo open = %v", err)
	}
}

func TestVideoSignalRelayAndValidation(t *testing.T) {
	m := New()
	m.SetVideoGate(func() bool { return true })
	a, b := newFake(1, "KE", "sa"), newFake(2, "US", "sb")
	m.Connect(a)
	m.Connect(b)
	pairVideo(t, m, a, b)
	const id = "0123456789abcdef"
	iv := base64.StdEncoding.EncodeToString([]byte("0123456789ab"))
	if err := m.RTCStart(a.id, id, 2, iv); err != nil {
		t.Fatal(err)
	}
	start := b.next(t, "rtc_start")
	if start["id"] != id || Number(start["chunks"]) != 2 {
		t.Fatalf("rtc_start: %v", start)
	}
	if err := m.RTCChunk(a.id, id, 0, base64.StdEncoding.EncodeToString([]byte("one"))); err != nil {
		t.Fatal(err)
	}
	b.next(t, "rtc_chunk")
	// Ending before every chunk arrives is invalid.
	if err := m.RTCEnd(a.id, id); !errors.Is(err, ErrSignalInvalid) {
		t.Fatalf("premature end = %v, want ErrSignalInvalid", err)
	}
	if err := m.RTCChunk(a.id, id, 1, base64.StdEncoding.EncodeToString([]byte("two"))); err != nil {
		t.Fatal(err)
	}
	b.next(t, "rtc_chunk")
	if err := m.RTCEnd(a.id, id); err != nil {
		t.Fatal(err)
	}
	b.next(t, "rtc_end")
	if err := m.RTCStart(a.id, "nothex", 1, iv); !errors.Is(err, ErrSignalInvalid) {
		t.Fatalf("bad id = %v", err)
	}
	if err := m.RTCStart(a.id, id, MaxSignalChunks+1, iv); !errors.Is(err, ErrSignalInvalid) {
		t.Fatalf("too many chunks = %v", err)
	}
}

func TestVideoPairDoesNotRevealCountry(t *testing.T) {
	m := New()
	m.SetVideoGate(func() bool { return true })
	a, b := newFake(1, "KE", "sa"), newFake(2, "US", "sb")
	m.Connect(a)
	m.Connect(b)
	pairVideo(t, m, a, b)
	iv := base64.StdEncoding.EncodeToString([]byte("0123456789ab"))
	ct := base64.StdEncoding.EncodeToString([]byte("cipher"))
	// Even after the text threshold, a video pair must not leak country/distance.
	for i := 0; i < RevealAfterMessages; i++ {
		if err := m.RelayMsg(a.id, iv, ct); err != nil {
			t.Fatal(err)
		}
		b.next(t, "msg")
		if err := m.RelayMsg(b.id, iv, ct); err != nil {
			t.Fatal(err)
		}
		a.next(t, "msg")
	}
	for _, p := range []*fakePeer{a, b} {
		deadline := time.After(30 * time.Millisecond)
		for {
			select {
			case frame := <-p.ch:
				if frame["type"] == "reveal" {
					t.Fatalf("video pair leaked country: %v", frame)
				}
			case <-deadline:
				goto nextPeer
			}
		}
	nextPeer:
	}
}

func TestSignalRejectedOnTextPair(t *testing.T) {
	m := New()
	a, b := newFake(1, "KE", "sa"), newFake(2, "US", "sb")
	m.Connect(a)
	m.Connect(b)
	pair(t, m, a, b)
	iv := base64.StdEncoding.EncodeToString([]byte("0123456789ab"))
	if err := m.RTCStart(a.id, "0123456789abcdef", 1, iv); !errors.Is(err, ErrSignalInvalid) {
		t.Fatalf("signal on text pair = %v, want ErrSignalInvalid", err)
	}
}

func Number(v any) int {
	switch n := v.(type) {
	case float64:
		return int(n)
	case int:
		return n
	default:
		return 0
	}
}
