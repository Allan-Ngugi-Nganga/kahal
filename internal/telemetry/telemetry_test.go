package telemetry

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestSamplePublishesAtomicSnapshot(t *testing.T) {
	var published []byte
	tr := New(Sources{
		Online:          func() int { return 7 },
		Pairs:           func() int { return 3 },
		Countries:       func() int { return 2 },
		ActiveCountries: func() []string { return []string{"KE", "US"} },
		TopCountries:    func() []TopCountry { return []TopCountry{{Code: "KE", GoodPct: 100, Chats: 3}} },
		P99MS:           func() float64 { return 3.2 },
	}, func(_ string, payload []byte) { published = append([]byte(nil), payload...) })
	tr.sample(time.Unix(1000, 0))
	s := tr.Snapshot()
	if s == nil || s.OnlineCount != 7 || s.ActivePairs != 3 || s.CountriesCount != 2 || s.P99MS != 3.2 {
		t.Fatalf("snapshot = %+v", s)
	}
	if len(s.ActiveCountries) != 2 || len(s.TopCountries) != 1 || s.TopCountries[0].Code != "KE" {
		t.Fatalf("snapshot countries = %+v", s)
	}
	if len(published) == 0 {
		t.Fatal("expected telemetry payload")
	}
}

func TestRunStops(t *testing.T) {
	tr := New(Sources{}, nil)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { tr.Run(ctx); close(done) }()
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("Run did not stop")
	}
}

func TestPublicSnapshotExcludesHostMetrics(t *testing.T) {
	b, err := json.Marshal(&Snapshot{OnlineCount: 1})
	if err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{"cpu_pct", "ram_mb", "temp_c"} {
		if strings.Contains(string(b), field) {
			t.Fatalf("snapshot leaked %s: %s", field, b)
		}
	}
}
