package stats

import (
	"context"
	"log"
	"math"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	dailyPrefix     = "kahal:stats:daily:"
	hourlyPrefix    = "kahal:stats:hourly:"
	countriesPrefix = "kahal:stats:countries:"
	visitorsPrefix  = "kahal:stats:visitors:"
	defaultInterval = 5 * time.Second
)

// EAT is fixed UTC+3; Kenya has no daylight saving.
var eat = time.FixedZone("EAT", 3*60*60)

// HourBucket is the per-hour EAT activity for queue starts and matches.
type HourBucket struct {
	QueueJoins  int64 `json:"queue_joins"`
	PairsFormed int64 `json:"pairs_formed"`
}

// DayStats is the aggregate snapshot for one UTC day.
type DayStats struct {
	Date                        string           `json:"date"`
	LandingViews                int64            `json:"landing_views"`
	QueueJoins                  int64            `json:"queue_joins"`
	QueueAbandons               int64            `json:"queue_abandons"`
	AvgWaitBeforeLeavingSeconds float64          `json:"avg_wait_before_leaving_seconds"`
	PairsFormed                 int64            `json:"pairs_formed"`
	MessagesRelayed             int64            `json:"messages_relayed"`
	ChatsOver1Min               int64            `json:"chats_over_1min"`
	PeakConcurrentUsers         int64            `json:"peak_concurrent_users"`
	CountriesSeen               int64            `json:"countries_seen"`
	UniqueVisitors              int64            `json:"unique_visitors"`
	QueueAbandonsCancelled      int64            `json:"queue_abandons_cancelled"`
	QueueAbandonsDisconnected   int64            `json:"queue_abandons_disconnected"`
	QueueAbandonsText           int64            `json:"queue_abandons_text"`
	QueueAbandonsVideo          int64            `json:"queue_abandons_video"`
	QueueAbandonsVoice          int64            `json:"queue_abandons_voice"`
	QueueWaitLt10s              int64            `json:"queue_abandon_wait_lt10s"`
	QueueWait10To30s            int64            `json:"queue_abandon_wait_10_30s"`
	QueueWait30To60s            int64            `json:"queue_abandon_wait_30_60s"`
	QueueWait60sPlus            int64            `json:"queue_abandon_wait_60s_plus"`
	LandingSources              map[string]int64 `json:"landing_sources,omitempty"`
}

// Report is the JSON returned by /admin/stats.
type Report struct {
	GeneratedAt string                           `json:"generated_at"`
	Today       DayStats                         `json:"today"`
	Yesterday   DayStats                         `json:"yesterday"`
	Last7Days   []DayStats                       `json:"last_7_days"`
	HourlyEAT   map[string]map[string]HourBucket `json:"hourly_eat"`
}

type dayDelta struct {
	inc       map[string]int64
	waitMS    int64
	countries map[string]struct{}
	visitors  map[string]struct{}
	peak      int64
}

type Store struct {
	backend  Backend
	interval time.Duration
	now      func() time.Time

	mu     sync.Mutex
	daily  map[string]*dayDelta
	hourly map[string]map[string]int64
}

// New returns a store connected lazily to Valkey at addr. An empty address
// disables stats without failing the server.
func New(addr string) *Store {
	addr = strings.TrimSpace(addr)
	if addr == "" {
		return nil
	}
	return newStore(newValkeyBackend(addr), time.Now)
}

func newStore(backend Backend, now func() time.Time) *Store {
	if now == nil {
		now = time.Now
	}
	return &Store{
		backend:  backend,
		interval: defaultInterval,
		now:      now,
		daily:    map[string]*dayDelta{},
		hourly:   map[string]map[string]int64{},
	}
}

func (s *Store) Run(ctx context.Context) {
	if s == nil {
		return
	}
	ticker := time.NewTicker(s.interval)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			fctx, cancel := context.WithTimeout(context.Background(), valkeyTimeout)
			if err := s.Flush(fctx); err != nil {
				log.Printf("kahal: stats flush: %v", err)
			}
			cancel()
		case <-ctx.Done():
			fctx, cancel := context.WithTimeout(context.Background(), valkeyTimeout)
			if err := s.Flush(fctx); err != nil {
				log.Printf("kahal: stats final flush: %v", err)
			}
			cancel()
			if c, ok := s.backend.(interface{ close() }); ok {
				c.close()
			}
			return
		}
	}
}

func (s *Store) dayLocked(t time.Time) *dayDelta {
	key := t.UTC().Format("2006-01-02")
	d := s.daily[key]
	if d == nil {
		d = &dayDelta{inc: map[string]int64{}, countries: map[string]struct{}{}, visitors: map[string]struct{}{}}
		s.daily[key] = d
	}
	return d
}

func (s *Store) inc(field string, n int64) {
	if s == nil || n == 0 {
		return
	}
	s.mu.Lock()
	s.dayLocked(s.now()).inc[field] += n
	s.mu.Unlock()
}

func (s *Store) hourInc(field string, n int64) {
	if s == nil || n == 0 {
		return
	}
	now := s.now().In(eat)
	date := now.Format("2006-01-02")
	hour := now.Format("15")
	s.mu.Lock()
	h := s.hourly[date]
	if h == nil {
		h = map[string]int64{}
		s.hourly[date] = h
	}
	h[hour+":"+field] += n
	s.mu.Unlock()
}

func (s *Store) LandingView() { s.inc("landing_views", 1) }

// SourceSeen records one landing view by coarse traffic source.
func (s *Store) SourceSeen(src string) {
	switch src {
	case "x", "tiktok", "instagram", "share", "search", "other", "direct":
		s.inc("source_"+src, 1)
	}
}

func (s *Store) QueueJoin() {
	s.inc("queue_joins", 1)
	s.hourInc("queue_joins", 1)
}

// UniqueVisitor adds one privacy-preserving daily visitor key to a
// HyperLogLog. The caller passes a RAM-only HMAC derived from the request
// address and user agent; no raw address or stable person ID is stored.
func (s *Store) UniqueVisitor(id string) {
	if s == nil || strings.TrimSpace(id) == "" {
		return
	}
	s.mu.Lock()
	d := s.dayLocked(s.now())
	if d.visitors == nil {
		d.visitors = map[string]struct{}{}
	}
	d.visitors[id] = struct{}{}
	s.mu.Unlock()
}

func (s *Store) QueueAbandon(wait time.Duration, reason, mode string) {
	if wait < 0 {
		wait = 0
	}
	if s == nil {
		return
	}
	s.mu.Lock()
	d := s.dayLocked(s.now())
	d.inc["queue_abandons"]++
	d.waitMS += wait.Milliseconds()
	switch reason {
	case "cancelled":
		d.inc["queue_abandons_cancelled"]++
	case "disconnected":
		d.inc["queue_abandons_disconnected"]++
	}
	switch mode {
	case "text", "video", "voice":
		d.inc["queue_abandons_"+mode]++
	}
	switch {
	case wait < 10*time.Second:
		d.inc["queue_abandon_wait_lt10s"]++
	case wait < 30*time.Second:
		d.inc["queue_abandon_wait_10_30s"]++
	case wait < 60*time.Second:
		d.inc["queue_abandon_wait_30_60s"]++
	default:
		d.inc["queue_abandon_wait_60s_plus"]++
	}
	s.mu.Unlock()
}

func (s *Store) PairFormed() {
	s.inc("pairs_formed", 1)
	s.hourInc("pairs_formed", 1)
}

func (s *Store) MessageRelayed() { s.inc("messages_relayed", 1) }

func (s *Store) ChatEnded(duration time.Duration) {
	if duration >= time.Minute {
		s.inc("chats_over_1min", 1)
	}
}

func (s *Store) CountrySeen(code string) {
	if s == nil {
		return
	}
	code = strings.ToUpper(strings.TrimSpace(code))
	if len(code) != 2 || code[0] < 'A' || code[0] > 'Z' || code[1] < 'A' || code[1] > 'Z' || code == "XX" {
		return
	}
	s.mu.Lock()
	d := s.dayLocked(s.now())
	d.countries[code] = struct{}{}
	s.mu.Unlock()
}

func (s *Store) ObserveOnline(n int) {
	if s == nil || n <= 0 {
		return
	}
	s.mu.Lock()
	d := s.dayLocked(s.now())
	if int64(n) > d.peak {
		d.peak = int64(n)
	}
	s.mu.Unlock()
}

// Flush moves the in-memory deltas to Valkey. The network calls happen
// outside the mutex, so the hot path only ever touches memory. Successful
// writes are removed from the outgoing batch; whatever remains on an error is
// merged back into the live buffers, so a partial failure cannot lose or
// double-count counters. Concurrent increments for the same day are added.
func (s *Store) Flush(ctx context.Context) error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	daily, hourly := s.daily, s.hourly
	s.daily, s.hourly = map[string]*dayDelta{}, map[string]map[string]int64{}
	s.mu.Unlock()
	err := s.flush(ctx, daily, hourly)
	if err != nil {
		s.mu.Lock()
		mergeDaily(s.daily, daily)
		mergeHourly(s.hourly, hourly)
		s.mu.Unlock()
	}
	return err
}

func (s *Store) flush(ctx context.Context, daily map[string]*dayDelta, hourly map[string]map[string]int64) error {
	for date, d := range daily {
		key := dailyPrefix + date
		for field, n := range d.inc {
			if n == 0 {
				delete(d.inc, field)
				continue
			}
			if err := s.backend.HIncrBy(ctx, key, field, n); err != nil {
				return err
			}
			delete(d.inc, field)
		}
		if d.waitMS > 0 {
			if err := s.backend.HIncrBy(ctx, key, "queue_wait_ms_total", d.waitMS); err != nil {
				return err
			}
			d.waitMS = 0
		}
		if d.peak > 0 {
			if err := s.backend.HMax(ctx, key, "peak_concurrent_users", d.peak); err != nil {
				return err
			}
			d.peak = 0
		}
		if len(d.countries) > 0 {
			members := make([]string, 0, len(d.countries))
			for code := range d.countries {
				members = append(members, code)
			}
			if err := s.backend.SAdd(ctx, countriesPrefix+date, members); err != nil {
				return err
			}
			d.countries = map[string]struct{}{}
		}
		if len(d.visitors) > 0 {
			members := make([]string, 0, len(d.visitors))
			for id := range d.visitors {
				members = append(members, id)
			}
			if err := s.backend.PFAdd(ctx, visitorsPrefix+date, members); err != nil {
				return err
			}
			d.visitors = map[string]struct{}{}
		}
	}
	for date, h := range hourly {
		key := hourlyPrefix + date
		for field, n := range h {
			if n == 0 {
				delete(h, field)
				continue
			}
			if err := s.backend.HIncrBy(ctx, key, field, n); err != nil {
				return err
			}
			delete(h, field)
		}
	}
	return nil
}

func mergeDaily(dst, src map[string]*dayDelta) {
	for date, d := range src {
		if len(d.inc) == 0 && d.waitMS == 0 && d.peak == 0 && len(d.countries) == 0 && len(d.visitors) == 0 {
			continue
		}
		t := dst[date]
		if t == nil {
			t = &dayDelta{inc: map[string]int64{}, countries: map[string]struct{}{}, visitors: map[string]struct{}{}}
			dst[date] = t
		}
		for field, n := range d.inc {
			if n != 0 {
				t.inc[field] += n
			}
		}
		t.waitMS += d.waitMS
		if d.peak > t.peak {
			t.peak = d.peak
		}
		for code := range d.countries {
			t.countries[code] = struct{}{}
		}
		if t.visitors == nil {
			t.visitors = map[string]struct{}{}
		}
		for id := range d.visitors {
			t.visitors[id] = struct{}{}
		}
	}
}

func mergeHourly(dst, src map[string]map[string]int64) {
	for date, h := range src {
		if len(h) == 0 {
			continue
		}
		t := dst[date]
		if t == nil {
			t = map[string]int64{}
			dst[date] = t
		}
		for field, n := range h {
			if n != 0 {
				t[field] += n
			}
		}
	}
}

func (s *Store) Report(ctx context.Context, now time.Time) (Report, error) {
	return s.report(ctx, now, true)
}

// ReadOnlyReport reads Valkey without flushing pending in-memory counters.
// It is used by the `--stats` CLI flag so the command never writes.
func (s *Store) ReadOnlyReport(ctx context.Context, now time.Time) (Report, error) {
	return s.report(ctx, now, false)
}

func (s *Store) report(ctx context.Context, now time.Time, flush bool) (Report, error) {
	if s == nil {
		return Report{}, nil
	}
	if flush {
		if err := s.Flush(ctx); err != nil {
			return Report{}, err
		}
	}
	utcToday := now.UTC()
	yesterday := utcToday.AddDate(0, 0, -1)
	out := Report{
		GeneratedAt: now.UTC().Format(time.RFC3339),
		HourlyEAT:   map[string]map[string]HourBucket{},
	}
	load := func(d time.Time) (DayStats, error) {
		date := d.Format("2006-01-02")
		hash, err := s.backend.HGetAll(ctx, dailyPrefix+date)
		if err != nil {
			return DayStats{}, err
		}
		countries, err := s.backend.SCard(ctx, countriesPrefix+date)
		if err != nil {
			return DayStats{}, err
		}
		visitors, err := s.backend.PFCount(ctx, visitorsPrefix+date)
		if err != nil {
			return DayStats{}, err
		}
		return dayFromHash(date, hash, countries, visitors), nil
	}
	var err error
	out.Today, err = load(utcToday)
	if err != nil {
		return Report{}, err
	}
	out.Yesterday, err = load(yesterday)
	if err != nil {
		return Report{}, err
	}
	for i := 6; i >= 0; i-- {
		day, err := load(utcToday.AddDate(0, 0, -i))
		if err != nil {
			return Report{}, err
		}
		out.Last7Days = append(out.Last7Days, day)
	}
	eatToday := now.In(eat)
	for i := 6; i >= 0; i-- {
		date := eatToday.AddDate(0, 0, -i).Format("2006-01-02")
		hash, err := s.backend.HGetAll(ctx, hourlyPrefix+date)
		if err != nil {
			return Report{}, err
		}
		if len(hash) == 0 {
			continue
		}
		buckets := map[string]HourBucket{}
		for field, value := range hash {
			parts := strings.SplitN(field, ":", 2)
			if len(parts) != 2 {
				continue
			}
			n, _ := strconv.ParseInt(value, 10, 64)
			b := buckets[parts[0]]
			switch parts[1] {
			case "queue_joins":
				b.QueueJoins = n
			case "pairs_formed":
				b.PairsFormed = n
			default:
				continue
			}
			buckets[parts[0]] = b
		}
		if len(buckets) > 0 {
			out.HourlyEAT[date] = buckets
		}
	}
	return out, nil
}

func dayFromHash(date string, hash map[string]string, countries, visitors int64) DayStats {
	get := func(field string) int64 {
		n, _ := strconv.ParseInt(hash[field], 10, 64)
		return n
	}
	abandons := get("queue_abandons")
	avg := 0.0
	if abandons > 0 {
		avg = float64(get("queue_wait_ms_total")) / 1000 / float64(abandons)
		avg = math.Round(avg*10) / 10
	}
	sources := map[string]int64{}
	for k, v := range hash {
		if strings.HasPrefix(k, "source_") {
			if n, err := strconv.ParseInt(v, 10, 64); err == nil && n > 0 {
				sources[strings.TrimPrefix(k, "source_")] = n
			}
		}
	}
	st := DayStats{
		Date:                        date,
		LandingViews:                get("landing_views"),
		QueueJoins:                  get("queue_joins"),
		QueueAbandons:               abandons,
		AvgWaitBeforeLeavingSeconds: avg,
		PairsFormed:                 get("pairs_formed"),
		MessagesRelayed:             get("messages_relayed"),
		ChatsOver1Min:               get("chats_over_1min"),
		PeakConcurrentUsers:         get("peak_concurrent_users"),
		CountriesSeen:               countries,
		UniqueVisitors:              visitors,
		QueueAbandonsCancelled:      get("queue_abandons_cancelled"),
		QueueAbandonsDisconnected:   get("queue_abandons_disconnected"),
		QueueAbandonsText:           get("queue_abandons_text"),
		QueueAbandonsVideo:          get("queue_abandons_video"),
		QueueAbandonsVoice:          get("queue_abandons_voice"),
		QueueWaitLt10s:              get("queue_abandon_wait_lt10s"),
		QueueWait10To30s:            get("queue_abandon_wait_10_30s"),
		QueueWait30To60s:            get("queue_abandon_wait_30_60s"),
		QueueWait60sPlus:            get("queue_abandon_wait_60s_plus"),
	}
	if len(sources) > 0 {
		st.LandingSources = sources
	}
	return st
}
