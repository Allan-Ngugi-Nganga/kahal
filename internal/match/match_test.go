package match

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"
)

type fakePeer struct {
	id      uint64
	country string
	session string
	ch      chan map[string]any
}

func newFake(id uint64, country, session string) *fakePeer {
	return &fakePeer{id: id, country: country, session: session, ch: make(chan map[string]any, 128)}
}

func (p *fakePeer) ID() uint64         { return p.id }
func (p *fakePeer) Country() string    { return p.country }
func (p *fakePeer) SessionKey() string { return p.session }
func (p *fakePeer) Send(payload []byte) bool {
	var m map[string]any
	if err := json.Unmarshal(payload, &m); err != nil {
		return false
	}
	p.ch <- m
	return true
}

func (p *fakePeer) next(t *testing.T, typ string) map[string]any {
	t.Helper()
	deadline := time.After(2 * time.Second)
	for {
		select {
		case m := <-p.ch:
			if typ == "" || m["type"] == typ {
				return m
			}
		case <-deadline:
			t.Fatalf("peer %d: timed out waiting for %q", p.id, typ)
		}
	}
}

func (p *fakePeer) none(t *testing.T, wait time.Duration) {
	t.Helper()
	select {
	case m := <-p.ch:
		t.Fatalf("peer %d: unexpected frame %v", p.id, m)
	case <-time.After(wait):
	}
}

func pair(t *testing.T, m *Matchmaker, a, b *fakePeer, topic string) {
	t.Helper()
	if err := m.Find(a.id, topic); err != nil {
		t.Fatal(err)
	}
	if err := m.Find(b.id, topic); err != nil {
		t.Fatal(err)
	}
	if got := a.next(t, "matched"); got["pair_id"] == "" {
		t.Fatalf("missing pair_id: %v", got)
	}
	if got := b.next(t, "matched"); got["pair_id"] == "" {
		t.Fatalf("missing pair_id: %v", got)
	}
}

func TestPairingExchangesCountryAndDistance(t *testing.T) {
	m := New()
	a, b := newFake(1, "KE", "sa"), newFake(2, "US", "sb")
	m.Connect(a)
	m.Connect(b)
	if err := m.Find(a.id, ""); err != nil {
		t.Fatal(err)
	}
	if err := m.Find(b.id, ""); err != nil {
		t.Fatal(err)
	}
	am := a.next(t, "matched")
	bm := b.next(t, "matched")
	if am["peer_country"] != "US" || bm["peer_country"] != "KE" {
		t.Fatalf("countries: %v / %v", am, bm)
	}
	if am["pair_id"] != bm["pair_id"] {
		t.Fatal("pair ids differ")
	}
	if d, ok := am["distance_km"].(float64); !ok || d < 5000 || d > 20000 {
		t.Fatalf("distance = %v", am["distance_km"])
	}
	if m.Online() != 2 || m.ActivePairs() != 1 || m.CountriesCount() != 2 {
		t.Fatalf("stats: online=%d pairs=%d countries=%d", m.Online(), m.ActivePairs(), m.CountriesCount())
	}
}

func TestTopicQueuesDoNotCross(t *testing.T) {
	m := New()
	m.SetFallbackAfter(5 * time.Second)
	a, b := newFake(1, "KE", "sa"), newFake(2, "DE", "sb")
	m.Connect(a)
	m.Connect(b)
	if err := m.Find(a.id, "music"); err != nil {
		t.Fatal(err)
	}
	if err := m.Find(b.id, "tech"); err != nil {
		t.Fatal(err)
	}
	a.none(t, 20*time.Millisecond)
	b.none(t, 20*time.Millisecond)
	if m.ActivePairs() != 0 {
		t.Fatal("different topics paired")
	}
	if err := m.Find(3, "music"); !errors.Is(err, ErrNotConnected) {
		t.Fatalf("unknown peer error = %v", err)
	}
}

func TestTopicFallsBackToGlobalAfterDelay(t *testing.T) {
	m := New()
	m.SetFallbackAfter(30 * time.Millisecond)
	a, b := newFake(1, "KE", "sa"), newFake(2, "US", "sb")
	m.Connect(a)
	m.Connect(b)
	if err := m.Find(a.id, "music"); err != nil {
		t.Fatal(err)
	}
	if err := m.Find(b.id, ""); err != nil {
		t.Fatal(err)
	}
	fb := a.next(t, "topic_fallback")
	if fb["topic"] != "music" {
		t.Fatalf("fallback = %v", fb)
	}
	am := a.next(t, "matched")
	bm := b.next(t, "matched")
	if am["topic"] != "" || bm["topic"] != "" {
		t.Fatalf("fallback match should be global: %v / %v", am, bm)
	}
}

func TestTopicMatchStaysInTopic(t *testing.T) {
	m := New()
	m.SetFallbackAfter(5 * time.Second)
	a, b := newFake(1, "KE", "sa"), newFake(2, "US", "sb")
	m.Connect(a)
	m.Connect(b)
	pair(t, m, a, b, "builders")
}

func TestSkipNotifiesPartnerAndRequeuesSender(t *testing.T) {
	m := New()
	m.SetFallbackAfter(5 * time.Second)
	a, b, c := newFake(1, "KE", "sa"), newFake(2, "US", "sb"), newFake(3, "DE", "sc")
	m.Connect(a)
	m.Connect(b)
	m.Connect(c)
	pair(t, m, a, b, "vent")
	if err := m.Skip(a.id); err != nil {
		t.Fatal(err)
	}
	b.next(t, "partner_left")
	if m.ActivePairs() != 0 {
		t.Fatal("pair should be gone")
	}
	if m.QueueLen("vent") != 1 {
		t.Fatalf("sender not requeued: %d", m.QueueLen("vent"))
	}
	if err := m.Find(c.id, "vent"); err != nil {
		t.Fatal(err)
	}
	if got := a.next(t, "matched"); got["peer_country"] != "DE" {
		t.Fatalf("A new match = %v", got)
	}
	c.next(t, "matched")
}

func TestDisconnectNotifiesPartner(t *testing.T) {
	m := New()
	a, b := newFake(1, "KE", "sa"), newFake(2, "US", "sb")
	m.Connect(a)
	m.Connect(b)
	pair(t, m, a, b, "")
	m.Disconnect(a.id)
	b.next(t, "partner_left")
	if m.Online() != 1 || m.ActivePairs() != 0 {
		t.Fatalf("stats online=%d pairs=%d", m.Online(), m.ActivePairs())
	}
	if err := m.Find(b.id, ""); err != nil {
		t.Fatal(err)
	}
	if m.QueueLen("") != 1 {
		t.Fatal("partner should be able to queue again")
	}
}

func TestReportRequiresThreeDistinctReporterSessions(t *testing.T) {
	m := New()
	a, b, c, d, e := newFake(1, "KE", "target"), newFake(2, "US", "r1"),
		newFake(3, "DE", "r2"), newFake(4, "FR", "r3"), newFake(5, "NG", "r4")
	for _, p := range []*fakePeer{a, b, c, d, e} {
		m.Connect(p)
	}
	// The same reporter three times is still one distinct report.
	pair(t, m, a, b, "")
	for i := 0; i < 3; i++ {
		if err := m.Report(b.id); err != nil {
			t.Fatal(err)
		}
		b.next(t, "reported")
	}
	if m.IsBanned("target") {
		t.Fatal("same reporter must not ban the target")
	}
	m.Disconnect(b.id)
	// Distinct reporters r2 and r3 reach three distinct sessions.
	pair(t, m, a, c, "")
	if err := m.Report(c.id); err != nil {
		t.Fatal(err)
	}
	c.next(t, "reported")
	m.Disconnect(c.id)
	pair(t, m, a, d, "")
	if err := m.Report(d.id); err != nil {
		t.Fatal(err)
	}
	d.next(t, "reported")
	if !m.IsBanned("target") {
		t.Fatal("target should be banned after 3 distinct reporter sessions")
	}
	if err := m.Find(a.id, ""); !errors.Is(err, ErrShadowBanned) {
		t.Fatalf("Find after ban = %v", err)
	}
	if err := m.Skip(a.id); !errors.Is(err, ErrShadowBanned) {
		t.Fatalf("Skip/requeue after ban = %v", err)
	}
	_ = e
}

func TestRelayOpaqueAndEnforcesLimits(t *testing.T) {
	m := New()
	a, b := newFake(1, "KE", "sa"), newFake(2, "US", "sb")
	m.Connect(a)
	m.Connect(b)
	// Not paired.
	if err := m.RelayMsg(a.id, "AAAAAAAAAAAAAAAA", "AAAA"); !errors.Is(err, ErrNotPaired) {
		t.Fatalf("unpaired relay = %v", err)
	}
	pair(t, m, a, b, "")
	iv := base64.StdEncoding.EncodeToString([]byte("0123456789ab"))
	ct := base64.StdEncoding.EncodeToString([]byte("opaque-ciphertext"))
	if err := m.RelayMsg(a.id, iv, ct); err != nil {
		t.Fatal(err)
	}
	got := b.next(t, "msg")
	if got["iv"] != iv || got["data"] != ct {
		t.Fatalf("relayed = %v", got)
	}
	if err := m.RelayKey(a.id, json.RawMessage(`{"kty":"EC"}`)); err != nil {
		t.Fatal(err)
	}
	if k := b.next(t, "key"); k["key"] == nil {
		t.Fatalf("key relay = %v", k)
	}
	if err := m.RelayTyping(a.id, true); err != nil {
		t.Fatal(err)
	}
	if typ := b.next(t, "typing"); typ["typing"] != true {
		t.Fatalf("typing relay = %v", typ)
	}
	big := base64.StdEncoding.EncodeToString(make([]byte, MaxCiphertextBytes+1))
	if err := m.RelayMsg(a.id, iv, big); !errors.Is(err, ErrFrameTooLarge) {
		t.Fatalf("oversize message = %v", err)
	}
	if err := m.RelayMsg(a.id, "%%%", ct); !errors.Is(err, ErrBadFrame) {
		t.Fatalf("bad base64 = %v", err)
	}
	if m.RelayedMessages() != 1 {
		t.Fatalf("relayed = %d", m.RelayedMessages())
	}
	if p99 := m.P99MS(); p99 < 0 {
		t.Fatalf("p99 = %v", p99)
	}
}

func TestInvalidTopicAndUnknownPeer(t *testing.T) {
	m := New()
	a := newFake(1, "KE", "sa")
	m.Connect(a)
	if err := m.Find(a.id, "javascript"); !errors.Is(err, ErrInvalidTopic) {
		t.Fatalf("bad topic = %v", err)
	}
	if err := m.Find(999, ""); !errors.Is(err, ErrNotConnected) {
		t.Fatalf("unknown peer = %v", err)
	}
}

func TestRatingRequiresSixMessagesAndOnce(t *testing.T) {
	m := New()
	a, b := newFake(1, "KE", "sa"), newFake(2, "US", "sb")
	m.Connect(a)
	m.Connect(b)
	pair(t, m, a, b, "")
	if err := m.Rate(a.id, true); !errors.Is(err, ErrNotFinished) {
		t.Fatalf("rating active pair = %v", err)
	}
	iv := base64.StdEncoding.EncodeToString([]byte("0123456789ab"))
	ct := base64.StdEncoding.EncodeToString([]byte("cipher"))
	for i := 0; i < 5; i++ {
		if err := m.RelayMsg(a.id, iv, ct); err != nil {
			t.Fatal(err)
		}
	}
	if err := m.Skip(a.id); err != nil {
		t.Fatal(err)
	}
	pl := b.next(t, "partner_left")
	if pl["messages"] != float64(5) {
		t.Fatalf("partner_left messages = %v", pl["messages"])
	}
	if err := m.Rate(b.id, true); !errors.Is(err, ErrNotEnoughMessages) {
		t.Fatalf("rating 5-message chat = %v", err)
	}
	m.Disconnect(a.id)
	m.Disconnect(b.id)

	// Exactly six messages allows one rating, then rejects a second.
	c, d := newFake(3, "KE", "sc"), newFake(4, "US", "sd")
	m.Connect(c)
	m.Connect(d)
	pair(t, m, c, d, "")
	for i := 0; i < 6; i++ {
		if err := m.RelayMsg(c.id, iv, ct); err != nil {
			t.Fatal(err)
		}
	}
	if err := m.Skip(c.id); err != nil {
		t.Fatal(err)
	}
	if pl := d.next(t, "partner_left"); pl["messages"] != float64(6) {
		t.Fatalf("partner_left messages = %v", pl["messages"])
	}
	if err := m.Rate(d.id, true); err != nil {
		t.Fatalf("first rating: %v", err)
	}
	if r := d.next(t, "rated"); r["good"] != true {
		t.Fatalf("rated frame = %v", r)
	}
	if err := m.Rate(d.id, true); !errors.Is(err, ErrAlreadyRated) {
		t.Fatalf("second rating = %v", err)
	}
	vibes := m.CountryVibes()
	if v := vibes["KE"]; v.TotalChats != 1 || v.GoodChats != 1 {
		t.Fatalf("KE vibe = %+v", v)
	}
}

func TestTopCountriesThresholdOrderingAndConcurrency(t *testing.T) {
	m := New()
	iv := base64.StdEncoding.EncodeToString([]byte("0123456789ab"))
	ct := base64.StdEncoding.EncodeToString([]byte("cipher"))
	// rateTarget gives one target country N rated chats. The target leaves,
	// the reporter rates, then disconnects so the next reporter can match.
	rateTarget := func(t *testing.T, target *fakePeer, reporterIDs []uint64, good []bool) {
		t.Helper()
		m.Connect(target)
		for i, rid := range reporterIDs {
			r := newFake(rid, "US", "r"+formatID(rid))
			m.Connect(r)
			if err := m.Find(target.id, ""); err != nil {
				t.Fatal(err)
			}
			if err := m.Find(r.id, ""); err != nil {
				t.Fatal(err)
			}
			// target leaves first; reporter is the remaining peer.
			r.next(t, "matched")
			target.next(t, "matched")
			for j := 0; j < 6; j++ {
				if err := m.RelayMsg(target.id, iv, ct); err != nil {
					t.Fatal(err)
				}
			}
			if err := m.Skip(target.id); err != nil {
				t.Fatal(err)
			}
			r.next(t, "partner_left")
			if err := m.Rate(r.id, good[i]); err != nil {
				t.Fatal(err)
			}
			r.next(t, "rated")
			m.Disconnect(r.id)
		}
		// Remove the target's queued waiter before the next target.
		m.Disconnect(target.id)
	}
	jp := newFake(10, "JP", "jp")
	rateTarget(t, jp, []uint64{101, 102, 103}, []bool{true, true, false})
	ke := newFake(20, "KE", "ke")
	rateTarget(t, ke, []uint64{201, 202, 203}, []bool{true, true, true})
	us := newFake(30, "US", "us")
	rateTarget(t, us, []uint64{301}, []bool{true}) // only 1 chat -> excluded

	top := m.TopCountries()
	if len(top) != 2 {
		t.Fatalf("top = %+v", top)
	}
	if top[0].Code != "KE" || top[0].GoodPct != 100 || top[0].Chats != 3 {
		t.Fatalf("top[0] = %+v", top[0])
	}
	if top[1].Code != "JP" || top[1].GoodPct != 66.7 || top[1].Chats != 3 {
		t.Fatalf("top[1] = %+v", top[1])
	}

	// Concurrent readers exercise the same mutex as rating/writers.
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 100; j++ {
				_ = m.TopCountries()
				_ = m.CountryVibes()
				_ = m.ActiveCountries()
			}
		}()
	}
	wg.Wait()
}

func TestDistanceAndCentroid(t *testing.T) {
	if _, _, ok := CountryCentroid("XX"); ok {
		t.Fatal("XX should have no centroid")
	}
	keUS := DistanceKm("KE", "US")
	if keUS < 10000 || keUS > 16000 {
		t.Fatalf("KE-US = %v", keUS)
	}
	if DistanceKm("KE", "XX") != 0 {
		t.Fatal("unknown country distance should be 0")
	}
	if country(nil) != "XX" {
		t.Fatal("nil country should be XX")
	}
}

type benchPeer struct {
	id      uint64
	country string
	session string
	n       uint64
}

func (p *benchPeer) ID() uint64         { return p.id }
func (p *benchPeer) Country() string    { return p.country }
func (p *benchPeer) SessionKey() string { return p.session }
func (p *benchPeer) Send([]byte) bool   { p.n++; return true }

func BenchmarkPairRelay(b *testing.B) {
	m := New()
	a, c := &benchPeer{id: 1, country: "KE", session: "a"}, &benchPeer{id: 2, country: "US", session: "b"}
	m.Connect(a)
	m.Connect(c)
	_ = m.Find(1, "")
	_ = m.Find(2, "")
	iv := base64.StdEncoding.EncodeToString([]byte("0123456789ab"))
	ct := base64.StdEncoding.EncodeToString([]byte("0123456789abcdef0123456789abcdef"))
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = m.RelayMsg(1, iv, ct)
	}
}

func TestReportAfterPartnerLeftAndCleanup(t *testing.T) {
	m := New()
	a, b := newFake(1, "KE", "target-after-left"), newFake(2, "US", "reporter-after-left")
	m.Connect(a)
	m.Connect(b)
	pair(t, m, a, b, "")
	m.Disconnect(b.id)
	a.next(t, "partner_left")
	if err := m.Report(a.id); err != nil {
		t.Fatalf("report after partner left: %v", err)
	}
	a.next(t, "reported")
	if len(m.reports) == 0 {
		t.Fatal("expected a report entry")
	}
	m.cleanupReports(time.Now().Add(2 * time.Hour))
	if len(m.reports) != 0 || len(m.banUntil) != 0 {
		t.Fatalf("cleanup left reports=%d bans=%d", len(m.reports), len(m.banUntil))
	}
}
