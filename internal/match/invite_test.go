package match

import (
	"errors"
	"testing"
	"time"
)

func TestPrivateInvitePairsFirstOpenerDirectly(t *testing.T) {
	m := New()
	h, g := newFake(1, "KE", "sh"), newFake(2, "US", "sg")
	m.Connect(h)
	m.Connect(g)
	if err := m.CreateInvite(h.id, "text", false, ""); err != nil {
		t.Fatal(err)
	}
	created := h.next(t, "invite_created")
	token, _ := created["token"].(string)
	if token == "" {
		t.Fatal("missing invite token")
	}
	if err := m.JoinInvite(g.id, token); err != nil {
		t.Fatal(err)
	}
	g.next(t, "invite_waiting")
	hm := h.next(t, "matched")
	gm := g.next(t, "matched")
	if hm["pair_id"] == "" || hm["pair_id"] != gm["pair_id"] {
		t.Fatalf("matched frames: %v / %v", hm, gm)
	}
	// The private link is single-use.
	other := newFake(3, "DE", "so")
	m.Connect(other)
	if err := m.JoinInvite(other.id, token); !errors.Is(err, ErrInviteClosed) {
		t.Fatalf("second private join = %v, want ErrInviteClosed", err)
	}
}

func TestPublicInviteQueueFirstAndRandom(t *testing.T) {
	m := New()
	h, g1, g2 := newFake(1, "KE", "sh"), newFake(2, "US", "sg1"), newFake(3, "DE", "sg2")
	m.Connect(h)
	m.Connect(g1)
	m.Connect(g2)
	if err := m.CreateInvite(h.id, "text", true, "Streamer"); err != nil {
		t.Fatal(err)
	}
	created := h.next(t, "invite_created")
	token, _ := created["token"].(string)
	if created["name"] != "Streamer" {
		t.Fatalf("name = %v", created["name"])
	}
	if err := m.JoinInvite(g1.id, token); err != nil {
		t.Fatal(err)
	}
	g1.next(t, "invite_waiting")
	h.next(t, "invite_queue")
	if err := m.JoinInvite(g2.id, token); err != nil {
		t.Fatal(err)
	}
	g2.next(t, "invite_waiting")
	if q := h.next(t, "invite_queue"); q["waiting"] != float64(2) {
		// JSON numbers in fakePeer decode as float64.
		t.Fatalf("queue = %v", q)
	}
	if err := m.InviteNext(h.id, "first"); err != nil {
		t.Fatal(err)
	}
	hm := h.next(t, "matched")
	g1.next(t, "matched")
	if hm["pair_id"] == "" {
		t.Fatal("missing pair id")
	}
	if q := h.next(t, "invite_queue"); q["waiting"] != float64(1) {
		t.Fatalf("queue after first = %v", q)
	}
	if err := m.InviteNext(h.id, "random"); !errors.Is(err, ErrInviteBusy) {
		t.Fatalf("next while paired = %v, want ErrInviteBusy", err)
	}
	// Guest 2 is still queued and gets told when the room closes.
	if err := m.CloseInvite(h.id); err != nil {
		t.Fatal(err)
	}
	g2.next(t, "invite_closed")
	h.next(t, "invite_closed")
}

func TestInviteCancelRemovesWaiter(t *testing.T) {
	m := New()
	h, g := newFake(1, "KE", "sh"), newFake(2, "US", "sg")
	m.Connect(h)
	m.Connect(g)
	if err := m.CreateInvite(h.id, "text", true, "Host"); err != nil {
		t.Fatal(err)
	}
	token := h.next(t, "invite_created")["token"].(string)
	if err := m.JoinInvite(g.id, token); err != nil {
		t.Fatal(err)
	}
	g.next(t, "invite_waiting")
	h.next(t, "invite_queue")
	m.Cancel(g.id)
	if q := h.next(t, "invite_queue"); q["waiting"] != float64(0) {
		t.Fatalf("queue after cancel = %v", q)
	}
	if err := m.InviteNext(h.id, "first"); !errors.Is(err, ErrInviteEmpty) {
		t.Fatalf("next with empty queue = %v, want ErrInviteEmpty", err)
	}
}

func TestInviteHostDisconnectClosesRoom(t *testing.T) {
	m := New()
	h, g := newFake(1, "KE", "sh"), newFake(2, "US", "sg")
	m.Connect(h)
	m.Connect(g)
	if err := m.CreateInvite(h.id, "text", true, "Host"); err != nil {
		t.Fatal(err)
	}
	token := h.next(t, "invite_created")["token"].(string)
	if err := m.JoinInvite(g.id, token); err != nil {
		t.Fatal(err)
	}
	g.next(t, "invite_waiting")
	h.next(t, "invite_queue")
	m.Disconnect(h.id)
	g.next(t, "invite_closed")
	if _, _, _, _, ok := m.InviteInfo(token); ok {
		t.Fatal("invite room survived host disconnect")
	}
}

func TestInviteHostSkipReturnsToLobby(t *testing.T) {
	m := New()
	h, g, g2 := newFake(1, "KE", "sh"), newFake(2, "US", "sg1"), newFake(3, "DE", "sg2")
	m.Connect(h)
	m.Connect(g)
	m.Connect(g2)
	if err := m.CreateInvite(h.id, "text", true, "Host"); err != nil {
		t.Fatal(err)
	}
	token := h.next(t, "invite_created")["token"].(string)
	if err := m.JoinInvite(g.id, token); err != nil {
		t.Fatal(err)
	}
	g.next(t, "invite_waiting")
	h.next(t, "invite_queue")
	if err := m.InviteNext(h.id, "first"); err != nil {
		t.Fatal(err)
	}
	h.next(t, "matched")
	g.next(t, "matched")
	h.next(t, "invite_queue")
	// Make the skip cooldown pass, then leave the fan back to the host lobby.
	m.mu.Lock()
	m.pairByPeer[h.id].Started = time.Now().Add(-time.Minute)
	m.mu.Unlock()
	if err := m.Skip(h.id); err != nil {
		t.Fatal(err)
	}
	g.next(t, "partner_left")
	lobby := h.next(t, "invite_lobby")
	if lobby["mode"] != "text" {
		t.Fatalf("lobby = %v", lobby)
	}
	if _, ok := m.waiters[h.id]; ok {
		t.Fatal("host was put in the random queue")
	}
	if err := m.JoinInvite(g2.id, token); err != nil {
		t.Fatal(err)
	}
	g2.next(t, "invite_waiting")
	h.next(t, "invite_queue")
	if err := m.InviteNext(h.id, "first"); err != nil {
		t.Fatal(err)
	}
	h.next(t, "matched")
	g2.next(t, "matched")
}
