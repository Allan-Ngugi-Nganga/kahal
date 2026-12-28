// Package telemetry samples Linux host counters and runtime stats once per
// second, stores the latest immutable snapshot and publishes a lightweight
// frame. No message content or client IP is ever included.
package telemetry

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

type TopCountry struct {
	Code    string  `json:"code"`
	GoodPct float64 `json:"good_pct"`
	Chats   int     `json:"chats"`
}

type Snapshot struct {
	TS              string       `json:"ts"`
	OnlineCount     int          `json:"online_count"`
	ActivePairs     int          `json:"active_pairs"`
	CountriesCount  int          `json:"countries_count"`
	ActiveCountries []string     `json:"active_countries"`
	TopCountries    []TopCountry `json:"top_countries"`
	CPUPct          float64      `json:"cpu_pct"`
	RAMMB           float64      `json:"ram_mb"`
	TempC           *float64     `json:"temp_c,omitempty"`
	P99MS           float64      `json:"p99_ms"`
}

type Sources struct {
	Online          func() int
	Pairs           func() int
	Countries       func() int
	ActiveCountries func() []string
	TopCountries    func() []TopCountry
	P99MS           func() float64
}

type Telemetry struct {
	sources Sources
	publish func(topic string, payload []byte)
	snap    atomic.Pointer[Snapshot]
	prevCPU cpuSample
	hasCPU  bool
}

func New(s Sources, publish func(topic string, payload []byte)) *Telemetry {
	t := &Telemetry{sources: s, publish: publish}
	t.snap.Store(&Snapshot{
		TS:              time.Now().UTC().Format(time.RFC3339),
		ActiveCountries: []string{},
		TopCountries:    []TopCountry{},
	})
	return t
}

func (t *Telemetry) Snapshot() *Snapshot { return t.snap.Load() }

func (t *Telemetry) Run(ctx context.Context) {
	t.sample(time.Now())
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			t.sample(now)
		}
	}
}

func (t *Telemetry) sample(now time.Time) {
	s := &Snapshot{
		TS:              now.UTC().Format(time.RFC3339),
		ActiveCountries: []string{},
		TopCountries:    []TopCountry{},
	}
	if t.sources.Online != nil {
		s.OnlineCount = t.sources.Online()
	}
	if t.sources.Pairs != nil {
		s.ActivePairs = t.sources.Pairs()
	}
	if t.sources.Countries != nil {
		s.CountriesCount = t.sources.Countries()
	}
	if t.sources.ActiveCountries != nil {
		if list := t.sources.ActiveCountries(); list != nil {
			s.ActiveCountries = list
		}
	}
	if t.sources.TopCountries != nil {
		if list := t.sources.TopCountries(); list != nil {
			s.TopCountries = list
		}
	}
	if t.sources.P99MS != nil {
		s.P99MS = t.sources.P99MS()
	}
	if cpu, ok := t.readCPU(); ok {
		s.CPUPct = cpu
	}
	if ram, ok := readRAMMB("/proc/meminfo"); ok {
		s.RAMMB = ram
	}
	if temp, ok := readTemp("/sys/class/hwmon"); ok {
		s.TempC = &temp
	}
	_ = runtime.NumGoroutine() // runtime stats are available for debugging builds
	t.snap.Store(s)
	if t.publish != nil {
		payload, err := json.Marshal(map[string]any{"type": "telemetry", "data": s})
		if err == nil {
			t.publish("telemetry", payload)
		}
	}
}

type cpuSample struct {
	total float64
	idle  float64
}

func (t *Telemetry) readCPU() (float64, bool) {
	sample, err := readProcStat("/proc/stat")
	if err != nil {
		return 0, false
	}
	if !t.hasCPU {
		t.prevCPU = sample
		t.hasCPU = true
		return 0, true
	}
	dt := sample.total - t.prevCPU.total
	di := sample.idle - t.prevCPU.idle
	t.prevCPU = sample
	if dt <= 0 {
		return 0, true
	}
	pct := (1 - di/dt) * 100
	if pct < 0 {
		pct = 0
	}
	if pct > 100 {
		pct = 100
	}
	return pct, true
}

func readProcStat(path string) (cpuSample, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return cpuSample{}, err
	}
	for _, line := range strings.Split(string(data), "\n") {
		if strings.HasPrefix(line, "cpu ") {
			fields := strings.Fields(line)[1:]
			if len(fields) < 4 {
				return cpuSample{}, fmt.Errorf("short cpu line")
			}
			var total, idle float64
			for i, f := range fields {
				v, err := strconv.ParseFloat(f, 64)
				if err != nil {
					continue
				}
				total += v
				if i == 3 || i == 4 { // idle + iowait
					idle += v
				}
			}
			return cpuSample{total: total, idle: idle}, nil
		}
	}
	return cpuSample{}, fmt.Errorf("no cpu line")
}

func readRAMMB(path string) (float64, bool) {
	data, err := os.ReadFile(path)
	if err != nil {
		return 0, false
	}
	var total, avail float64
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		v, err := strconv.ParseFloat(fields[1], 64)
		if err != nil {
			continue
		}
		switch fields[0] {
		case "MemTotal:":
			total = v
		case "MemAvailable:":
			avail = v
		}
	}
	if total <= 0 {
		return 0, false
	}
	return (total - avail) / 1024, true
}

func readTemp(dir string) (float64, bool) {
	matches, _ := filepath.Glob(filepath.Join(dir, "hwmon*", "temp*_input"))
	for _, m := range matches {
		data, err := os.ReadFile(m)
		if err != nil {
			continue
		}
		v, err := strconv.ParseFloat(strings.TrimSpace(string(data)), 64)
		if err != nil {
			continue
		}
		c := v / 1000
		if c > 0 && c < 150 {
			return c, true
		}
	}
	return 0, false
}
