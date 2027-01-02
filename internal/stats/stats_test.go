package stats

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

type memoryBackend struct {
	mu        sync.Mutex
	hashes    map[string]map[string]int64
	sets      map[string]map[string]struct{}
	hll       map[string]map[string]struct{}
	sCardsErr error
}

func newMemoryBackend() *memoryBackend {
	return &memoryBackend{hashes: map[string]map[string]int64{}, sets: map[string]map[string]struct{}{}, hll: map[string]map[string]struct{}{}}
}

func (b *memoryBackend) HIncrBy(_ context.Context, key, field string, n int64) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	h := b.hashes[key]
	if h == nil {
		h = map[string]int64{}
		b.hashes[key] = h
	}
	h[field] += n
	return nil
}

func (b *memoryBackend) HMax(_ context.Context, key, field string, n int64) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	h := b.hashes[key]
	if h == nil {
		h = map[string]int64{}
		b.hashes[key] = h
	}
	if n > h[field] {
		h[field] = n
	}
	return nil
}

func (b *memoryBackend) SAdd(_ context.Context, key string, members []string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	s := b.sets[key]
	if s == nil {
		s = map[string]struct{}{}
		b.sets[key] = s
	}
	for _, m := range members {
		s[m] = struct{}{}
	}
	return nil
}

func (b *memoryBackend) HGetAll(_ context.Context, key string) (map[string]string, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := map[string]string{}
	for k, v := range b.hashes[key] {
		out[k] = strconv.FormatInt(v, 10)
	}
	return out, nil
}

func (b *memoryBackend) SCard(_ context.Context, key string) (int64, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return int64(len(b.sets[key])), nil
}

func (b *memoryBackend) PFAdd(_ context.Context, key string, members []string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	h := b.hll[key]
	if h == nil {
		h = map[string]struct{}{}
		b.hll[key] = h
	}
	for _, m := range members {
		h[m] = struct{}{}
	}
	return nil
}

func (b *memoryBackend) PFCount(_ context.Context, key string) (int64, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return int64(len(b.hll[key])), nil
}

func TestStoreAggregatesAndReport(t *testing.T) {
	now := time.Date(2026, 12, 30, 17, 15, 0, 0, time.UTC) // 20:15 EAT
	b := newMemoryBackend()
	s := newStore(b, func() time.Time { return now })
	s.LandingView()
	s.QueueJoin()
	s.QueueJoin()
	s.PairFormed()
	s.MessageRelayed()
	s.MessageRelayed()
	s.MessageRelayed()
	s.ChatEnded(61 * time.Second)
	s.ChatEnded(30 * time.Second)
	s.QueueAbandon(4*time.Second, "disconnected", "text")
	s.QueueAbandon(6*time.Second, "cancelled", "video")
	s.CountrySeen("ke")
	s.CountrySeen("KE")
	s.CountrySeen("US")
	s.CountrySeen("XX")
	s.CountrySeen("")
	s.ObserveOnline(12)
	s.ObserveOnline(7)
	// A later sample must not lower the daily peak.
	s.ObserveOnline(15)
	s.UniqueVisitor("visitor-a")
	s.UniqueVisitor("visitor-b")
	s.UniqueVisitor("visitor-a")
	s.SourceSeen("x")
	s.SourceSeen("tiktok")
	s.SourceSeen("x")
	s.SourceSeen("bogus")

	rep, err := s.Report(context.Background(), now)
	if err != nil {
		t.Fatal(err)
	}
	got := rep.Today
	if got.Date != "2026-12-30" || got.LandingViews != 1 || got.QueueJoins != 2 ||
		got.QueueAbandons != 2 || got.AvgWaitBeforeLeavingSeconds != 5 ||
		got.PairsFormed != 1 || got.MessagesRelayed != 3 || got.ChatsOver1Min != 1 ||
		got.PeakConcurrentUsers != 15 || got.CountriesSeen != 2 || got.UniqueVisitors != 2 ||
		got.QueueAbandonsCancelled != 1 || got.QueueAbandonsDisconnected != 1 ||
		got.QueueAbandonsText != 1 || got.QueueAbandonsVideo != 1 ||
		got.QueueWaitLt10s != 2 {
		t.Fatalf("today = %+v", got)
	}
	if got.LandingSources["x"] != 2 || got.LandingSources["tiktok"] != 1 || got.LandingSources["bogus"] != 0 {
		t.Fatalf("sources = %+v", got.LandingSources)
	}
	if rep.Yesterday.Date != "2026-12-29" || rep.Yesterday.QueueJoins != 0 {
		t.Fatalf("yesterday = %+v", rep.Yesterday)
	}
	if len(rep.Last7Days) != 7 || rep.Last7Days[6].Date != "2026-12-30" || rep.Last7Days[0].Date != "2026-12-24" {
		t.Fatalf("last7 = %+v", rep.Last7Days)
	}
	bucket := rep.HourlyEAT["2026-12-30"]["20"]
	if bucket.QueueJoins != 2 || bucket.PairsFormed != 1 {
		t.Fatalf("hourly 20 = %+v", bucket)
	}
}

func TestStoreUsesUTCDayAndEATHour(t *testing.T) {
	// 01:00 EAT on 30 Dec is 22:00 UTC on 29 Dec.
	now := time.Date(2026, 12, 29, 22, 0, 0, 0, time.UTC)
	s := newStore(newMemoryBackend(), func() time.Time { return now })
	s.QueueJoin()
	rep, err := s.Report(context.Background(), now)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Today.Date != "2026-12-29" || rep.Today.QueueJoins != 1 {
		t.Fatalf("UTC day = %+v", rep.Today)
	}
	if got := rep.HourlyEAT["2026-12-30"]["01"].QueueJoins; got != 1 {
		t.Fatalf("EAT hour 01 queue_joins = %d; hourly=%v", got, rep.HourlyEAT)
	}
}

func TestPeakPersistsAcrossBuffers(t *testing.T) {
	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	b := newMemoryBackend()
	s := newStore(b, func() time.Time { return now })
	s.ObserveOnline(20)
	if err := s.Flush(context.Background()); err != nil {
		t.Fatal(err)
	}
	s.ObserveOnline(10)
	if err := s.Flush(context.Background()); err != nil {
		t.Fatal(err)
	}
	rep, err := s.Report(context.Background(), now)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Today.PeakConcurrentUsers != 20 {
		t.Fatalf("peak = %d, want 20", rep.Today.PeakConcurrentUsers)
	}
}

// fakeValkey is a tiny RESP2 server used to exercise the real Valkey client.
func fakeValkey(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	hashes := map[string]map[string]int64{}
	sets := map[string]map[string]struct{}{}
	hll := map[string]map[string]struct{}{}
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				r := bufio.NewReader(c)
				for {
					req, err := readReply(r)
					if err != nil {
						return
					}
					arr, _ := req.([]any)
					if len(arr) == 0 {
						continue
					}
					cmd, _ := arr[0].(string)
					args := make([]string, len(arr))
					for i := range arr {
						args[i], _ = arr[i].(string)
					}
					mu.Lock()
					switch strings.ToUpper(cmd) {
					case "HINCRBY":
						h := hashes[args[1]]
						if h == nil {
							h = map[string]int64{}
							hashes[args[1]] = h
						}
						n, _ := strconv.ParseInt(args[3], 10, 64)
						h[args[2]] += n
						fmt.Fprintf(c, ":%d\r\n", h[args[2]])
					case "EVAL":
						// EVAL script 1 key field value: hash max for peak.
						h := hashes[args[3]]
						if h == nil {
							h = map[string]int64{}
							hashes[args[3]] = h
						}
						n, _ := strconv.ParseInt(args[5], 10, 64)
						if n > h[args[4]] {
							h[args[4]] = n
						}
						fmt.Fprintf(c, ":%d\r\n", h[args[4]])
					case "SADD":
						s := sets[args[1]]
						if s == nil {
							s = map[string]struct{}{}
							sets[args[1]] = s
						}
						added := 0
						for _, m := range args[2:] {
							if _, ok := s[m]; !ok {
								s[m] = struct{}{}
								added++
							}
						}
						fmt.Fprintf(c, ":%d\r\n", added)
					case "HGETALL":
						h := hashes[args[1]]
						fmt.Fprintf(c, "*%d\r\n", len(h)*2)
						for k, v := range h {
							fmt.Fprintf(c, "$%d\r\n%s\r\n$%d\r\n%d\r\n", len(k), k, len(strconv.FormatInt(v, 10)), v)
						}
					case "SCARD":
						fmt.Fprintf(c, ":%d\r\n", len(sets[args[1]]))
					case "PFADD":
						h := hll[args[1]]
						if h == nil {
							h = map[string]struct{}{}
							hll[args[1]] = h
						}
						for _, m := range args[2:] {
							h[m] = struct{}{}
						}
						fmt.Fprintf(c, ":1\r\n")
					case "PFCOUNT":
						fmt.Fprintf(c, ":%d\r\n", len(hll[args[1]]))
					default:
						fmt.Fprintf(c, "-ERR unknown cmd %s\r\n", cmd)
					}
					mu.Unlock()
				}
			}(conn)
		}
	}()
	t.Cleanup(func() { _ = ln.Close() })
	return ln.Addr().String()
}

func TestValkeyBackendRoundTrip(t *testing.T) {
	addr := fakeValkey(t)
	now := time.Date(2026, 12, 30, 17, 15, 0, 0, time.UTC)
	s := newStore(newValkeyBackend(addr), func() time.Time { return now })
	s.LandingView()
	s.QueueJoin()
	s.PairFormed()
	s.MessageRelayed()
	s.QueueAbandon(3*time.Second, "disconnected", "text")
	s.CountrySeen("KE")
	s.ObserveOnline(9)
	rep, err := s.Report(context.Background(), now)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Today.LandingViews != 1 || rep.Today.QueueJoins != 1 || rep.Today.PairsFormed != 1 ||
		rep.Today.MessagesRelayed != 1 || rep.Today.QueueAbandons != 1 ||
		rep.Today.AvgWaitBeforeLeavingSeconds != 3 || rep.Today.CountriesSeen != 1 ||
		rep.Today.PeakConcurrentUsers != 9 {
		t.Fatalf("report = %+v", rep.Today)
	}
	if got := rep.HourlyEAT["2026-12-30"]["20"]; got.QueueJoins != 1 || got.PairsFormed != 1 {
		t.Fatalf("hourly = %+v", got)
	}
}

type flakyBackend struct {
	inner     *memoryBackend
	mu        sync.Mutex
	failAfter int // -1 = healthy; otherwise fail from this write index
	writes    int
}

func (b *flakyBackend) allowWrite() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.failAfter >= 0 && b.writes >= b.failAfter {
		return errors.New("valkey outage")
	}
	b.writes++
	return nil
}

func (b *flakyBackend) writeCount() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.writes
}

func (b *flakyBackend) recover() {
	b.mu.Lock()
	b.failAfter = -1
	b.mu.Unlock()
}

func (b *flakyBackend) HIncrBy(ctx context.Context, key, field string, n int64) error {
	if err := b.allowWrite(); err != nil {
		return err
	}
	return b.inner.HIncrBy(ctx, key, field, n)
}
func (b *flakyBackend) HMax(ctx context.Context, key, field string, n int64) error {
	if err := b.allowWrite(); err != nil {
		return err
	}
	return b.inner.HMax(ctx, key, field, n)
}
func (b *flakyBackend) SAdd(ctx context.Context, key string, members []string) error {
	if err := b.allowWrite(); err != nil {
		return err
	}
	return b.inner.SAdd(ctx, key, members)
}
func (b *flakyBackend) HGetAll(ctx context.Context, key string) (map[string]string, error) {
	return b.inner.HGetAll(ctx, key)
}
func (b *flakyBackend) SCard(ctx context.Context, key string) (int64, error) {
	return b.inner.SCard(ctx, key)
}
func (b *flakyBackend) PFAdd(ctx context.Context, key string, members []string) error {
	if err := b.allowWrite(); err != nil {
		return err
	}
	return b.inner.PFAdd(ctx, key, members)
}
func (b *flakyBackend) PFCount(ctx context.Context, key string) (int64, error) {
	return b.inner.PFCount(ctx, key)
}

func TestFlushRetainsCountersDuringOutage(t *testing.T) {
	now := time.Date(2026, 12, 30, 17, 15, 0, 0, time.UTC)
	b := &flakyBackend{inner: newMemoryBackend(), failAfter: 0}
	s := newStore(b, func() time.Time { return now })
	ctx := context.Background()
	s.LandingView()
	s.QueueJoin()
	s.PairFormed()
	s.MessageRelayed()
	s.CountrySeen("KE")
	s.ObserveOnline(5)
	s.QueueAbandon(2*time.Second, "disconnected", "text")
	if err := s.Flush(ctx); err == nil {
		t.Fatal("flush during outage unexpectedly succeeded")
	}
	// The failed batch must still be buffered and merged with new increments.
	s.LandingView()
	s.MessageRelayed()
	s.QueueJoin()
	s.CountrySeen("US")
	s.ObserveOnline(8)
	s.QueueAbandon(4*time.Second, "disconnected", "text")
	b.recover()
	rep, err := s.Report(ctx, now)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Today.LandingViews != 2 || rep.Today.QueueJoins != 2 || rep.Today.PairsFormed != 1 ||
		rep.Today.MessagesRelayed != 2 || rep.Today.CountriesSeen != 2 ||
		rep.Today.PeakConcurrentUsers != 8 || rep.Today.QueueAbandons != 2 ||
		rep.Today.AvgWaitBeforeLeavingSeconds != 3 {
		t.Fatalf("after outage recovery = %+v", rep.Today)
	}
	if got := rep.HourlyEAT["2026-12-30"]["20"]; got.QueueJoins != 2 || got.PairsFormed != 1 {
		t.Fatalf("hourly after outage = %+v", got)
	}
}

func TestFlushRetainsUnwrittenCountersAfterPartialWrite(t *testing.T) {
	now := time.Date(2026, 12, 30, 17, 15, 0, 0, time.UTC)
	b := &flakyBackend{inner: newMemoryBackend(), failAfter: 2}
	s := newStore(b, func() time.Time { return now })
	ctx := context.Background()
	s.LandingView()
	s.QueueJoin()
	s.PairFormed()
	s.MessageRelayed()
	s.CountrySeen("KE")
	s.ObserveOnline(5)
	if err := s.Flush(ctx); err == nil {
		t.Fatal("partial flush unexpectedly succeeded")
	}
	// Add concurrent increments while the unwritten remainder is buffered.
	s.LandingView()
	s.PairFormed()
	s.MessageRelayed()
	s.CountrySeen("US")
	s.ObserveOnline(9)
	b.recover()
	rep, err := s.Report(ctx, now)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Today.LandingViews != 2 || rep.Today.QueueJoins != 1 || rep.Today.PairsFormed != 2 ||
		rep.Today.MessagesRelayed != 2 || rep.Today.CountriesSeen != 2 ||
		rep.Today.PeakConcurrentUsers != 9 {
		t.Fatalf("after partial write recovery = %+v", rep.Today)
	}
}

func TestReadOnlyReportDoesNotWriteOrFlush(t *testing.T) {
	now := time.Date(2026, 12, 30, 17, 15, 0, 0, time.UTC)
	b := &flakyBackend{inner: newMemoryBackend(), failAfter: -1}
	s := newStore(b, func() time.Time { return now })
	s.LandingView()
	rep, err := s.ReadOnlyReport(context.Background(), now)
	if err != nil {
		t.Fatal(err)
	}
	if b.writeCount() != 0 {
		t.Fatalf("read-only report wrote %d commands", b.writeCount())
	}
	if rep.Today.LandingViews != 0 {
		t.Fatalf("unflushed landing view visible: %+v", rep.Today)
	}
	if _, err := s.Report(context.Background(), now); err != nil {
		t.Fatal(err)
	}
	if b.writeCount() == 0 {
		t.Fatal("normal report did not flush")
	}
}
