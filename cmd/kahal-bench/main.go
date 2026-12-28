// Command kahal-bench is a small distributed WebSocket load generator.
package main

import (
	"bufio"
	"context"
	"flag"
	"fmt"
	"log"
	"net"
	"os"
	"os/signal"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/gobwas/ws"
	"github.com/gobwas/ws/wsutil"
)

func main() {
	url := flag.String("url", "ws://127.0.0.1:8080/ws", "WebSocket endpoint")
	clients := flag.Int("clients", 50, "number of concurrent clients")
	rate := flag.Float64("rate", 1, "messages per second per client")
	duration := flag.Duration("duration", 20*time.Second, "test duration")
	ramp := flag.Duration("ramp", 0, "optional client ramp time")
	token := flag.String("token", os.Getenv("KAHAL_TOKEN"), "optional Turnstile token")
	flag.Parse()
	if *clients <= 0 || *rate <= 0 {
		log.Fatalf("kahal-bench: --clients and --rate must be positive")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	ctx, cancel := context.WithTimeout(ctx, *duration)
	defer cancel()

	var sent, recv, failed atomic.Uint64
	var wg sync.WaitGroup
	start := time.Now()
	for i := 0; i < *clients; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			if *ramp > 0 {
				delay := time.Duration(int64(*ramp) * int64(id) / int64(*clients))
				select {
				case <-time.After(delay):
				case <-ctx.Done():
					return
				}
			}
			u := *url
			if *token != "" {
				sep := "?"
				if strings.Contains(u, "?") {
					sep = "&"
				}
				u += sep + "token=" + *token
			}
			conn, br, _, err := ws.DefaultDialer.Dial(ctx, u)
			if err != nil {
				failed.Add(1)
				return
			}
			defer conn.Close()
			if br != nil {
				defer ws.PutReader(br)
			}
			rwc := &bufferedConn{Conn: conn, r: br}
			go func() {
				for {
					if _, _, err := wsutil.ReadServerData(rwc); err != nil {
						return
					}
					recv.Add(1)
				}
			}()
			interval := intervalForRate(*rate)
			payload := []byte(fmt.Sprintf(`{"type":"message","body":"kahal-bench client %d says hello"}`, id))
			for {
				select {
				case <-ctx.Done():
					return
				default:
				}
				if err := wsutil.WriteClientText(conn, payload); err != nil {
					failed.Add(1)
					return
				}
				sent.Add(1)
				select {
				case <-time.After(interval):
				case <-ctx.Done():
					return
				}
			}
		}(i)
	}
	wg.Wait()
	elapsed := time.Since(start)
	fmt.Printf("kahal-bench clients=%d rate=%.2f/s duration=%s sent=%d received=%d failed=%d elapsed=%s\n",
		*clients, *rate, elapsed.Round(time.Millisecond), sent.Load(), recv.Load(), failed.Load(), elapsed.Round(time.Millisecond))
}

func intervalForRate(rate float64) time.Duration {
	if rate <= 0 {
		return time.Second
	}
	return time.Duration(float64(time.Second) / rate)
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
