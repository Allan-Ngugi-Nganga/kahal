// Package telemetry samples Linux host counters and runtime stats once per
// second, stores the latest immutable snapshot and publishes a lightweight
// frame. No message content or client IP is ever included.
package telemetry

import (
	"context"
	"encoding/json"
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
	t.snap.Store(s)
	if t.publish != nil {
		payload, err := json.Marshal(map[string]any{"type": "telemetry", "data": s})
		if err == nil {
			t.publish("telemetry", payload)
		}
	}
}
