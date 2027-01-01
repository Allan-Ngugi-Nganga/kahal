package match

import (
	crand "crypto/rand"
	"encoding/base64"
	"math/big"
	"strings"
	"time"
	"unicode"
)

const (
	InviteTTL       = 2 * time.Hour
	MaxInviteQueue  = 200
	MaxInviteName   = 32
	inviteTokenSize = 16
)

type inviteRoom struct {
	token     string
	hostID    uint64
	mode      string
	public    bool
	name      string
	waiting   []uint64
	createdAt time.Time
	expiresAt time.Time
}

func validInviteMode(mode string) bool {
	return mode == "text" || mode == "video" || mode == "voice"
}

func cleanInviteName(name string, public bool) string {
	var b strings.Builder
	n := 0
	for _, r := range strings.TrimSpace(name) {
		if unicode.IsControl(r) {
			continue
		}
		if n >= MaxInviteName {
			break
		}
		b.WriteRune(r)
		n++
	}
	out := strings.TrimSpace(b.String())
	if out == "" && public {
		return "Host"
	}
	if !public {
		return ""
	}
	return out
}

func newInviteToken() (string, error) {
	buf := make([]byte, inviteTokenSize)
	if _, err := crand.Read(buf); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}

func (m *Matchmaker) inviteHostPeerLocked(room *inviteRoom) Peer {
	if room == nil {
		return nil
	}
	return m.peers[room.hostID]
}

func (m *Matchmaker) inviteQueueFrameLocked(room *inviteRoom) {
	if p := m.inviteHostPeerLocked(room); p != nil {
		send(p, map[string]any{"type": "invite_queue", "waiting": len(room.waiting)})
	}
}

func (m *Matchmaker) inviteLobbyFrameLocked(room *inviteRoom) {
	if p := m.inviteHostPeerLocked(room); p != nil {
		send(p, map[string]any{
			"type":       "invite_lobby",
			"token":      room.token,
			"mode":       room.mode,
			"public":     room.public,
			"name":       room.name,
			"waiting":    len(room.waiting),
			"expires_at": room.expiresAt.UTC().Format(time.RFC3339),
		})
	}
}

func (m *Matchmaker) closeInviteLocked(room *inviteRoom, notifyHost bool) {
	if room == nil {
		return
	}
	if m.invites[room.token] == room {
		delete(m.invites, room.token)
	}
	if m.inviteByHost[room.hostID] == room {
		delete(m.inviteByHost, room.hostID)
	}
	waiting := room.waiting
	room.waiting = nil
	for _, id := range waiting {
		if m.inviteByPeer[id] == room {
			delete(m.inviteByPeer, id)
		}
		if p := m.peers[id]; p != nil {
			send(p, map[string]any{"type": "invite_closed"})
		}
	}
	if notifyHost {
		if p := m.peers[room.hostID]; p != nil {
			send(p, map[string]any{"type": "invite_closed", "by_host": true})
		}
	}
}

func (m *Matchmaker) expireInviteLocked(room *inviteRoom, now time.Time) bool {
	if room == nil {
		return false
	}
	if now.Before(room.expiresAt) {
		return false
	}
	m.closeInviteLocked(room, true)
	return true
}

// leaveInviteLocked removes a peer from any invite room: a host closes its
// room, and a waiting guest is simply dequeued.
func (m *Matchmaker) leaveInviteLocked(id uint64) {
	if room := m.inviteByHost[id]; room != nil {
		m.closeInviteLocked(room, false)
	}
	if room := m.inviteByPeer[id]; room != nil {
		m.removeInviteWaiterLocked(id)
	}
}

func (m *Matchmaker) removeInviteWaiterLocked(id uint64) {
	room := m.inviteByPeer[id]
	if room == nil {
		return
	}
	delete(m.inviteByPeer, id)
	for i, wid := range room.waiting {
		if wid == id {
			room.waiting = append(room.waiting[:i], room.waiting[i+1:]...)
			break
		}
	}
	m.inviteQueueFrameLocked(room)
}

func (m *Matchmaker) lobbyForInviteHostLocked(id uint64) {
	if room := m.inviteByHost[id]; room != nil {
		if m.expireInviteLocked(room, time.Now()) {
			return
		}
		m.inviteLobbyFrameLocked(room)
	}
}

// CreateInvite opens an invite room for the connected host. Public rooms use
// a fan queue and the host chooses who to meet; private rooms pair the first
// opener directly with the host and then close.
func (m *Matchmaker) CreateInvite(id uint64, mode string, public bool, name string) error {
	if !validInviteMode(mode) {
		return ErrBadFrame
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	p := m.peers[id]
	if p == nil {
		return ErrNotConnected
	}
	if m.pairByPeer[id] != nil {
		return ErrInviteBusy
	}
	if mode == "video" && !m.videoOpenLocked() {
		return ErrVideoClosed
	}
	now := time.Now()
	if m.isBannedLocked(p, now) {
		return ErrShadowBanned
	}
	m.leaveInviteLocked(id)
	m.removeWaiterLocked(id)
	delete(m.prefs, id)
	token := ""
	for i := 0; i < 4; i++ {
		cand, err := newInviteToken()
		if err != nil {
			return err
		}
		if m.invites[cand] == nil {
			token = cand
			break
		}
	}
	if token == "" {
		return ErrBadFrame
	}
	room := &inviteRoom{
		token:     token,
		hostID:    id,
		mode:      mode,
		public:    public,
		name:      cleanInviteName(name, public),
		createdAt: now,
		expiresAt: now.Add(InviteTTL),
	}
	m.invites[token] = room
	m.inviteByHost[id] = room
	send(p, map[string]any{
		"type":       "invite_created",
		"token":      token,
		"mode":       room.mode,
		"public":     room.public,
		"name":       room.name,
		"waiting":    0,
		"expires_at": room.expiresAt.UTC().Format(time.RFC3339),
	})
	return nil
}

// JoinInvite places a guest into an invite room. A private room pairs the
// first guest with the host immediately. A public room queues the guest until
// the host picks someone.
func (m *Matchmaker) JoinInvite(id uint64, token string) error {
	token = strings.TrimSpace(token)
	if token == "" || len(token) > 64 {
		return ErrInviteClosed
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	p := m.peers[id]
	if p == nil {
		return ErrNotConnected
	}
	room := m.invites[token]
	if room == nil {
		return ErrInviteClosed
	}
	now := time.Now()
	if m.expireInviteLocked(room, now) {
		return ErrInviteClosed
	}
	if id == room.hostID {
		return ErrInviteClosed
	}
	if m.pairByPeer[id] != nil {
		return ErrInviteBusy
	}
	if room.mode == "video" && !m.videoOpenLocked() {
		return ErrVideoClosed
	}
	if m.isBannedLocked(p, now) {
		return ErrShadowBanned
	}
	if m.inviteByPeer[id] == room {
		m.inviteWaitingFrameLocked(room, id)
		return nil
	}
	if len(room.waiting) >= MaxInviteQueue {
		return ErrInviteFull
	}
	m.leaveInviteLocked(id)
	m.removeWaiterLocked(id)
	delete(m.prefs, id)
	room.waiting = append(room.waiting, id)
	m.inviteByPeer[id] = room
	m.inviteWaitingFrameLocked(room, id)
	m.inviteQueueFrameLocked(room)
	if !room.public {
		host := m.peers[room.hostID]
		if host == nil || m.pairByPeer[room.hostID] != nil || len(room.waiting) == 0 {
			return nil
		}
		guestID := room.waiting[0]
		guest := m.peers[guestID]
		room.waiting = room.waiting[1:]
		delete(m.inviteByPeer, guestID)
		// A private link is single-use. Remaining openers (if the link leaked)
		// are told that the room has closed.
		m.closeInviteLocked(room, false)
		if guest != nil {
			m.createPairLocked(host, guest, room.mode)
		}
	}
	return nil
}

func (m *Matchmaker) inviteWaitingFrameLocked(room *inviteRoom, id uint64) {
	if p := m.peers[id]; p != nil {
		frame := map[string]any{
			"type":    "invite_waiting",
			"mode":    room.mode,
			"public":  room.public,
			"waiting": len(room.waiting),
		}
		if room.public {
			frame["name"] = room.name
		}
		send(p, frame)
	}
}

// InviteNext pairs the host with a waiting guest. policy is "random" or
// "first"; anything else is treated as random.
func (m *Matchmaker) InviteNext(id uint64, policy string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	room := m.inviteByHost[id]
	if room == nil {
		return ErrInviteClosed
	}
	now := time.Now()
	if m.expireInviteLocked(room, now) {
		return ErrInviteClosed
	}
	host := m.peers[id]
	if host == nil {
		return ErrNotConnected
	}
	if m.pairByPeer[id] != nil {
		return ErrInviteBusy
	}
	if room.mode == "video" && !m.videoOpenLocked() {
		return ErrVideoClosed
	}
	alive := room.waiting[:0]
	for _, wid := range room.waiting {
		if m.peers[wid] != nil && m.inviteByPeer[wid] == room {
			alive = append(alive, wid)
		} else if m.inviteByPeer[wid] == room {
			delete(m.inviteByPeer, wid)
		}
	}
	room.waiting = alive
	if len(room.waiting) == 0 {
		m.inviteQueueFrameLocked(room)
		return ErrInviteEmpty
	}
	idx := 0
	if policy != "first" {
		n, err := crand.Int(crand.Reader, big.NewInt(int64(len(room.waiting))))
		if err == nil {
			idx = int(n.Int64())
		}
	}
	guestID := room.waiting[idx]
	room.waiting = append(room.waiting[:idx], room.waiting[idx+1:]...)
	delete(m.inviteByPeer, guestID)
	guest := m.peers[guestID]
	if guest == nil {
		m.inviteQueueFrameLocked(room)
		return ErrInviteEmpty
	}
	m.createPairLocked(host, guest, room.mode)
	m.inviteQueueFrameLocked(room)
	return nil
}

// CloseInvite ends a host's room and tells everyone still waiting.
func (m *Matchmaker) CloseInvite(id uint64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.peers[id] == nil {
		return ErrNotConnected
	}
	if room := m.inviteByHost[id]; room != nil {
		m.closeInviteLocked(room, true)
	}
	return nil
}

// InviteInfo returns the public metadata for a live invite token.
func (m *Matchmaker) InviteInfo(token string) (mode string, public bool, name string, waiting int, ok bool) {
	token = strings.TrimSpace(token)
	if token == "" || len(token) > 64 {
		return "", false, "", 0, false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	room := m.invites[token]
	if room == nil {
		return "", false, "", 0, false
	}
	if m.expireInviteLocked(room, time.Now()) {
		return "", false, "", 0, false
	}
	return room.mode, room.public, room.name, len(room.waiting), true
}
