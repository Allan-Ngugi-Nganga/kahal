package telemetry

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestReadProcStat(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "stat")
	if err := os.WriteFile(p, []byte("cpu  100 0 100 800 0 0 0 0 0 0\ncpu0 1 2 3 4\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := readProcStat(p)
	if err != nil {
		t.Fatal(err)
	}
	if s.total != 1000 || s.idle != 800 {
		t.Fatalf("sample = %+v", s)
	}
}

func TestReadRAMMB(t *testing.T) {
	p := filepath.Join(t.TempDir(), "meminfo")
	_ = os.WriteFile(p, []byte("MemTotal:       14680064 kB\nMemAvailable:   10485760 kB\n"), 0o600)
	mb, ok := readRAMMB(p)
	if !ok || mb != 4096 {
		t.Fatalf("RAM = %v %v", mb, ok)
	}
}

func TestReadTempFallback(t *testing.T) {
	dir := t.TempDir()
	if _, ok := readTemp(dir); ok {
		t.Fatal("empty hwmon should fall back")
	}
	hw := filepath.Join(dir, "hwmon0")
	_ = os.MkdirAll(hw, 0o755)
	_ = os.WriteFile(filepath.Join(hw, "temp1_input"), []byte("42000\n"), 0o600)
	temp, ok := readTemp(dir)
	if !ok || temp != 42 {
		t.Fatalf("temp = %v %v", temp, ok)
	}
}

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
