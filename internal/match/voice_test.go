package match

import "testing"

func TestVoiceQueuePairsOnlyWithVoice(t *testing.T) {
	m := New()
	m.SetVideoGate(func() bool { return true })
	a, b, c := newFake(1, "KE", "sa"), newFake(2, "US", "sb"), newFake(3, "KE", "sc")
	for _, p := range []*fakePeer{a, b, c} {
		m.Connect(p)
	}
	if err := m.Find(a.id); err != nil {
		t.Fatal(err)
	}
	if err := m.FindVideo(b.id); err != nil {
		t.Fatal(err)
	}
	if err := m.FindVoice(c.id); err != nil {
		t.Fatal(err)
	}
	a.none(t, 15*60)
	b.none(t, 15*60)
	if m.ActivePairs() != 0 {
		t.Fatalf("queues mixed: active=%d", m.ActivePairs())
	}
	if err := m.FindVoice(a.id); err != nil {
		t.Fatal(err)
	}
	am := a.next(t, "matched")
	cm := c.next(t, "matched")
	if am["mode"] != "voice" || cm["mode"] != "voice" {
		t.Fatalf("matched modes = %v / %v", am["mode"], cm["mode"])
	}
	if am["pair_id"] == "" || am["pair_id"] != cm["pair_id"] {
		t.Fatalf("not paired together: %v / %v", am, cm)
	}
}

func TestVoicePairAllowsSignallingAndSkipRequeuesVoice(t *testing.T) {
	m := New()
	a, b := newFake(1, "KE", "sa"), newFake(2, "US", "sb")
	m.Connect(a)
	m.Connect(b)
	if err := m.FindVoice(a.id); err != nil {
		t.Fatal(err)
	}
	if err := m.FindVoice(b.id); err != nil {
		t.Fatal(err)
	}
	a.next(t, "matched")
	b.next(t, "matched")
	if err := m.RTCStart(a.id, "0123456789abcdef", 1, "AAAAAAAAAAAAAAAA"); err != nil {
		t.Fatalf("voice signal rejected: %v", err)
	}
	b.next(t, "rtc_start")
	if err := m.RTCChunk(a.id, "0123456789abcdef", 0, "AQID"); err != nil {
		t.Fatalf("voice chunk rejected: %v", err)
	}
	if err := m.RTCEnd(a.id, "0123456789abcdef"); err != nil {
		t.Fatalf("voice signal end rejected: %v", err)
	}
	m.mu.Lock()
	m.pairByPeer[a.id].Started = m.pairByPeer[a.id].Started.Add(-SkipCooldown - 1)
	m.mu.Unlock()
	if err := m.Skip(a.id); err != nil {
		t.Fatal(err)
	}
	b.next(t, "partner_left")
	if err := m.FindVoice(b.id); err != nil {
		t.Fatal(err)
	}
	// a is requeued in voice, b joins voice: they are recent partners so they
	// should not immediately rematch each other.
	if m.ActivePairs() != 0 {
		t.Fatalf("recent voice partners rematched")
	}
	if m.WaitingVoice() != 2 {
		t.Fatalf("voice waiters = %d, want 2", m.WaitingVoice())
	}
}
