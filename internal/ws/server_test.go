package ws

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/gobwas/ws"
	"github.com/gobwas/ws/wsutil"

	"github.com/Allan-Ngugi-Nganga/kahal/internal/guard"
	"github.com/Allan-Ngugi-Nganga/kahal/internal/match"
)

func TestMain(m *testing.M) {
	ConfigureLimits()
	os.Exit(m.Run())
}

func testServer(t *testing.T) (*Server, *match.Matchmaker, context.CancelFunc) {
	t.Helper()
	g, err := guard.New(guard.Config{TurnstileBypass: true})
	if err != nil {
		t.Fatal(err)
	}
	mm := match.New()
	ctx, cancel := context.WithCancel(context.Background())
	s := NewServer(mm, g, 2)
	go s.Run(ctx)
	t.Cleanup(func() {
		s.Close()
		cancel()
	})
	return s, mm, cancel
}

func TestSendQueueDropsSlowConsumer(t *testing.T) {
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	s := &Server{}
	c := &client{server: s, conn: a, send: make(chan []byte, sendQueueSize)}
	for i := 0; i < sendQueueSize; i++ {
		if !c.Send([]byte(`{"type":"x"}`)) {
			t.Fatalf("queue rejected frame %d early", i)
		}
	}
	if c.Send([]byte(`{"type":"overflow"}`)) {
		t.Fatal("17th frame should be refused")
	}
	if !c.closed.Load() {
		t.Fatal("slow consumer should be marked closed")
	}
	if s.slowDrops.Load() != 1 {
		t.Fatalf("slow drops = %d", s.slowDrops.Load())
	}
}

func dialWS(t *testing.T, url string) (net.Conn, *bufferedConn, context.CancelFunc) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	d := ws.Dialer{Header: ws.HandshakeHeaderString("Origin: https://kahal.space\r\n")}
	conn, br, _, err := d.Dial(ctx, url)
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	return conn, &bufferedConn{Conn: conn, r: br}, cancel
}

func readType(t *testing.T, c *bufferedConn, want string) map[string]any {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		c.Conn.SetReadDeadline(deadline)
		data, _, err := wsutil.ReadServerData(c)
		if err != nil {
			t.Fatalf("read %s: %v", want, err)
		}
		var m map[string]any
		if err := json.Unmarshal(data, &m); err != nil {
			t.Fatal(err)
		}
		if want == "" || m["type"] == want {
			return m
		}
	}
}

func TestUpgradeAndPairRelay(t *testing.T) {
	s, _, _ := testServer(t)
	ts := httptest.NewServer(http.HandlerFunc(s.Upgrade))
	defer ts.Close()
	url := "ws" + strings.TrimPrefix(ts.URL, "http")
	ca, a, cancelA := dialWS(t, url)
	defer ca.Close()
	defer cancelA()
	cb, b, cancelB := dialWS(t, url)
	defer cb.Close()
	defer cancelB()
	readType(t, a, "welcome")
	readType(t, b, "welcome")

	if err := wsutil.WriteClientText(ca, []byte(`{"type":"find","topic":"music"}`)); err != nil {
		t.Fatal(err)
	}
	if err := wsutil.WriteClientText(cb, []byte(`{"type":"find","topic":"music"}`)); err != nil {
		t.Fatal(err)
	}
	am := readType(t, a, "matched")
	bm := readType(t, b, "matched")
	if am["pair_id"] == "" || am["pair_id"] != bm["pair_id"] {
		t.Fatalf("matched = %v / %v", am, bm)
	}
	if _, ok := am["peer_country"]; ok {
		t.Fatalf("matched leaked country: %v", am)
	}
	iv := base64.StdEncoding.EncodeToString([]byte("0123456789ab"))
	ct := base64.StdEncoding.EncodeToString([]byte("ciphertext-only"))
	if err := wsutil.WriteClientText(ca, []byte(`{"type":"key","key":{"kty":"EC","crv":"P-256"}}`)); err != nil {
		t.Fatal(err)
	}
	if k := readType(t, b, "key"); k["key"] == nil {
		t.Fatalf("key frame = %v", k)
	}
	if err := wsutil.WriteClientText(ca, []byte(`{"type":"msg","iv":"`+iv+`","data":"`+ct+`"}`)); err != nil {
		t.Fatal(err)
	}
	if m := readType(t, b, "msg"); m["iv"] != iv || m["data"] != ct {
		t.Fatalf("msg = %v", m)
	}
	// B replies so A has also received a message; this unlocks A's skip.
	if err := wsutil.WriteClientText(cb, []byte(`{"type":"msg","iv":"`+iv+`","data":"`+ct+`"}`)); err != nil {
		t.Fatal(err)
	}
	readType(t, a, "msg")
	if err := wsutil.WriteClientText(ca, []byte(`{"type":"typing","typing":true}`)); err != nil {
		t.Fatal(err)
	}
	if ty := readType(t, b, "typing"); ty["typing"] != true {
		t.Fatalf("typing = %v", ty)
	}
	if err := wsutil.WriteClientText(ca, []byte(`{"type":"skip"}`)); err != nil {
		t.Fatal(err)
	}
	readType(t, b, "partner_left")
}

func TestShutdownBroadcastsSystemFrame(t *testing.T) {
	s, _, _ := testServer(t)
	ts := httptest.NewServer(http.HandlerFunc(s.Upgrade))
	defer ts.Close()
	conn, rwc, cancel := dialWS(t, "ws"+strings.TrimPrefix(ts.URL, "http"))
	defer conn.Close()
	defer cancel()
	readType(t, rwc, "welcome")
	go s.Shutdown("the test has ended")
	readType(t, rwc, "system")
}

type bufferedConn struct {
	net.Conn
	r *bufio.Reader
}

func (b *bufferedConn) Read(p []byte) (int, error) {
	if b.r != nil {
		return b.r.Read(p)
	}
	return b.Conn.Read(p)
}

func TestClientRWReadsBufferedBytes(t *testing.T) {
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	go func() { _, _ = b.Write([]byte("abc")) }()
	c := &client{conn: a, br: bufio.NewReader(bytes.NewReader([]byte("xyz")))}
	rw := clientRW{c: c}
	buf := make([]byte, 3)
	if _, err := rw.Read(buf); err != nil || string(buf) != "xyz" {
		t.Fatalf("buffered read = %q %v", buf, err)
	}
}

func handshakeStatus(t *testing.T, addr, origin string) int {
	t.Helper()
	conn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	req := "GET /ws HTTP/1.1\r\nHost: " + addr + "\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==\r\nSec-WebSocket-Version: 13\r\n"
	if origin != "" {
		req += "Origin: " + origin + "\r\n"
	}
	req += "\r\n"
	if _, err := conn.Write([]byte(req)); err != nil {
		t.Fatal(err)
	}
	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	return resp.StatusCode
}

func TestOriginRejectsForeignAndMissing(t *testing.T) {
	s, _, _ := testServer(t)
	ts := httptest.NewServer(http.HandlerFunc(s.Upgrade))
	defer ts.Close()
	addr := strings.TrimPrefix(ts.URL, "http://")
	if got := handshakeStatus(t, addr, "https://example.org"); got != http.StatusForbidden {
		t.Fatalf("foreign origin status = %d", got)
	}
	if got := handshakeStatus(t, addr, ""); got != http.StatusForbidden {
		t.Fatalf("missing origin status = %d", got)
	}
}

func TestMaxMessageDisconnects(t *testing.T) {
	s, _, _ := testServer(t)
	ts := httptest.NewServer(http.HandlerFunc(s.Upgrade))
	defer ts.Close()
	url := "ws" + strings.TrimPrefix(ts.URL, "http")
	conn, c, cancel := dialWS(t, url)
	defer conn.Close()
	defer cancel()
	readType(t, c, "welcome")
	if err := wsutil.WriteClientText(conn, []byte(`{"type":"find","topic":"`+strings.Repeat("a", 9000)+`"}`)); err != nil {
		t.Fatal(err)
	}
	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	for {
		_, _, err := wsutil.ReadServerData(c)
		if err != nil {
			return
		}
	}
}

func TestFrameTokenBucket(t *testing.T) {
	c := &client{server: &Server{}}
	now := time.Unix(1000, 0)
	for i := 0; i < int(frameBurst); i++ {
		if allowed, _ := c.allowFrame(now); !allowed {
			t.Fatalf("burst frame %d rejected", i)
		}
	}
	allowed, disconnect := c.allowFrame(now)
	if allowed || disconnect {
		t.Fatal("11th burst frame should be dropped without disconnect")
	}
	for i := 1; i < frameDropDisconnect; i++ {
		allowed, disconnect = c.allowFrame(now)
		if i < frameDropDisconnect-1 && disconnect {
			t.Fatalf("disconnected at drop %d", i+1)
		}
	}
	if !disconnect {
		t.Fatal("50th drop should request disconnect")
	}
	if allowed, _ := c.allowFrame(now.Add(time.Second)); !allowed {
		t.Fatal("bucket should refill after a second")
	}
}

func TestFindSkipPerSessionLimit(t *testing.T) {
	s := &Server{findSkips: map[string][]time.Time{}}
	now := time.Unix(1000, 0)
	for i := 0; i < findSkipLimit; i++ {
		if !s.allowFindSkip("session", now.Add(time.Duration(i)*time.Second)) {
			t.Fatalf("find/skip %d rejected", i)
		}
	}
	if s.allowFindSkip("session", now.Add(30*time.Second)) {
		t.Fatal("21st find/skip in a minute should be dropped")
	}
	if !s.allowFindSkip("session", now.Add(2*time.Minute)) {
		t.Fatal("old find/skip entries should prune")
	}
}

func TestConnectionCapsReturn503(t *testing.T) {
	t.Run("per-ip", func(t *testing.T) {
		s, _, _ := testServer(t)
		s.SetConnectionLimits(100, 1)
		ts := httptest.NewServer(http.HandlerFunc(s.Upgrade))
		defer ts.Close()
		url := "ws" + strings.TrimPrefix(ts.URL, "http")
		conn, c, cancel := dialWS(t, url)
		defer conn.Close()
		defer cancel()
		readType(t, c, "welcome")
		if got := handshakeStatus(t, strings.TrimPrefix(ts.URL, "http://"), "https://kahal.space"); got != http.StatusServiceUnavailable {
			t.Fatalf("per-ip cap status = %d", got)
		}
	})
	t.Run("global", func(t *testing.T) {
		s, _, _ := testServer(t)
		s.SetConnectionLimits(1, 100)
		ts := httptest.NewServer(http.HandlerFunc(s.Upgrade))
		defer ts.Close()
		url := "ws" + strings.TrimPrefix(ts.URL, "http")
		conn, c, cancel := dialWS(t, url)
		defer conn.Close()
		defer cancel()
		readType(t, c, "welcome")
		if got := handshakeStatus(t, strings.TrimPrefix(ts.URL, "http://"), "https://kahal.space"); got != http.StatusServiceUnavailable {
			t.Fatalf("global cap status = %d", got)
		}
	})
}

func TestIdleConnectionSwept(t *testing.T) {
	g, err := guard.New(guard.Config{TurnstileBypass: true})
	if err != nil {
		t.Fatal(err)
	}
	mm := match.New()
	ctx, cancel := context.WithCancel(context.Background())
	s := NewServer(mm, g, 2)
	s.idleTimeout = 60 * time.Millisecond
	s.idleSweepPeriod = 10 * time.Millisecond
	go s.Run(ctx)
	defer func() { s.Close(); cancel() }()
	ts := httptest.NewServer(http.HandlerFunc(s.Upgrade))
	defer ts.Close()
	url := "ws" + strings.TrimPrefix(ts.URL, "http")
	conn, c, cancelDial := dialWS(t, url)
	defer conn.Close()
	defer cancelDial()
	readType(t, c, "welcome")
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if mm.Online() == 0 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("idle connection was not swept")
}

func TestVoiceChunkBucketIsSeparate(t *testing.T) {
	c := &client{server: &Server{}}
	now := time.Unix(2000, 0)
	for i := 0; i < int(chunkBurst); i++ {
		if !c.allowChunk(now) {
			t.Fatalf("chunk %d rejected inside burst", i+1)
		}
	}
	if c.allowChunk(now) {
		t.Fatal("chunk over 15/s should be dropped")
	}
	if allowed, _ := c.allowFrame(now); !allowed {
		t.Fatal("voice chunks must not consume the normal text bucket")
	}
	if !c.allowChunk(now.Add(time.Second)) {
		t.Fatal("chunk bucket should refill after a second")
	}
}

func TestVoiceFramesOverWebSocket(t *testing.T) {
	s, _, _ := testServer(t)
	ts := httptest.NewServer(http.HandlerFunc(s.Upgrade))
	defer ts.Close()
	url := "ws" + strings.TrimPrefix(ts.URL, "http")
	ca, a, cancelA := dialWS(t, url)
	defer ca.Close()
	defer cancelA()
	cb, b, cancelB := dialWS(t, url)
	defer cb.Close()
	defer cancelB()
	readType(t, a, "welcome")
	readType(t, b, "welcome")
	write := func(c net.Conn, s string) {
		t.Helper()
		if err := wsutil.WriteClientText(c, []byte(s)); err != nil {
			t.Fatal(err)
		}
	}
	write(ca, `{"type":"find","topic":"ignored-by-server"}`)
	write(cb, `{"type":"find"}`)
	readType(t, a, "matched")
	readType(t, b, "matched")
	iv := base64.StdEncoding.EncodeToString([]byte("0123456789ab"))
	ct := base64.StdEncoding.EncodeToString([]byte("cipher"))
	for i := 0; i < 3; i++ {
		write(ca, `{"type":"msg","iv":"`+iv+`","data":"`+ct+`"}`)
		readType(t, b, "msg")
		write(cb, `{"type":"msg","iv":"`+iv+`","data":"`+ct+`"}`)
		readType(t, a, "msg")
	}
	readType(t, a, "voice_ready")
	readType(t, b, "voice_ready")
	write(ca, `{"type":"voice_ok"}`)
	readType(t, a, "voice_ok")
	readType(t, b, "voice_ok")
	write(cb, `{"type":"voice_ok"}`)
	if m := readType(t, a, "voice_ok"); m["enabled"] != true {
		t.Fatalf("voice_ok A = %v", m)
	}
	if m := readType(t, b, "voice_ok"); m["enabled"] != true {
		t.Fatalf("voice_ok B = %v", m)
	}
	id := "abcdef0123456789"
	write(ca, `{"type":"vn_start","id":"`+id+`","mime":"audio/webm;codecs=opus","dur_ms":30000,"chunks":11,"iv":"`+iv+`"}`)
	if m := readType(t, b, "vn_start"); m["chunks"] != float64(11) || m["dur_ms"] != float64(30000) {
		t.Fatalf("vn_start = %v", m)
	}
	big := base64.StdEncoding.EncodeToString(make([]byte, 6000))
	// Blast the whole note before reading: frames can share one TCP read and
	// must all be drained from the buffered reader.
	for seq := 0; seq < 11; seq++ {
		chunk := big
		if seq == 10 {
			chunk = base64.StdEncoding.EncodeToString(make([]byte, 2811))
		}
		write(ca, `{"type":"vn_chunk","id":"`+id+`","seq":`+formatInt(seq)+`,"data":"`+chunk+`"}`)
	}
	write(ca, `{"type":"vn_end","id":"`+id+`"}`)
	for seq := 0; seq < 11; seq++ {
		if m := readType(t, b, "vn_chunk"); m["seq"] != float64(seq) {
			t.Fatalf("vn_chunk seq = %v", m)
		}
	}
	readType(t, b, "vn_end")
	// 31st second and a 13th chunk are rejected with an error frame.
	write(ca, `{"type":"vn_start","id":"1111111111111111","mime":"audio/mp4","dur_ms":31001,"chunks":1,"iv":"`+iv+`"}`)
	if m := readType(t, a, "error"); m["message"] == "" {
		t.Fatal("expected error for 31st second")
	}
	write(ca, `{"type":"vn_start","id":"2222222222222222","mime":"audio/mp4","dur_ms":30000,"chunks":13,"iv":"`+iv+`"}`)
	if m := readType(t, a, "error"); m["message"] == "" {
		t.Fatal("expected error for 13 chunks")
	}
}

func formatInt(n int) string {
	if n == 0 {
		return "0"
	}
	var out []byte
	for n > 0 {
		out = append([]byte{byte('0' + n%10)}, out...)
		n /= 10
	}
	return string(out)
}
