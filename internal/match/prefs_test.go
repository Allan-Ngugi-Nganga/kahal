package match

import (
	"testing"
	"time"
)

func TestRecentPartnerBlocksImmediateRematch(t *testing.T) {
	m := New()
	a, b := newFake(1, "KE", "sa"), newFake(2, "US", "sb")
	m.Connect(a)
	m.Connect(b)
	pair(t, m, a, b)
	m.mu.Lock()
	m.pairByPeer[a.id].Started = time.Now().Add(-SkipCooldown - time.Second)
	m.mu.Unlock()
	if err := m.Skip(a.id); err != nil {
		t.Fatal(err)
	}
	b.next(t, "partner_left")
	if err := m.Find(b.id); err != nil {
		t.Fatal(err)
	}
	if m.ActivePairs() != 0 {
		t.Fatalf("recent partners rematched: active=%d", m.ActivePairs())
	}
	a.none(t, 20*time.Millisecond)
	b.none(t, 10*time.Millisecond)
}

func TestReportBlocksRematchForAnHour(t *testing.T) {
	m := New()
	a, b := newFake(1, "KE", "sa"), newFake(2, "US", "sb")
	m.Connect(a)
	m.Connect(b)
	pair(t, m, a, b)
	if err := m.Report(a.id); err != nil {
		t.Fatal(err)
	}
	a.next(t, "reported")
	m.mu.Lock()
	m.pairByPeer[a.id].Started = time.Now().Add(-SkipCooldown - time.Second)
	m.mu.Unlock()
	if err := m.Skip(a.id); err != nil {
		t.Fatal(err)
	}
	b.next(t, "partner_left")
	if err := m.Find(b.id); err != nil {
		t.Fatal(err)
	}
	if m.ActivePairs() != 0 {
		t.Fatalf("reported pair rematched: active=%d", m.ActivePairs())
	}
}

func TestSoftTagPreferenceMatchesSharedTagFirst(t *testing.T) {
	m := New()
	a, b, c := newFake(1, "KE", "sa"), newFake(2, "US", "sb"), newFake(3, "KE", "sc")
	for _, p := range []*fakePeer{a, b, c} {
		m.Connect(p)
	}
	if err := m.FindWithPrefs(a.id, false, "tech", ""); err != nil {
		t.Fatal(err)
	}
	if err := m.FindWithPrefs(b.id, false, "music", ""); err != nil {
		t.Fatal(err)
	}
	a.none(t, 20*time.Millisecond)
	b.none(t, 10*time.Millisecond)
	if err := m.FindWithPrefs(c.id, false, "tech", ""); err != nil {
		t.Fatal(err)
	}
	am := a.next(t, "matched")
	cm := c.next(t, "matched")
	if am["pair_id"] == "" || am["pair_id"] != cm["pair_id"] {
		t.Fatalf("shared tag did not match first: %v / %v", am, cm)
	}
	b.none(t, 10*time.Millisecond)
	if text, _ := m.Waiting(); text != 1 {
		t.Fatalf("waiting = %d, want the music waiter", text)
	}
}

func TestSoftPreferenceFallsBackAfterWait(t *testing.T) {
	m := New()
	a, b := newFake(1, "KE", "sa"), newFake(2, "US", "sb")
	m.Connect(a)
	m.Connect(b)
	if err := m.FindWithPrefs(a.id, false, "tech", ""); err != nil {
		t.Fatal(err)
	}
	m.mu.Lock()
	m.waiters[a.id].enqueuedAt = time.Now().Add(-PrefsFallback - time.Second)
	m.mu.Unlock()
	if err := m.FindWithPrefs(b.id, false, "music", ""); err != nil {
		t.Fatal(err)
	}
	a.next(t, "matched")
	b.next(t, "matched")
	if m.ActivePairs() != 1 {
		t.Fatalf("fallback did not pair: active=%d", m.ActivePairs())
	}
}

func TestLanguagePreferenceAndWaitingCounts(t *testing.T) {
	m := New()
	a, b := newFake(1, "KE", "sa"), newFake(2, "US", "sb")
	m.Connect(a)
	m.Connect(b)
	m.SetVideoGate(func() bool { return true })
	if err := m.FindWithPrefs(a.id, false, "", "sw"); err != nil {
		t.Fatal(err)
	}
	if err := m.FindWithPrefs(b.id, true, "", "sw"); err != nil {
		t.Fatal(err)
	}
	text, video := m.Waiting()
	if text != 1 || video != 1 || m.ActivePairs() != 0 {
		t.Fatalf("queues text=%d video=%d active=%d", text, video, m.ActivePairs())
	}
}
