// Command kahal-bench benchmarks concurrent 1-to-1 matched pairs and measures
// relay latency from one peer to the other. Frames are opaque test ciphertext,
// never plaintext chat.
package main

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"net"
	"os"
	"os/signal"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/gobwas/ws"
	"github.com/gobwas/ws/wsutil"
)

type client struct {
	conn net.Conn
	rw   *bufio.Reader
}

type connReader struct{ client *client }

func (r *connReader) Read(p []byte) (int, error)  { return r.client.rw.Read(p) }
func (r *connReader) Write(p []byte) (int, error) { return r.client.conn.Write(p) }

func (c *client) readFrame(timeout time.Duration) (map[string]any, error) {
	_ = c.conn.SetReadDeadline(time.Now().Add(timeout))
	data, _, err := wsutil.ReadServerData(&connReader{client: c})
	if err != nil {
		return nil, err
	}
	var m map[string]any
	if err := json.Unmarshal(data, &m); err != nil {
		return nil, err
	}
	return m, nil
}

func dial(ctx context.Context, url string) (*client, error) {
	origin := os.Getenv("KAHAL_BENCH_ORIGIN")
	if origin == "" {
		origin = "https://kahal.space"
	}
	d := ws.Dialer{Header: ws.HandshakeHeaderString("Origin: " + origin + "\r\n")}
	conn, br, _, err := d.Dial(ctx, url)
	if err != nil {
		return nil, err
	}
	if br == nil {
		br = bufio.NewReader(conn)
	}
	c := &client{conn: conn, rw: br}
	if _, err := readType(ctx, c, "welcome", 3*time.Second); err != nil {
		conn.Close()
		return nil, err
	}
	return c, nil
}

func readType(ctx context.Context, c *client, want string, timeout time.Duration) (map[string]any, error) {
	deadline := time.Now().Add(timeout)
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		left := time.Until(deadline)
		if left <= 0 {
			return nil, fmt.Errorf("timed out waiting for %s", want)
		}
		m, err := c.readFrame(left)
		if err != nil {
			return nil, err
		}
		if want == "" || m["type"] == want {
			return m, nil
		}
	}
}

func writeJSON(c *client, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return wsutil.WriteClientText(c.conn, b)
}

func setupPair(ctx context.Context, url string) (*client, *client, error) {
	a, err := dial(ctx, url)
	if err != nil {
		return nil, nil, err
	}
	if err := writeJSON(a, map[string]any{"type": "find", "topic": ""}); err != nil {
		a.conn.Close()
		return nil, nil, err
	}
	time.Sleep(15 * time.Millisecond)
	b, err := dial(ctx, url)
	if err != nil {
		a.conn.Close()
		return nil, nil, err
	}
	if err := writeJSON(b, map[string]any{"type": "find", "topic": ""}); err != nil {
		a.conn.Close()
		b.conn.Close()
		return nil, nil, err
	}
	if _, err := readType(ctx, a, "matched", 3*time.Second); err != nil {
		a.conn.Close()
		b.conn.Close()
		return nil, nil, err
	}
	if _, err := readType(ctx, b, "matched", 3*time.Second); err != nil {
		a.conn.Close()
		b.conn.Close()
		return nil, nil, err
	}
	return a, b, nil
}

type stats struct {
	mu        sync.Mutex
	latencies []float64
}

func (s *stats) add(ms float64) {
	s.mu.Lock()
	s.latencies = append(s.latencies, ms)
	s.mu.Unlock()
}

func (s *stats) summary(pairs int, rate float64, elapsed time.Duration, sent, recv, failed uint64) string {
	s.mu.Lock()
	lat := append([]float64(nil), s.latencies...)
	s.mu.Unlock()
	sort.Float64s(lat)
	avg, p99 := 0.0, 0.0
	if len(lat) > 0 {
		for _, v := range lat {
			avg += v
		}
		avg /= float64(len(lat))
		idx := int(float64(len(lat))*0.99) - 1
		if idx < 0 {
			idx = 0
		}
		if idx >= len(lat) {
			idx = len(lat) - 1
		}
		p99 = lat[idx]
	}
	return fmt.Sprintf("kahal-bench pairs=%d rate=%.2f/s duration=%s sent=%d received=%d failed=%d avg_ms=%.2f p99_ms=%.2f",
		pairs, rate, elapsed.Round(time.Millisecond), sent, recv, failed, avg, p99)
}

// runPair sends from A to B and measures the relay latency B observes.
func runPair(ctx context.Context, a, b *client, rate float64, st *stats, sent, recv, failed *atomic.Uint64) {
	stopClose := context.AfterFunc(ctx, func() { a.conn.Close(); b.conn.Close() })
	defer stopClose()
	defer a.conn.Close()
	defer b.conn.Close()
	var wg sync.WaitGroup
	var mu sync.Mutex
	sentAt := map[string]time.Time{}
	wg.Add(2)
	// Drain A's inbound frames (telemetry, errors) so its socket never stalls.
	go func() {
		defer wg.Done()
		for {
			if _, err := a.readFrame(500 * time.Millisecond); err != nil {
				if ne, ok := err.(net.Error); ok && ne.Timeout() && ctx.Err() == nil {
					continue
				}
				return
			}
		}
	}()
	// B receives relayed ciphertext and matches each IV to its send time.
	go func() {
		defer wg.Done()
		for {
			if ctx.Err() != nil {
				return
			}
			m, err := b.readFrame(500 * time.Millisecond)
			if err != nil {
				if ne, ok := err.(net.Error); ok && ne.Timeout() && ctx.Err() == nil {
					continue
				}
				return
			}
			if m["type"] != "msg" {
				continue
			}
			iv, _ := m["iv"].(string)
			mu.Lock()
			started, ok := sentAt[iv]
			if ok {
				delete(sentAt, iv)
			}
			mu.Unlock()
			if ok {
				st.add(float64(time.Since(started).Microseconds()) / 1000)
				recv.Add(1)
			}
		}
	}()
	payload := base64.StdEncoding.EncodeToString(make([]byte, 64))
	ivBytes := make([]byte, 12)
	interval := intervalForRate(rate)
	for {
		_, _ = rand.Read(ivBytes)
		iv := base64.StdEncoding.EncodeToString(ivBytes)
		mu.Lock()
		sentAt[iv] = time.Now()
		mu.Unlock()
		if err := writeJSON(a, map[string]any{"type": "msg", "iv": iv, "data": payload}); err != nil {
			failed.Add(1)
			break
		}
		sent.Add(1)
		select {
		case <-ctx.Done():
			goto done
		case <-time.After(interval):
		}
	}
done:
	// Unblock readers on shutdown.
	a.conn.Close()
	b.conn.Close()
	wg.Wait()
}

func main() {
	url := flag.String("url", "ws://127.0.0.1:8080/ws", "WebSocket endpoint")
	pairs := flag.Int("pairs", 5, "number of concurrent 1-to-1 matched pairs")
	clients := flag.Int("clients", 0, "deprecated alias: number of clients (pairs = clients/2)")
	rate := flag.Float64("rate", 1, "messages per second per pair")
	duration := flag.Duration("duration", 15*time.Second, "test duration")
	token := flag.String("token", os.Getenv("KAHAL_TOKEN"), "optional Turnstile token")
	flag.Parse()
	if *clients > 0 && *pairs == 5 {
		*pairs = *clients / 2
	}
	if *pairs <= 0 || *rate <= 0 {
		log.Fatalf("kahal-bench: --pairs and --rate must be positive")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	ctx, cancel := context.WithTimeout(ctx, *duration)
	defer cancel()

	u := *url
	if *token != "" {
		sep := "?"
		if strings.Contains(u, "?") {
			sep = "&"
		}
		u += sep + "token=" + *token
	}

	var st stats
	var sent, recv, failed atomic.Uint64
	var wg sync.WaitGroup
	start := time.Now()
	for i := 0; i < *pairs; i++ {
		if ctx.Err() != nil {
			failed.Add(1)
			break
		}
		a, b, err := setupPair(ctx, u)
		if err != nil {
			failed.Add(1)
			log.Printf("kahal-bench: pair %d setup: %v", i, err)
			continue
		}
		wg.Add(1)
		go func(a, b *client) {
			defer wg.Done()
			runPair(ctx, a, b, *rate, &st, &sent, &recv, &failed)
		}(a, b)
	}
	<-ctx.Done()
	wg.Wait()
	fmt.Println(st.summary(*pairs, *rate, time.Since(start), sent.Load(), recv.Load(), failed.Load()))
}

func intervalForRate(rate float64) time.Duration {
	if rate <= 0 {
		return time.Second
	}
	return time.Duration(float64(time.Second) / rate)
}
