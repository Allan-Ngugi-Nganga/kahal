package seo

import (
	"encoding/json"
	"encoding/xml"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
)

func newTestServer(t *testing.T) (*httptest.Server, *Renderer) {
	t.Helper()
	r, err := New("0.4.17")
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	mux := http.NewServeMux()
	r.RegisterRoutes(mux, nil)
	mux.HandleFunc("/", r.HomeHandler("en", nil))
	return httptest.NewServer(mux), r
}

func getBody(t *testing.T, url string) (*http.Response, string) {
	t.Helper()
	res, err := http.Get(url)
	if err != nil {
		t.Fatalf("GET %s: %v", url, err)
	}
	defer res.Body.Close()
	b, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatalf("read %s: %v", url, err)
	}
	return res, string(b)
}

var (
	h1Re      = regexp.MustCompile(`<h1(?:\s[^>]*)?>`)
	canonRe   = regexp.MustCompile(`<link rel="canonical" href="[^"]+"`)
	descRe    = regexp.MustCompile(`<meta name="description" content="([^"]+)"`)
	titleRe2  = regexp.MustCompile(`<title>([^<]+)</title>`)
	sitemapRe = regexp.MustCompile(`<loc>([^<]+)</loc>`)
)

func TestAllSEOPagesReturn200WithOneH1CanonicalAndDescription(t *testing.T) {
	srv, _ := newTestServer(t)
	defer srv.Close()
	routes := []string{
		"/", "/omegle-alternative", "/anonymous-chat", "/encrypted-chat",
		"/text-chat-with-strangers", "/voice-chat-with-strangers",
		"/es/", "/pt/", "/fr/", "/de/", "/ja/", "/ar/", "/zh/", "/blog",
	}
	for _, route := range routes {
		t.Run(route, func(t *testing.T) {
			res, body := getBody(t, srv.URL+route)
			if res.StatusCode != http.StatusOK {
				t.Fatalf("status = %d, want 200", res.StatusCode)
			}
			if got := len(h1Re.FindAllString(body, -1)); got != 1 {
				t.Fatalf("h1 count = %d, want 1", got)
			}
			if !canonRe.MatchString(body) {
				t.Fatal("missing canonical link")
			}
			m := descRe.FindStringSubmatch(body)
			if len(m) != 2 || strings.TrimSpace(m[1]) == "" {
				t.Fatal("missing or empty meta description")
			}
			if !titleRe2.MatchString(body) {
				t.Fatal("missing title")
			}
		})
	}
}

func TestHomepageSEOMarkup(t *testing.T) {
	srv, r := newTestServer(t)
	defer srv.Close()
	res, body := getBody(t, srv.URL+"/")
	if res.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", res.StatusCode)
	}
	if want := "Kahal · Talk to Strangers Online, No Signup, Encrypted"; !strings.Contains(body, "<title>"+want+"</title>") {
		t.Fatalf("missing exact title; got %q", titleRe2.FindString(body))
	}
	if !strings.Contains(body, `<h1 id="hero-title">`+"\n"+`<span class="hero-line" data-i18n="hero.talk">Talk to a</span>`+"\n"+`<span class="accent" data-i18n="hero.stranger">stranger</span>`) {
		// Formatting may change; verify the rendered visible words instead.
		if !strings.Contains(body, `>Talk to a</span>`) || !strings.Contains(body, `>stranger</span>`) {
			t.Fatal("homepage h1 is not crawlable text")
		}
	}
	if !strings.Contains(body, `id="faq"`) || !strings.Contains(body, "Is it an Omegle alternative?") {
		t.Fatal("FAQ section missing")
	}
	if !strings.Contains(body, "Frequently asked questions") {
		t.Fatal("FAQ heading missing")
	}
	if res.Header.Get("Content-Security-Policy") == "" || !strings.Contains(res.Header.Get("Content-Security-Policy"), "'sha256-") {
		t.Fatalf("homepage CSP missing JSON-LD hashes: %q", res.Header.Get("Content-Security-Policy"))
	}
	if len(r.posts) != 0 {
		t.Fatalf("blog seeded with %d posts, want 0", len(r.posts))
	}
	// Parse every JSON-LD block and check required types.
	re := regexp.MustCompile(`(?s)<script type="application/ld\+json">(.*?)</script>`)
	matches := re.FindAllStringSubmatch(body, -1)
	if len(matches) != 2 {
		t.Fatalf("JSON-LD blocks = %d, want 2", len(matches))
	}
	types := map[string]map[string]any{}
	for _, m := range matches {
		var obj map[string]any
		if err := json.Unmarshal([]byte(m[1]), &obj); err != nil {
			t.Fatalf("invalid JSON-LD: %v", err)
		}
		if typ, _ := obj["@type"].(string); typ != "" {
			types[typ] = obj
		}
	}
	faq, ok := types["FAQPage"]
	if !ok {
		t.Fatal("FAQPage JSON-LD missing")
	}
	entities, _ := faq["mainEntity"].([]any)
	if len(entities) != 5 {
		t.Fatalf("FAQ entities = %d, want 5", len(entities))
	}
	app, ok := types["WebApplication"]
	if !ok {
		t.Fatal("WebApplication JSON-LD missing")
	}
	if app["applicationCategory"] != "SocialNetworkingApplication" || app["name"] != "Kahal" || app["url"] != "https://kahal.space/" {
		t.Fatalf("unexpected WebApplication JSON-LD: %#v", app)
	}
	offers, _ := app["offers"].(map[string]any)
	if offers == nil {
		t.Fatal("WebApplication offers missing")
	}
	switch p := offers["price"].(type) {
	case float64:
		if p != 0 {
			t.Fatalf("offers.price = %v, want 0", p)
		}
	case string:
		if p != "0" {
			t.Fatalf("offers.price = %q, want 0", p)
		}
	default:
		t.Fatalf("offers.price missing or unexpected: %#v", offers["price"])
	}
}

func TestLocalizedHomepagesHaveHreflangAndDirection(t *testing.T) {
	srv, _ := newTestServer(t)
	defer srv.Close()
	langs := []string{"es", "pt", "fr", "de", "ja", "ar", "zh"}
	for _, lang := range langs {
		t.Run(lang, func(t *testing.T) {
			res, body := getBody(t, srv.URL+"/"+lang+"/")
			if res.StatusCode != http.StatusOK {
				t.Fatalf("status = %d", res.StatusCode)
			}
			if !strings.Contains(body, `<html lang="`+lang+`"`) {
				t.Fatalf("missing html lang=%s", lang)
			}
			if lang == "ar" && !strings.Contains(body, `dir="rtl"`) {
				t.Fatal("Arabic page missing dir=rtl")
			}
			for _, l := range append(append([]string{}, homeLangs...), "x-default") {
				want := `hreflang="` + l + `"`
				if !strings.Contains(body, want) {
					t.Fatalf("missing %s alternate", want)
				}
			}
			if strings.Contains(body, `data-i18n="faq.q1">Is it free?</h3>`) {
				t.Fatal("FAQ question was not localized")
			}
			if !strings.Contains(body, `href="https://kahal.space/`+lang+`/" rel="canonical"`) &&
				!strings.Contains(body, `rel="canonical" href="https://kahal.space/`+lang+`/"`) {
				t.Fatalf("canonical missing for %s", lang)
			}
			if !strings.Contains(body, `<link rel="stylesheet" href="/static/content.css?v=0.4.17">`) {
				t.Fatal("content stylesheet missing")
			}
		})
	}
	// English homepage also needs the full alternate set.
	_, home := getBody(t, srv.URL+"/")
	for _, l := range append(append([]string{}, homeLangs...), "x-default") {
		if !strings.Contains(home, `hreflang="`+l+`"`) {
			t.Fatalf("English homepage missing hreflang=%s", l)
		}
	}
}

func TestLandingPagesCopyAndLinks(t *testing.T) {
	srv, r := newTestServer(t)
	defer srv.Close()
	slugs := []string{"omegle-alternative", "anonymous-chat", "encrypted-chat", "text-chat-with-strangers", "voice-chat-with-strangers"}
	titles := map[string]bool{}
	descs := map[string]bool{}
	for _, slug := range slugs {
		_, body := getBody(t, srv.URL+"/"+slug)
		m := titleRe2.FindStringSubmatch(body)
		if len(m) != 2 || titles[m[1]] {
			t.Fatalf("missing or duplicate title on %s", slug)
		}
		titles[m[1]] = true
		dm := descRe.FindStringSubmatch(body)
		if len(dm) != 2 || descs[dm[1]] {
			t.Fatalf("missing or duplicate description on %s", slug)
		}
		descs[dm[1]] = true
		if !strings.Contains(body, `class="cta-button" href="/"`) {
			t.Fatalf("%s missing Start chatting link to /", slug)
		}
		for _, other := range slugs {
			if other != slug && !strings.Contains(body, `href="/`+other+`"`) {
				t.Fatalf("%s missing internal link to %s", slug, other)
			}
		}
		var copyWords int
		for _, l := range r.landings {
			if l.Slug == slug {
				plain := regexp.MustCompile(`<[^>]+>`).ReplaceAllString(l.Body, " ")
				copyWords = len(strings.Fields(plain))
			}
		}
		if copyWords < 400 || copyWords > 700 {
			t.Fatalf("%s copy word count = %d, want 400-700", slug, copyWords)
		}
	}
}

func TestSitemapValidAndListsPagesAndLanguages(t *testing.T) {
	srv, _ := newTestServer(t)
	defer srv.Close()
	res, body := getBody(t, srv.URL+"/sitemap.xml")
	if res.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", res.StatusCode)
	}
	if ct := res.Header.Get("Content-Type"); !strings.HasPrefix(ct, "application/xml") {
		t.Fatalf("content-type = %q", ct)
	}
	var parsed struct {
		XMLName xml.Name `xml:"urlset"`
		URLs    []struct {
			Loc     string `xml:"loc"`
			LastMod string `xml:"lastmod"`
		} `xml:"url"`
	}
	if err := xml.Unmarshal([]byte(body), &parsed); err != nil {
		t.Fatalf("sitemap is not valid XML: %v", err)
	}
	if len(parsed.URLs) < 15 {
		t.Fatalf("sitemap has %d URLs, want at least 15", len(parsed.URLs))
	}
	seen := map[string]bool{}
	for _, u := range parsed.URLs {
		if u.Loc == "" || u.LastMod == "" {
			t.Fatalf("incomplete sitemap URL: %#v", u)
		}
		seen[u.Loc] = true
	}
	for _, want := range []string{
		"https://kahal.space/", "https://kahal.space/es/", "https://kahal.space/ar/",
		"https://kahal.space/zh/", "https://kahal.space/omegle-alternative",
		"https://kahal.space/anonymous-chat", "https://kahal.space/encrypted-chat",
		"https://kahal.space/text-chat-with-strangers", "https://kahal.space/voice-chat-with-strangers",
		"https://kahal.space/blog",
	} {
		if !seen[want] {
			t.Fatalf("sitemap missing %s", want)
		}
	}
}

func TestRobotsAndBlog(t *testing.T) {
	srv, _ := newTestServer(t)
	defer srv.Close()
	_, robots := getBody(t, srv.URL+"/robots.txt")
	if !strings.Contains(robots, "Sitemap: https://kahal.space/sitemap.xml") {
		t.Fatal("robots.txt missing Sitemap directive")
	}
	if !strings.Contains(strings.ToLower(robots), "content signal") {
		t.Fatal("robots.txt lost content-signal lines")
	}
	res, blog := getBody(t, srv.URL+"/blog")
	if res.StatusCode != http.StatusOK || !strings.Contains(blog, "No posts yet") {
		t.Fatalf("blog list empty-state missing (status %d)", res.StatusCode)
	}
	res2, _ := getBody(t, srv.URL+"/blog/nope")
	if res2.StatusCode != http.StatusNotFound {
		t.Fatalf("unknown blog post status = %d, want 404", res2.StatusCode)
	}
}

func TestMarkdownPostParsing(t *testing.T) {
	post, ok := parsePost("hello", "---\ntitle: Hello\ndate: 2026-12-31\ndescription: A note.\n---\n\n## Heading\n\nA **bold** [link](https://example.com) and `<script>`.\n\n- one\n- two\n")
	if !ok {
		t.Fatal("parsePost failed")
	}
	body := string(post.BodyHTML)
	for _, want := range []string{"<h2>Heading</h2>", "<strong>bold</strong>", `<a href="https://example.com">link</a>`, "<ul>", "<li>one</li>", "&lt;script&gt;"} {
		if !strings.Contains(body, want) {
			t.Fatalf("rendered post missing %q:\n%s", want, body)
		}
	}
	if strings.Contains(body, "<h1") || strings.Contains(body, "<script>") {
		t.Fatalf("rendered post contains unsafe or extra h1 markup:\n%s", body)
	}
	if _, ok := parsePost("bad", "no front matter"); ok {
		t.Fatal("parsePost accepted missing front matter")
	}
}
