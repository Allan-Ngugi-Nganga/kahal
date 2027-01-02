// Command kahal is a zero-persistence, single-binary ephemeral 1-to-1 E2EE chat server.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"html/template"
	"log"
	"mime"
	"net"
	"net/http"
	"net/http/pprof"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/Allan-Ngugi-Nganga/kahal/internal/guard"
	"github.com/Allan-Ngugi-Nganga/kahal/internal/match"
	"github.com/Allan-Ngugi-Nganga/kahal/internal/seo"
	"github.com/Allan-Ngugi-Nganga/kahal/internal/stats"
	"github.com/Allan-Ngugi-Nganga/kahal/internal/telemetry"
	"github.com/Allan-Ngugi-Nganga/kahal/internal/ws"
	"github.com/Allan-Ngugi-Nganga/kahal/web"
)

var version = "0.4.61"

const repoURL = "https://github.com/Allan-Ngugi-Nganga/kahal"

type postmortemData struct {
	Reason      string
	Connections int
	ActivePairs int
	Messages    uint64
	P99MS       float64
	Uptime      string
	Countries   string
	SlowDrops   uint64
	Repo        string
}

type sponsorConfig struct {
	Name    string
	URL     string
	LogoURL string
}

type supportData struct {
	Sponsor sponsorConfig
}

func landingSource(r *http.Request) string {
	src := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("src")))
	if src == "" {
		src = strings.ToLower(strings.TrimSpace(r.URL.Query().Get("utm_source")))
	}
	switch src {
	case "x", "twitter":
		return "x"
	case "tiktok":
		return "tiktok"
	case "instagram", "ig":
		return "instagram"
	case "share", "search", "direct":
		return src
	case "":
	default:
		return "other"
	}
	ref := r.Referer()
	if ref == "" {
		return "direct"
	}
	u, err := url.Parse(ref)
	if err != nil {
		return "direct"
	}
	host := strings.TrimPrefix(strings.ToLower(u.Hostname()), "www.")
	switch {
	case host == "x.com" || host == "twitter.com" || host == "t.co":
		return "x"
	case strings.HasSuffix(host, "tiktok.com"):
		return "tiktok"
	case strings.HasSuffix(host, "instagram.com") || host == "ig.me":
		return "instagram"
	case strings.Contains(host, "google.") || strings.Contains(host, "bing.") || strings.Contains(host, "duckduckgo.") || strings.Contains(host, "yahoo."):
		return "search"
	case host != "" && !strings.HasSuffix(host, "kahal.space"):
		return "other"
	}
	return "direct"
}

func main() {
	addr := flag.String("addr", ":8080", "public HTTP/WebSocket listen address")
	adminAddr := flag.String("admin-addr", "127.0.0.1:6060", "loopback-only pprof/metrics address")
	shutdownRaw := flag.String("shutdown-at", os.Getenv("KAHAL_SHUTDOWN_AT"), "RFC3339 timestamp for the hard stop")
	workers := flag.Int("workers", runtime.GOMAXPROCS(0)*2, "epoll/read worker pool size")
	showVersion := flag.Bool("version", false, "print version")
	showStats := flag.Bool("stats", false, "print the daily aggregate stats report and exit (read-only)")
	flag.Parse()
	if *showVersion {
		fmt.Printf("kahal v%s\n", version)
		return
	}
	if *showStats {
		store := stats.New(os.Getenv("KAHAL_VALKEY_ADDR"))
		if store == nil {
			log.Fatal("kahal: --stats requires KAHAL_VALKEY_ADDR")
		}
		sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		report, err := store.ReadOnlyReport(sctx, time.Now())
		if err != nil {
			log.Fatalf("kahal: stats: %v", err)
		}
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(report)
		return
	}
	ws.ConfigureLimits()
	boot := time.Now().UTC()
	endsAt := boot.Add(48 * time.Hour)
	var shutdownAt time.Time
	if strings.TrimSpace(*shutdownRaw) != "" {
		t, err := time.Parse(time.RFC3339, strings.TrimSpace(*shutdownRaw))
		if err != nil {
			log.Fatalf("kahal: --shutdown-at must be RFC3339: %v", err)
		}
		shutdownAt = t.UTC()
		endsAt = shutdownAt
	}
	if err := validateLoopback(*adminAddr); err != nil {
		log.Fatalf("kahal: %v", err)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	trusted := splitCSV(os.Getenv("KAHAL_TRUSTED_CIDRS"))
	if len(trusted) == 0 {
		// Caddy/Cloudflare Tunnel sits on the compose network; loopback is
		// trusted for local development.
		trusted = []string{"127.0.0.1/32", "::1/128", "172.18.0.0/16", "172.17.0.0/16", "10.0.2.0/24"}
	}
	bypass, _ := strconv.ParseBool(os.Getenv("KAHAL_TURNSTILE_BYPASS"))
	g, err := guard.New(guard.Config{
		TurnstileSecret: os.Getenv("KAHAL_TURNSTILE_SECRET"),
		TurnstileBypass: bypass,
		TrustedCIDRs:    trusted,
	})
	if err != nil {
		log.Fatalf("kahal: guard: %v", err)
	}
	turnstileSiteKey := os.Getenv("KAHAL_TURNSTILE_SITE_KEY")
	videoOn := os.Getenv("KAHAL_VIDEO_ENABLED") != "0"
	videoTurn := newTurnClient(os.Getenv("KAHAL_TURN_KEY_ID"), os.Getenv("KAHAL_TURN_KEY_SECRET"))
	videoSched := newVideoSchedule(videoOn && videoTurn != nil)
	if videoOn && videoTurn == nil {
		log.Printf("kahal: video chat disabled: TURN key and secret are not configured")
	}

	mm := match.New()
	mm.SetVideoGate(func() bool { return videoSched.open(time.Now()) })
	go mm.RunCleanup(ctx)
	wsSrv := ws.NewServer(mm, g, *workers)
	wsSrv.SetAllowedOrigins(splitCSV(os.Getenv("KAHAL_ALLOWED_ORIGINS")))
	wsSrv.SetConnectionLimits(envInt("KAHAL_MAX_CONN", 5000), envInt("KAHAL_MAX_CONN_PER_IP", 8))
	statsStore := stats.New(os.Getenv("KAHAL_VALKEY_ADDR"))
	statsDone := make(chan struct{})
	if statsStore != nil {
		mm.SetStats(statsStore)
		go func() {
			defer close(statsDone)
			statsStore.Run(ctx)
		}()
		go func() {
			ticker := time.NewTicker(time.Second)
			defer ticker.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-ticker.C:
					statsStore.ObserveOnline(wsSrv.Connections())
				}
			}
		}()
	} else {
		close(statsDone)
	}
	go wsSrv.Run(ctx)

	tel := telemetry.New(telemetry.Sources{
		Online:          wsSrv.Connections,
		Pairs:           mm.ActivePairs,
		Countries:       mm.CountriesCount,
		ActiveCountries: mm.ActiveCountries,
		TopCountries: func() []telemetry.TopCountry {
			out := make([]telemetry.TopCountry, 0, 5)
			for _, t := range mm.TopCountries() {
				out = append(out, telemetry.TopCountry{Code: t.Code, GoodPct: t.GoodPct, Chats: t.Chats})
			}
			return out
		},
		P99MS: mm.P99MS,
	}, func(_ string, payload []byte) {
		wsSrv.BroadcastRaw(payload)
	})
	go tel.Run(ctx)

	pm, err := template.ParseFS(web.FS, "postmortem.html")
	if err != nil {
		log.Fatalf("kahal: postmortem template: %v", err)
	}
	supportTmpl, err := template.ParseFS(web.FS, "support.html")
	if err != nil {
		log.Fatalf("kahal: support template: %v", err)
	}
	supportPage := supportData{Sponsor: sponsorFromEnv()}
	var ended atomic.Bool
	var finalConnections atomic.Int64
	var finalPairs atomic.Int64

	seoRenderer, err := seo.New(version)
	if err != nil {
		log.Fatalf("kahal: seo: %v", err)
	}
	onLanding := func(r *http.Request) {
		if statsStore != nil {
			statsStore.LandingView()
			statsStore.SourceSeen(landingSource(r))
			_, cc := g.Identity(r.RemoteAddr, r.Header)
			statsStore.CountrySeen(cc)
			statsStore.UniqueVisitor(g.VisitorKey(r.RemoteAddr, r.Header))
		}
	}

	public := http.NewServeMux()
	seoRenderer.RegisterRoutes(public, onLanding)
	public.HandleFunc("/ws", func(w http.ResponseWriter, r *http.Request) {
		if ended.Load() {
			http.Error(w, "this test has ended", http.StatusServiceUnavailable)
			return
		}
		wsSrv.Upgrade(w, r)
	})
	public.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"status": "ok", "time": time.Now().UTC().Format(time.RFC3339)})
	})
	public.HandleFunc("/telemetry", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(tel.Snapshot())
	})
	public.HandleFunc("/config", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		cfg := map[string]any{
			"ends_at":            endsAt.Format(time.RFC3339),
			"turnstile_site_key": turnstileSiteKey,
			"repo":               repoURL,
			"version":            version,
		}
		_, videoWaiting := mm.Waiting()
		cfg["video"] = map[string]any{
			"enabled":   videoSched.enabled,
			"open":      videoSched.open(time.Now()),
			"opens_at":  videoSched.opensAt(),
			"closes_at": videoSched.closesAt(),
			"timezone":  "EAT",
			"waiting":   videoWaiting,
		}
		if !shutdownAt.IsZero() {
			cfg["shutdown_at"] = shutdownAt.Format(time.RFC3339)
		}
		_ = json.NewEncoder(w).Encode(cfg)
	})
	public.HandleFunc("/turn", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		if videoTurn == nil || !videoSched.open(time.Now()) {
			w.WriteHeader(http.StatusForbidden)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": "video chat is closed"})
			return
		}
		ice, err := videoTurn.iceServers(r.Context())
		if err != nil {
			w.WriteHeader(http.StatusBadGateway)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": "video relay unavailable"})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"iceServers": ice})
	})
	public.HandleFunc("/static/style.css", asset("style.css", "text/css; charset=utf-8"))
	public.HandleFunc("/static/app.js", asset("app.js", "application/javascript; charset=utf-8"))
	public.HandleFunc("/static/invite.js", asset("static/invite.js", "application/javascript; charset=utf-8"))
	public.HandleFunc("/static/invite.css", asset("static/invite.css", "text/css; charset=utf-8"))
	public.HandleFunc("/static/voice.js", asset("static/voice.js", "application/javascript; charset=utf-8"))
	public.HandleFunc("/static/voice.css", asset("static/voice.css", "text/css; charset=utf-8"))
	public.HandleFunc("/static/turnstile.js", asset("static/turnstile.js", "application/javascript; charset=utf-8"))
	public.HandleFunc("/static/i18n.js", asset("static/i18n.js", "application/javascript; charset=utf-8"))
	public.HandleFunc("/static/earth.webp", asset("static/earth.webp", "image/webp"))
	public.HandleFunc("/static/inter.woff2", asset("static/inter.woff2", "font/woff2"))
	public.HandleFunc("/static/postmortem.css", asset("static/postmortem.css", "text/css; charset=utf-8"))
	public.HandleFunc("/static/og.jpg", asset("static/og.jpg", "image/jpeg"))
	public.HandleFunc("/static/mapmask.js", asset("static/mapmask.js", "application/javascript; charset=utf-8"))
	public.HandleFunc("/static/worldmap.js", asset("static/worldmap.js", "application/javascript; charset=utf-8"))
	public.HandleFunc("/static/chatui.js", asset("static/chatui.js", "application/javascript; charset=utf-8"))
	public.HandleFunc("/static/chatui.css", asset("static/chatui.css", "text/css; charset=utf-8"))
	public.HandleFunc("/static/video.js", asset("static/video.js", "application/javascript; charset=utf-8"))
	public.HandleFunc("/static/voicecall.js", asset("static/voicecall.js", "application/javascript; charset=utf-8"))
	public.HandleFunc("/static/stickers.js", asset("static/stickers.js", "application/javascript; charset=utf-8"))
	public.HandleFunc("/static/theme-init.js", asset("static/theme-init.js", "application/javascript; charset=utf-8"))
	public.HandleFunc("/static/theme.js", asset("static/theme.js", "application/javascript; charset=utf-8"))
	public.HandleFunc("/static/theme.css", asset("static/theme.css", "text/css; charset=utf-8"))
	public.HandleFunc("/static/voicecall.css", asset("static/voicecall.css", "text/css; charset=utf-8"))
	public.HandleFunc("/static/video.css", asset("static/video.css", "text/css; charset=utf-8"))
	public.HandleFunc("/static/sharepassport.js", asset("static/sharepassport.js", "application/javascript; charset=utf-8"))
	public.HandleFunc("/static/support.css", asset("static/support.css", "text/css; charset=utf-8"))
	public.HandleFunc("/static/support.js", asset("static/support.js", "application/javascript; charset=utf-8"))
	public.HandleFunc("/static/content.css", asset("static/content.css", "text/css; charset=utf-8"))
	public.HandleFunc("/static/stickers/", stickerAsset)
	public.HandleFunc("/static/sponsors/", sponsorAsset)
	public.HandleFunc("/support", serveSupport(supportTmpl, supportPage))
	public.HandleFunc("/static/favicon.ico", asset("static/favicon.ico", "image/x-icon"))
	public.HandleFunc("/static/favicon-16.png", asset("static/favicon-16.png", "image/png"))
	public.HandleFunc("/static/favicon-32.png", asset("static/favicon-32.png", "image/png"))
	public.HandleFunc("/static/favicon-48.png", asset("static/favicon-48.png", "image/png"))
	public.HandleFunc("/static/favicon.svg", asset("static/favicon.svg", "image/svg+xml"))
	public.HandleFunc("/static/favicon-16.svg", asset("static/favicon-16.svg", "image/svg+xml"))
	public.HandleFunc("/static/apple-touch-icon.png", asset("static/apple-touch-icon.png", "image/png"))
	public.HandleFunc("/static/icon-192.png", asset("static/icon-192.png", "image/png"))
	public.HandleFunc("/static/icon-512.png", asset("static/icon-512.png", "image/png"))
	public.HandleFunc("/static/manifest.webmanifest", asset("static/manifest.webmanifest", "application/manifest+json"))
	public.HandleFunc("/favicon.ico", asset("static/favicon.ico", "image/x-icon"))
	public.HandleFunc("/api/invite/", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", http.MethodGet)
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		token := strings.TrimPrefix(r.URL.Path, "/api/invite/")
		if token == "" || strings.Contains(token, "/") {
			http.NotFound(w, r)
			return
		}
		mode, public, name, waiting, ok := mm.InviteInfo(token)
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": "invite closed"})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"mode": mode, "public": public, "name": name, "waiting": waiting})
	})
	public.HandleFunc("/j/", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.NotFound(w, r)
			return
		}
		token := strings.TrimPrefix(r.URL.Path, "/j/")
		if len(token) < 16 || len(token) > 64 || strings.Contains(token, "/") {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("X-Robots-Tag", "noindex, nofollow")
		w.Header().Set("Referrer-Policy", "no-referrer")
		seoRenderer.HomeHandler("en", onLanding)(w, r)
	})
	public.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if ended.Load() {
			servePostmortem(w, pm, postmortemData{
				Reason:      "Kahal has reached the end of its 48-hour public test. The server is still here only to serve this summary.",
				Connections: int(finalConnections.Load()),
				ActivePairs: int(finalPairs.Load()),
				Messages:    mm.RelayedMessages(),
				P99MS:       mm.P99MS(),
				Uptime:      time.Since(boot).Round(time.Second).String(),
				Countries:   countriesString(mm.Countries()),
				SlowDrops:   wsSrv.SlowDrops(),
				Repo:        repoURL,
			})
			return
		}
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		seoRenderer.HomeHandler("en", onLanding)(w, r)
	})

	admin := http.NewServeMux()
	admin.HandleFunc("/debug/pprof/", pprof.Index)
	admin.HandleFunc("/debug/pprof/cmdline", pprof.Cmdline)
	admin.HandleFunc("/debug/pprof/profile", pprof.Profile)
	admin.HandleFunc("/debug/pprof/symbol", pprof.Symbol)
	admin.HandleFunc("/debug/pprof/trace", pprof.Trace)
	admin.HandleFunc("/metrics", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain; version=0.0.4")
		fmt.Fprintln(w, "# HELP kahal_up 1 while the server is running.")
		fmt.Fprintln(w, "# TYPE kahal_up gauge")
		fmt.Fprintln(w, "kahal_up 1")
		fmt.Fprintf(w, "kahal_build_info{version=%q} 1\n", version)
		fmt.Fprintf(w, "kahal_online %d\n", wsSrv.Connections())
		fmt.Fprintf(w, "kahal_active_pairs %d\n", mm.ActivePairs())
		fmt.Fprintf(w, "kahal_messages_relayed_total %d\n", mm.RelayedMessages())
		fmt.Fprintf(w, "kahal_pairs_formed_total %d\n", mm.PairsFormed())
		fmt.Fprintf(w, "kahal_p99_relay_ms %.3f\n", mm.P99MS())
		fmt.Fprintf(w, "kahal_slow_consumer_drops_total %d\n", wsSrv.SlowDrops())
		// Alias matching the name used in the earlier architecture brief.
		fmt.Fprintf(w, "slow_consumer_drops_total %d\n", wsSrv.SlowDrops())
	})
	admin.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok\n"))
	})
	var reporter statsReporter
	if statsStore != nil {
		reporter = statsStore
	}
	admin.HandleFunc("/admin/stats", adminStatsHandler(os.Getenv("KAHAL_ADMIN_TOKEN"), reporter))

	pubSrv := &http.Server{Addr: *addr, Handler: securityHeaders(public), ReadHeaderTimeout: 5 * time.Second}
	adminSrv := &http.Server{Addr: *adminAddr, Handler: securityHeaders(admin), ReadHeaderTimeout: 5 * time.Second}
	pubLn, err := net.Listen("tcp", *addr)
	if err != nil {
		log.Fatalf("kahal: listen %s: %v", *addr, err)
	}
	adminLn, err := net.Listen("tcp", *adminAddr)
	if err != nil {
		log.Fatalf("kahal: admin listen %s: %v", *adminAddr, err)
	}
	go func() {
		if err := pubSrv.Serve(pubLn); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Printf("kahal: public server: %v", err)
		}
	}()
	go func() {
		if err := adminSrv.Serve(adminLn); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Printf("kahal: admin server: %v", err)
		}
	}()
	log.Printf("kahal v%s listening on %s (admin %s, ends %s)", version, *addr, *adminAddr, endsAt.Format(time.RFC3339))

	if !shutdownAt.IsZero() {
		go func() {
			timer := time.NewTimer(time.Until(shutdownAt))
			defer timer.Stop()
			select {
			case <-timer.C:
				finalConnections.Store(int64(wsSrv.Connections()))
				finalPairs.Store(int64(mm.ActivePairs()))
				ended.Store(true)
				log.Printf("kahal: shutdown-at reached at %s", shutdownAt.Format(time.RFC3339))
				wsSrv.Shutdown("Kahal has reached the end of its 48-hour public test. Thank you for being here.")
			case <-ctx.Done():
				return
			}
		}()
	}

	<-ctx.Done()
	log.Printf("kahal: stopping")
	wsSrv.Close()
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_ = pubSrv.Shutdown(shutdownCtx)
	_ = adminSrv.Shutdown(shutdownCtx)
	select {
	case <-statsDone:
	case <-time.After(3 * time.Second):
	}
}

func asset(name, ctype string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		b, err := web.FS.ReadFile(name)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", ctype)
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		_, _ = w.Write(b)
	}
}

func sponsorFromEnv() sponsorConfig {
	name := strings.TrimSpace(os.Getenv("KAHAL_SPONSOR_NAME"))
	urlRaw := strings.TrimSpace(os.Getenv("KAHAL_SPONSOR_URL"))
	logo := strings.TrimSpace(os.Getenv("KAHAL_SPONSOR_LOGO"))
	if name == "" || urlRaw == "" || logo == "" {
		return sponsorConfig{}
	}
	u, err := url.Parse(urlRaw)
	if err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") {
		return sponsorConfig{}
	}
	logo = strings.TrimPrefix(logo, "web/static/sponsors/")
	logo = strings.TrimPrefix(logo, "/static/sponsors/")
	logo = strings.TrimPrefix(logo, "/")
	if logo == "" || logo == "." || logo == ".." || strings.ContainsAny(logo, `/\`) {
		return sponsorConfig{}
	}
	return sponsorConfig{Name: name, URL: u.String(), LogoURL: "/static/sponsors/" + url.PathEscape(logo)}
}

func serveSupport(tmpl *template.Template, data supportData) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var buf bytes.Buffer
		if err := tmpl.Execute(&buf, data); err != nil {
			http.Error(w, "support page unavailable", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache, must-revalidate")
		_, _ = w.Write(buf.Bytes())
	}
}

func stickerAsset(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimPrefix(r.URL.Path, "/static/stickers/")
	base := strings.TrimSuffix(name, ".svg")
	if !strings.HasSuffix(name, ".svg") || len(base) < 4 || len(base) > 8 {
		http.NotFound(w, r)
		return
	}
	for i := 0; i < len(base); i++ {
		c := base[i]
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			http.NotFound(w, r)
			return
		}
	}
	b, err := web.FS.ReadFile("static/stickers/" + name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "image/svg+xml")
	w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	_, _ = w.Write(b)
}

func sponsorAsset(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimPrefix(r.URL.Path, "/static/sponsors/")
	if name == "" || strings.ContainsAny(name, `/\`) || name == "." || name == ".." {
		http.NotFound(w, r)
		return
	}
	ext := strings.ToLower(filepath.Ext(name))
	switch ext {
	case ".png", ".jpg", ".jpeg", ".webp", ".svg":
	default:
		http.NotFound(w, r)
		return
	}
	b, err := web.FS.ReadFile("static/sponsors/" + name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	ctype := mime.TypeByExtension(ext)
	if ctype == "" {
		ctype = "application/octet-stream"
	}
	w.Header().Set("Content-Type", ctype)
	w.Header().Set("Cache-Control", "public, max-age=86400")
	_, _ = w.Write(b)
}

func servePostmortem(w http.ResponseWriter, tmpl *template.Template, data postmortemData) {
	var buf bytes.Buffer
	if err := tmpl.Execute(&buf, data); err != nil {
		http.Error(w, "post-mortem unavailable", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write(buf.Bytes())
}

func validateLoopback(addr string) error {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("invalid admin address %q: %w", addr, err)
	}
	if host == "localhost" || host == "127.0.0.1" || host == "::1" {
		return nil
	}
	return fmt.Errorf("admin address must stay loopback (127.0.0.1), got %q", host)
}

func splitCSV(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func envInt(name string, fallback int) int {
	v, err := strconv.Atoi(strings.TrimSpace(os.Getenv(name)))
	if err != nil || v <= 0 {
		return fallback
	}
	return v
}

func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", seo.BaseCSP)
		h.Set("Strict-Transport-Security", "max-age=31536000; includeSubDomains")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Permissions-Policy", "camera=(self), microphone=(self), geolocation=(), payment=()")
		h.Set("Cross-Origin-Opener-Policy", "same-origin")
		next.ServeHTTP(w, r)
	})
}

func countriesString(m map[string]int) string {
	if len(m) == 0 {
		return "none connected"
	}
	type kv struct {
		k string
		v int
	}
	var list []kv
	for k, v := range m {
		list = append(list, kv{k, v})
	}
	sort.Slice(list, func(i, j int) bool { return list[i].v > list[j].v })
	var parts []string
	for i, p := range list {
		if i >= 8 {
			break
		}
		parts = append(parts, fmt.Sprintf("%s %d", p.k, p.v))
	}
	return strings.Join(parts, ", ")
}
