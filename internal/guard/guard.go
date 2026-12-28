// Package guard owns the privacy boundary and abuse controls: Turnstile
// verification, country-only geo, HMAC session keys, slow-mode rate limits,
// content sanitization, profanity matching and community shadow-mutes.
package guard

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode"
)

type Config struct {
	TurnstileSecret string
	TurnstileBypass bool
	TrustedCIDRs    []string
}

type Guard struct {
	cfg     Config
	salt    [32]byte
	trusted []*net.IPNet
	limiter *RateLimiter
	aho     *Aho
	client  *http.Client

	rateMu sync.Mutex
	recent []time.Time

	mu     sync.Mutex
	owners map[uint64]string
	flags  map[uint64]map[string]struct{}
	muted  map[string]time.Time
}

var (
	ErrEmpty     = errors.New("empty message")
	ErrTooLong   = errors.New("message exceeds 280 runes")
	ErrLink      = errors.New("links and domains are not allowed")
	ErrProfanity = errors.New("message contains blocked language")
	ErrBlocked   = errors.New("message blocked")
)

var defaultBlocked = []string{
	"fuck", "shit", "bitch", "asshole", "bastard", "cunt", "dick", "whore",
	"slut", "nigger", "nigga", "faggot", "retard", "tranny", "kike", "spic",
	"chink", "gook", "wetback", "coon", "twat", "wanker", "prick",
}

func New(cfg Config) (*Guard, error) {
	g := &Guard{
		cfg:     cfg,
		limiter: NewRateLimiter(),
		aho:     NewAho(defaultBlocked),
		client:  &http.Client{Timeout: 5 * time.Second},
		owners:  map[uint64]string{},
		flags:   map[uint64]map[string]struct{}{},
		muted:   map[string]time.Time{},
	}
	if _, err := rand.Read(g.salt[:]); err != nil {
		return nil, err
	}
	for _, c := range cfg.TrustedCIDRs {
		c = strings.TrimSpace(c)
		if c == "" {
			continue
		}
		_, ipnet, err := net.ParseCIDR(c)
		if err != nil {
			return nil, fmt.Errorf("guard: bad trusted proxy CIDR %q: %w", c, err)
		}
		g.trusted = append(g.trusted, ipnet)
	}
	return g, nil
}

func (g *Guard) isTrusted(ip net.IP) bool {
	if ip == nil {
		return false
	}
	for _, n := range g.trusted {
		if n.Contains(ip) {
			return true
		}
	}
	return false
}

func parseIP(addr string) net.IP {
	addr = strings.TrimSpace(addr)
	if host, _, err := net.SplitHostPort(addr); err == nil {
		addr = host
	}
	return net.ParseIP(strings.Trim(addr, "[]"))
}

// Key derives the RAM-only session key HMAC-SHA256(bootSalt, clientIP).
func (g *Guard) Key(clientIP string) string {
	mac := hmac.New(sha256.New, g.salt[:])
	mac.Write([]byte(clientIP))
	return hex.EncodeToString(mac.Sum(nil))
}

// Identity returns an opaque per-boot session key and a country code. The
// country is trusted only when the immediate peer is in TrustedCIDRs; no raw
// IP is stored or logged.
func (g *Guard) Identity(remoteAddr string, headers http.Header) (sessionKey, country string) {
	ip := parseIP(remoteAddr)
	clientIP := ""
	if ip != nil {
		clientIP = ip.String()
	}
	country = "XX"
	if g.isTrusted(ip) {
		if xff := headers.Get("X-Forwarded-For"); xff != "" {
			first := strings.TrimSpace(strings.Split(xff, ",")[0])
			if parsed := parseIP(first); parsed != nil {
				clientIP = parsed.String()
			}
		}
		cc := strings.ToUpper(strings.TrimSpace(headers.Get("CF-IPCountry")))
		if validCountry(cc) {
			country = cc
		}
	}
	if clientIP == "" {
		clientIP = "unknown"
	}
	return g.Key(clientIP), country
}

func validCountry(c string) bool {
	if len(c) != 2 {
		return false
	}
	for i := 0; i < 2; i++ {
		if c[i] < 'A' || c[i] > 'Z' {
			return false
		}
	}
	return true
}

// VerifyTurnstile verifies a token when configured. Bypass is for local dev.
func (g *Guard) VerifyTurnstile(ctx context.Context, token string) error {
	if g.cfg.TurnstileBypass || strings.TrimSpace(g.cfg.TurnstileSecret) == "" {
		return nil
	}
	if strings.TrimSpace(token) == "" {
		return errors.New("turnstile token required")
	}
	form := url.Values{}
	form.Set("secret", g.cfg.TurnstileSecret)
	form.Set("response", token)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		"https://challenges.cloudflare.com/turnstile/v0/siteverify", strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := g.client.Do(req)
	if err != nil {
		return fmt.Errorf("turnstile verification failed: %w", err)
	}
	defer resp.Body.Close()
	var result struct {
		Success    bool     `json:"success"`
		ErrorCodes []string `json:"error-codes"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return fmt.Errorf("turnstile response: %w", err)
	}
	if !result.Success {
		return fmt.Errorf("turnstile rejected the token")
	}
	return nil
}

var domainPattern = regexp.MustCompile(`(?i)\b[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?(?:\.[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?)*\.[a-z]{2,}\b`)

// Sanitize strips control characters, bidi overrides and zalgo combining
// runs, rejects links, domains and blocked language, and caps the result at
// 280 UTF-8 runes.
func (g *Guard) Sanitize(raw string) (string, error) {
	var b strings.Builder
	combining := 0
	for _, r := range raw {
		if r == '\n' || r == '\t' || r == '\r' {
			b.WriteByte(' ')
			combining = 0
			continue
		}
		if unicode.IsControl(r) || isBidiControl(r) {
			continue
		}
		if unicode.Is(unicode.Mn, r) || unicode.Is(unicode.Me, r) {
			combining++
			if combining > 2 {
				continue
			}
		} else {
			combining = 0
		}
		b.WriteRune(r)
	}
	out := strings.Join(strings.Fields(b.String()), " ")
	if out == "" {
		return "", ErrEmpty
	}
	if len([]rune(out)) > 280 {
		return "", ErrTooLong
	}
	lower := strings.ToLower(out)
	if strings.Contains(lower, "http://") || strings.Contains(lower, "https://") ||
		strings.Contains(lower, "www.") || domainPattern.MatchString(out) {
		return "", ErrLink
	}
	if g.aho.Match(out) {
		return "", ErrProfanity
	}
	return out, nil
}

func isBidiControl(r rune) bool {
	switch r {
	case 0x202A, 0x202B, 0x202C, 0x202D, 0x202E, 0x2066, 0x2067, 0x2068, 0x2069, 0x200E, 0x200F, 0x061C:
		return true
	}
	return false
}

// MsgPerSec is the trailing one-second accepted-message count.
func (g *Guard) MsgPerSec(now time.Time) float64 {
	cutoff := now.Add(-time.Second)
	g.rateMu.Lock()
	defer g.rateMu.Unlock()
	i := 0
	for i < len(g.recent) && g.recent[i].Before(cutoff) {
		i++
	}
	if i > 0 {
		g.recent = append(g.recent[:0], g.recent[i:]...)
	}
	return float64(len(g.recent))
}

// AllowMessage applies adaptive slow-mode to a session and records the rate.
func (g *Guard) AllowMessage(sessionKey string, now time.Time) bool {
	rate := g.MsgPerSec(now)
	if !g.limiter.Allow(sessionKey, now, rate) {
		return false
	}
	g.rateMu.Lock()
	g.recent = append(g.recent, now)
	g.rateMu.Unlock()
	return true
}

func (g *Guard) RecordMessage(id uint64, sessionKey string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if len(g.owners) > 50000 {
		g.owners = map[uint64]string{}
	}
	g.owners[id] = sessionKey
}

// Flag records a distinct-session report. Five reports shadow-mute the
// message's sender for ten minutes.
func (g *Guard) Flag(messageID uint64, reporterKey string, now time.Time) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	set := g.flags[messageID]
	if set == nil {
		set = map[string]struct{}{}
		g.flags[messageID] = set
	}
	set[reporterKey] = struct{}{}
	if len(set) < 5 {
		return false
	}
	owner := g.owners[messageID]
	if owner != "" {
		g.muted[owner] = now.Add(10 * time.Minute)
	}
	delete(g.flags, messageID)
	return owner != ""
}

func (g *Guard) IsMuted(sessionKey string, now time.Time) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	until, ok := g.muted[sessionKey]
	if !ok {
		return false
	}
	if now.After(until) {
		delete(g.muted, sessionKey)
		return false
	}
	return true
}
