package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

// videoSchedule is the daily window for Video night. Times are EAT (UTC+3),
// matching the audience the site is built for. A zero window means closed.
type videoSchedule struct {
	enabled bool
	always  bool
	start   int
	end     int
	loc     *time.Location
}

func newVideoSchedule(configured bool) videoSchedule {
	s := videoSchedule{enabled: configured, loc: time.FixedZone("EAT", 3*60*60)}
	if v, _ := strconv.ParseBool(os.Getenv("KAHAL_VIDEO_ALWAYS")); v {
		s.always = true
	}
	raw := strings.TrimSpace(os.Getenv("KAHAL_VIDEO_HOURS"))
	if raw == "" {
		raw = "20-23"
	}
	parts := strings.SplitN(raw, "-", 2)
	if len(parts) == 2 {
		a, errA := strconv.Atoi(strings.TrimSpace(parts[0]))
		b, errB := strconv.Atoi(strings.TrimSpace(parts[1]))
		if errA == nil && errB == nil && a >= 0 && a < 24 && b >= 0 && b <= 24 && a < b {
			s.start, s.end = a, b
		}
	}
	return s
}

func (s videoSchedule) open(now time.Time) bool {
	if !s.enabled {
		return false
	}
	if s.always {
		return true
	}
	if s.start == s.end {
		return false
	}
	local := now.In(s.loc)
	h := local.Hour()
	return h >= s.start && h < s.end
}

func (s videoSchedule) opensAt() string {
	return fmt.Sprintf("%02d:00", s.start)
}

func (s videoSchedule) closesAt() string {
	return fmt.Sprintf("%02d:00", s.end)
}

// turnClient fetches short-lived ICE credentials from Cloudflare Realtime TURN.
// The TURN key secret stays on the server; browsers only receive a generated
// username, password and URL list. Credentials are cached in memory (never on
// disk) and refreshed before they expire.
type turnClient struct {
	keyID  string
	secret string
	client *http.Client

	mu      sync.Mutex
	cached  json.RawMessage
	fetched time.Time
}

const turnCredentialTTL = 7200

func newTurnClient(keyID, secret string) *turnClient {
	if keyID == "" || secret == "" {
		return nil
	}
	return &turnClient{
		keyID:  keyID,
		secret: secret,
		client: &http.Client{Timeout: 10 * time.Second},
	}
}

func (t *turnClient) iceServers(ctx context.Context) (json.RawMessage, error) {
	if t == nil {
		return nil, fmt.Errorf("turn is not configured")
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if len(t.cached) > 0 && time.Since(t.fetched) < 25*time.Minute {
		return t.cached, nil
	}
	endpoint := fmt.Sprintf("https://rtc.live.cloudflare.com/v1/turn/keys/%s/credentials/generate-ice-servers", t.keyID)
	body := strings.NewReader(fmt.Sprintf(`{"ttl":%d}`, turnCredentialTTL))
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+t.secret)
	req.Header.Set("Content-Type", "application/json")
	resp, err := t.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("turn credential request returned %d", resp.StatusCode)
	}
	var parsed struct {
		IceServers json.RawMessage `json:"iceServers"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil || len(parsed.IceServers) == 0 {
		return nil, fmt.Errorf("turn credential response is missing iceServers")
	}
	t.cached = append(t.cached[:0], parsed.IceServers...)
	t.fetched = time.Now()
	return t.cached, nil
}
