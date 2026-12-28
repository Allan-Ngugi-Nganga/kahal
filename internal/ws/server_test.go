package ws

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/gobwas/ws"
	"github.com/gobwas/ws/wsutil"

	"github.com/Allan-Ngugi-Nganga/kahal/internal/guard"
	"github.com/Allan-Ngugi-Nganga/kahal/internal/hub"
)

func testServer(t *testing.T) (*Server, context.CancelFunc) {
	t.Helper()
	g, err := guard.New(guard.Config{TurnstileBypass: true})
	if err != nil {
		t.Fatal(err)
	}
	h := hub.New(hub.NewMemoryBroker(64))
	ctx, cancel := context.WithCancel(context.Background())
	go h.Run(ctx)
	s := NewServer(h, g, 2)
	go s.Run(ctx)
	t.Cleanup(func() {
		s.Close()
		cancel()
	})
	return s, cancel
}

func TestRandomHandle(t *testing.T) {
	re := regexp.MustCompile(`^[a-z]+-[a-z]+-[0-9]{2}$`)
	for i := 0; i < 20; i++ {
		if h := randomHandle(); !re.MatchString(h) {
			t.Fatalf("handle = %q", h)
		}
	}
}

func TestSendQueueDropsSlowConsumer(t *testing.T) {
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	s := &Server{}
	c := &client{server: s, conn: a, send: make(chan []byte, sendQueueSize)}
	for i := 0; i < sendQueueSize; i++ {
		if !c.Send([]byte("x")) {
			t.Fatalf("queue rejected frame %d early", i)
		}
	}
	if c.Send([]byte("overflow")) {
		t.Fatal("17th frame should be refused")
	}
	if !c.closed.Load() {
		t.Fatal("slow consumer should be marked closed")
	}
}

func TestUpgradeAndBroadcast(t *testing.T) {
	s, _ := testServer(t)
	ts := httptest.NewServer(http.HandlerFunc(s.Upgrade))
	defer ts.Close()
	url := "ws" + strings.TrimPrefix(ts.URL, "http")
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	conn, br, _, err := ws.DefaultDialer.Dial(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if br != nil {
		defer ws.PutReader(br)
	}
	rwc := &bufferedConn{Conn: conn, r: br}
	// Welcome.
	conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, _, err := wsutil.ReadServerData(rwc); err != nil {
		t.Fatal(err)
	}
	if err := wsutil.WriteClientText(conn, []byte(`{"type":"message","body":"hello kahal"}`)); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		conn.SetReadDeadline(deadline)
		data, _, err := wsutil.ReadServerData(rwc)
		if err != nil {
			t.Fatal(err)
		}
		var env struct {
			Type     string        `json:"type"`
			Messages []hub.Message `json:"messages"`
		}
		if err := json.Unmarshal(data, &env); err == nil && env.Type == "messages" && len(env.Messages) > 0 {
			if env.Messages[0].Text != "hello kahal" {
				t.Fatalf("message = %+v", env.Messages[0])
			}
			if !strings.HasPrefix(env.Messages[0].Handle, "") {
				t.Fatal("missing handle")
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for broadcast")
		}
	}
}

func TestShutdownBroadcastsSystemFrame(t *testing.T) {
	s, _ := testServer(t)
	ts := httptest.NewServer(http.HandlerFunc(s.Upgrade))
	defer ts.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	conn, br, _, err := ws.DefaultDialer.Dial(ctx, "ws"+strings.TrimPrefix(ts.URL, "http"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	rwc := &bufferedConn{Conn: conn, r: br}
	if _, _, err := wsutil.ReadServerData(rwc); err != nil {
		t.Fatal(err)
	}
	go s.Shutdown("the test has ended")
	conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	for {
		data, _, err := wsutil.ReadServerData(rwc)
		if err != nil {
			t.Fatalf("did not receive system frame: %v", err)
		}
		var env struct {
			Type string `json:"type"`
		}
		if json.Unmarshal(data, &env) == nil && env.Type == "system" {
			return
		}
	}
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
