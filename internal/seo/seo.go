// Package seo renders the crawlable landing pages, localized homepages, blog,
// sitemap and robots.txt. Content pages are server-rendered HTML with no new JS.
package seo

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"html"
	"html/template"
	"io/fs"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/Allan-Ngugi-Nganga/kahal/web"
)

const (
	BaseURL     = "https://kahal.space"
	staticDate  = "2026-12-30"
	homeLangAr  = "ar"
	homeLangKey = "meta.title"
	descKey     = "meta.description"
)

// BaseCSP is the strict policy used by every response.
const BaseCSP = "default-src 'none'; script-src 'self' https://challenges.cloudflare.com https://static.cloudflareinsights.com; frame-src https://challenges.cloudflare.com; connect-src 'self' https://challenges.cloudflare.com https://cloudflareinsights.com; style-src 'self'; img-src 'self' data: blob:; font-src 'self'; media-src 'self' blob:; manifest-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'"

var homeLangs = []string{"en", "es", "pt", "fr", "de", "ja", "ar", "zh"}

type landing struct {
	Slug        string `json:"slug"`
	Title       string `json:"title"`
	Description string `json:"description"`
	H1          string `json:"h1"`
	Body        string `json:"body"`
}

type BlogPost struct {
	Slug        string
	Title       string
	Date        string
	Description string
	BodyHTML    template.HTML
}

type Renderer struct {
	version       string
	index         string
	faq           string
	i18n          map[string]map[string]string
	landings      []landing
	landingBySlug map[string]landing
	landingTmpl   *template.Template
	blogListTmpl  *template.Template
	blogPostTmpl  *template.Template
	posts         []BlogPost
	postBySlug    map[string]BlogPost
}

// New loads embedded content once at startup.
func New(version string) (*Renderer, error) {
	index, err := fs.ReadFile(web.FS, "index.html")
	if err != nil {
		return nil, err
	}
	faq, err := fs.ReadFile(web.FS, "seo/faq.html")
	if err != nil {
		return nil, err
	}
	landingJSON, err := fs.ReadFile(web.FS, "seo/landings.json")
	if err != nil {
		return nil, err
	}
	var landings []landing
	if err := json.Unmarshal(landingJSON, &landings); err != nil {
		return nil, fmt.Errorf("seo landings: %w", err)
	}
	i18nData, err := fs.ReadFile(web.FS, "static/i18n.js")
	if err != nil {
		return nil, err
	}
	tmpl := func(name string) (*template.Template, error) {
		b, err := fs.ReadFile(web.FS, "seo/"+name)
		if err != nil {
			return nil, err
		}
		return template.New(name).Parse(string(b))
	}
	landingTmpl, err := tmpl("landing.html")
	if err != nil {
		return nil, err
	}
	blogListTmpl, err := tmpl("blog_list.html")
	if err != nil {
		return nil, err
	}
	blogPostTmpl, err := tmpl("blog_post.html")
	if err != nil {
		return nil, err
	}
	r := &Renderer{
		version:       version,
		index:         string(index),
		faq:           string(faq),
		i18n:          parseI18n(string(i18nData)),
		landings:      landings,
		landingBySlug: map[string]landing{},
		landingTmpl:   landingTmpl,
		blogListTmpl:  blogListTmpl,
		blogPostTmpl:  blogPostTmpl,
		postBySlug:    map[string]BlogPost{},
	}
	for _, l := range landings {
		r.landingBySlug[l.Slug] = l
	}
	if err := r.loadPosts(); err != nil {
		return nil, err
	}
	return r, nil
}

func (r *Renderer) loadPosts() error {
	files, err := fs.Glob(web.FS, "blog/*.md")
	if err != nil {
		return err
	}
	for _, file := range files {
		if strings.EqualFold(file, "blog/README.md") {
			continue
		}
		b, err := fs.ReadFile(web.FS, file)
		if err != nil {
			return err
		}
		p, ok := parsePost(strings.TrimSuffix(filepathBase(file), ".md"), string(b))
		if !ok {
			continue
		}
		r.posts = append(r.posts, p)
		r.postBySlug[p.Slug] = p
	}
	sort.SliceStable(r.posts, func(i, j int) bool {
		if r.posts[i].Date == r.posts[j].Date {
			return r.posts[i].Slug > r.posts[j].Slug
		}
		return r.posts[i].Date > r.posts[j].Date
	})
	return nil
}

func filepathBase(p string) string {
	if i := strings.LastIndexByte(p, '/'); i >= 0 {
		return p[i+1:]
	}
	return p
}

var langStart = regexp.MustCompile(`(?m)^  (en|es|pt|fr|de|ja|ar|zh): \{$`)
var kvPair = regexp.MustCompile(`("(?:[^"\\]|\\.)*")\s*:\s*("(?:[^"\\]|\\.)*")`)

func parseI18n(src string) map[string]map[string]string {
	out := map[string]map[string]string{}
	lines := strings.Split(src, "\n")
	current := ""
	for _, line := range lines {
		if m := langStart.FindStringSubmatch(line); len(m) == 2 {
			current = m[1]
			out[current] = map[string]string{}
			continue
		}
		if current != "" && strings.HasPrefix(line, "  }") {
			current = ""
			continue
		}
		if current == "" {
			continue
		}
		for _, m := range kvPair.FindAllStringSubmatch(line, -1) {
			k, err1 := strconv.Unquote(m[1])
			v, err2 := strconv.Unquote(m[2])
			if err1 == nil && err2 == nil {
				out[current][k] = v
			}
		}
	}
	return out
}

func (r *Renderer) tr(lang, key string) string {
	if v := r.i18n[lang][key]; v != "" {
		return v
	}
	if v := r.i18n["en"][key]; v != "" {
		return v
	}
	return ""
}

func HomeURL(lang string) string {
	if lang == "en" {
		return BaseURL + "/"
	}
	return BaseURL + "/" + lang + "/"
}

func homePath(lang string) string {
	if lang == "en" {
		return "/"
	}
	return "/" + lang + "/"
}

func (r *Renderer) faqPairs(lang string) [][2]string {
	pairs := make([][2]string, 0, 5)
	for i := 1; i <= 5; i++ {
		pairs = append(pairs, [2]string{r.tr(lang, fmt.Sprintf("faq.q%d", i)), r.tr(lang, fmt.Sprintf("faq.a%d", i))})
	}
	return pairs
}

func (r *Renderer) hreflangLinks(lang string) string {
	var b strings.Builder
	for _, l := range homeLangs {
		fmt.Fprintf(&b, `<link rel="alternate" hreflang="%s" href="%s">`+"\n", l, HomeURL(l))
	}
	fmt.Fprintf(&b, `<link rel="alternate" hreflang="x-default" href="%s">`+"\n", HomeURL("en"))
	_ = lang
	return b.String()
}

func (r *Renderer) HomeHTML(lang string) ([]byte, []string, error) {
	if _, ok := r.i18n[lang]; !ok {
		lang = "en"
	}
	title := r.tr(lang, homeLangKey)
	desc := r.tr(lang, descKey)
	canonical := HomeURL(lang)
	b := r.index
	htmlTag := `<html lang="en">`
	replacement := `<html lang="` + lang + `">`
	if lang == homeLangAr {
		replacement = `<html lang="ar" dir="rtl">`
	}
	b = strings.Replace(b, htmlTag, replacement, 1)
	b = titleRe.ReplaceAllString(b, "<title>"+html.EscapeString(title)+"</title>")
	b = replaceMeta(b, "description", "name", desc)
	b = replaceMeta(b, "og:title", "property", title)
	b = replaceMeta(b, "twitter:title", "name", title)
	b = replaceMeta(b, "og:description", "property", desc)
	b = replaceMeta(b, "twitter:description", "name", desc)
	b = replaceMeta(b, "og:url", "property", canonical)
	b = canonicalRe.ReplaceAllString(b, "${1}"+canonical+"${2}")

	// Wrap the first viewport so the FAQ can sit below the fold, and keep the
	// footer at the real end of the document after the FAQ.
	footerStart := strings.Index(b, `<footer class="landing-footer">`)
	footerEnd := strings.Index(b, "</footer>")
	footer := ""
	if footerStart >= 0 && footerEnd > footerStart {
		footerEnd += len("</footer>")
		footer = b[footerStart:footerEnd]
		b = b[:footerStart] + b[footerEnd:]
	}
	b = strings.Replace(b, `<section id="landing" class="landing">`+"\n", `<section id="landing" class="landing">`+"\n"+`<div class="landing-screen">`+"\n", 1)
	if footer != "" {
		b = strings.Replace(b, "</section>\n<section id=\"chat-view\"", "</div>\n"+r.faq+"\n"+footer+"\n</section>\n<section id=\"chat-view\"", 1)
	} else {
		b = strings.Replace(b, "</footer>\n</section>\n<section id=\"chat-view\"", "</footer>\n</div>\n"+r.faq+"\n</section>\n<section id=\"chat-view\"", 1)
	}
	b = r.localizeHTML(b, lang)

	var scripts []string
	pairs := r.faqPairs(lang)
	entities := make([]map[string]any, 0, len(pairs))
	for _, p := range pairs {
		entities = append(entities, map[string]any{
			"@type": "Question", "name": p[0],
			"acceptedAnswer": map[string]any{"@type": "Answer", "text": p[1]},
		})
	}
	faqLD, err := json.Marshal(map[string]any{
		"@context": "https://schema.org", "@type": "FAQPage", "mainEntity": entities,
	})
	if err != nil {
		return nil, nil, err
	}
	appLD, err := json.Marshal(map[string]any{
		"@context": "https://schema.org", "@type": "WebApplication", "name": "Kahal",
		"url": canonical, "description": desc,
		"applicationCategory": "SocialNetworkingApplication",
		"offers":              map[string]any{"@type": "Offer", "price": 0},
	})
	if err != nil {
		return nil, nil, err
	}
	scripts = append(scripts, string(faqLD), string(appLD))
	var head strings.Builder
	head.WriteString(r.hreflangLinks(lang))
	fmt.Fprintf(&head, `<link rel="stylesheet" href="/static/content.css?v=%s">`+"\n", r.version)
	for _, s := range scripts {
		head.WriteString(`<script type="application/ld+json">` + s + `</script>` + "\n")
	}
	b = strings.Replace(b, "</head>", head.String()+"</head>", 1)
	hashes := make([]string, 0, len(scripts))
	for _, s := range scripts {
		sum := sha256.Sum256([]byte(s))
		hashes = append(hashes, base64.StdEncoding.EncodeToString(sum[:]))
	}
	return []byte(b), hashes, nil
}

var (
	titleRe     = regexp.MustCompile(`(?s)<title>.*?</title>`)
	canonicalRe = regexp.MustCompile(`(<link rel="canonical" href=")[^"]*(")`)
)

func replaceMeta(doc, key, attr, value string) string {
	re := regexp.MustCompile(`(<meta\s+` + attr + `="` + regexp.QuoteMeta(key) + `"\s+content=")[^"]*(")`)
	return re.ReplaceAllString(doc, "${1}"+html.EscapeString(value)+"${2}")
}

var dataI18nRe = regexp.MustCompile(`(<[a-zA-Z][^>]*\bdata-i18n="([^"]+)"[^>]*>)([^<]*)(</[a-zA-Z][^>]*>)`)

func (r *Renderer) localizeHTML(doc, lang string) string {
	tr := r.i18n[lang]
	en := r.i18n["en"]
	doc = dataI18nRe.ReplaceAllStringFunc(doc, func(m string) string {
		sm := dataI18nRe.FindStringSubmatch(m)
		if len(sm) != 5 {
			return m
		}
		val := tr[sm[2]]
		if val == "" {
			val = en[sm[2]]
		}
		if val == "" {
			return m
		}
		return sm[1] + html.EscapeString(val) + sm[4]
	})
	for _, spec := range []struct{ dataAttr, targetAttr string }{
		{"data-i18n-aria", "aria-label"},
		{"data-i18n-title", "title"},
		{"data-i18n-placeholder", "placeholder"},
	} {
		tagRe := regexp.MustCompile(`<[a-zA-Z][^>]*\b` + spec.dataAttr + `="[^"]+"[^>]*>`)
		keyRe := regexp.MustCompile(`\b` + spec.dataAttr + `="([^"]+)"`)
		targetRe := regexp.MustCompile(`\b` + spec.targetAttr + `="[^"]*"`)
		doc = tagRe.ReplaceAllStringFunc(doc, func(tag string) string {
			km := keyRe.FindStringSubmatch(tag)
			if len(km) != 2 {
				return tag
			}
			val := tr[km[1]]
			if val == "" {
				val = en[km[1]]
			}
			if val == "" {
				return tag
			}
			if !targetRe.MatchString(tag) {
				return tag
			}
			return targetRe.ReplaceAllString(tag, spec.targetAttr+`="`+html.EscapeString(val)+`"`)
		})
	}
	return doc
}

// CSPWithHashes adds hashes for the inline JSON-LD scripts. JSON-LD is data,
// not executable JS, but hashes keep the strict CSP valid in browsers that
// enforce script-src on script elements.
func CSPWithHashes(hashes []string) string {
	if len(hashes) == 0 {
		return BaseCSP
	}
	old := "script-src 'self' https://challenges.cloudflare.com"
	replacement := old
	for _, h := range hashes {
		replacement += " 'sha256-" + h + "'"
	}
	return strings.Replace(BaseCSP, old, replacement, 1)
}

type landingView struct {
	Version     string
	Slug        string
	Title       string
	Description string
	H1          string
	Body        template.HTML
	Related     []landing
}

func (r *Renderer) landingHTML(slug string) ([]byte, error) {
	l, ok := r.landingBySlug[slug]
	if !ok {
		return nil, errors.New("unknown landing page")
	}
	related := make([]landing, 0, len(r.landings)-1)
	for _, item := range r.landings {
		if item.Slug != slug {
			related = append(related, item)
		}
	}
	var buf bytes.Buffer
	err := r.landingTmpl.Execute(&buf, landingView{
		Version: r.version, Slug: l.Slug, Title: l.Title, Description: l.Description,
		H1: l.H1, Body: template.HTML(l.Body), Related: related,
	})
	return buf.Bytes(), err
}

func (r *Renderer) LandingHandler(slug string, onLanding func(*http.Request)) http.HandlerFunc {
	return func(w http.ResponseWriter, req *http.Request) {
		body, err := r.landingHTML(slug)
		if err != nil {
			http.NotFound(w, req)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "public, max-age=300")
		_, _ = w.Write(body)
		if req.Method == http.MethodGet && onLanding != nil {
			onLanding(req)
		}
	}
}

func (r *Renderer) HomeHandler(lang string, onLanding func(*http.Request)) http.HandlerFunc {
	return func(w http.ResponseWriter, req *http.Request) {
		if lang != "en" && req.URL.Path != homePath(lang) {
			http.NotFound(w, req)
			return
		}
		body, hashes, err := r.HomeHTML(lang)
		if err != nil {
			http.Error(w, "not available", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache, must-revalidate")
		w.Header().Set("Content-Security-Policy", CSPWithHashes(hashes))
		_, _ = w.Write(body)
		if req.Method == http.MethodGet && onLanding != nil {
			onLanding(req)
		}
	}
}

func (r *Renderer) blogListHTML() ([]byte, error) {
	var buf bytes.Buffer
	err := r.blogListTmpl.Execute(&buf, map[string]any{
		"Version": r.version, "Posts": r.posts,
	})
	return buf.Bytes(), err
}

func (r *Renderer) blogPostHTML(p BlogPost) ([]byte, error) {
	var buf bytes.Buffer
	err := r.blogPostTmpl.Execute(&buf, map[string]any{
		"Version": r.version, "Slug": p.Slug, "Title": p.Title, "Date": p.Date,
		"Description": p.Description, "Body": p.BodyHTML,
	})
	return buf.Bytes(), err
}

func (r *Renderer) blogListHandler(w http.ResponseWriter, req *http.Request) {
	if req.URL.Path != "/blog" && req.URL.Path != "/blog/" {
		http.NotFound(w, req)
		return
	}
	if req.URL.Path == "/blog/" {
		http.Redirect(w, req, "/blog", http.StatusMovedPermanently)
		return
	}
	body, err := r.blogListHTML()
	if err != nil {
		http.Error(w, "not available", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "public, max-age=300")
	_, _ = w.Write(body)
}

func (r *Renderer) blogPostHandler(w http.ResponseWriter, req *http.Request) {
	slug := strings.TrimPrefix(req.URL.Path, "/blog/")
	if slug == "" || strings.Contains(slug, "/") {
		http.NotFound(w, req)
		return
	}
	p, ok := r.postBySlug[slug]
	if !ok {
		http.NotFound(w, req)
		return
	}
	body, err := r.blogPostHTML(p)
	if err != nil {
		http.Error(w, "not available", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "public, max-age=300")
	_, _ = w.Write(body)
}

type sitemapURL struct {
	XMLName xml.Name `xml:"url"`
	Loc     string   `xml:"loc"`
	LastMod string   `xml:"lastmod"`
}

type sitemapSet struct {
	XMLName xml.Name     `xml:"urlset"`
	XMLNS   string       `xml:"xmlns,attr"`
	URLs    []sitemapURL `xml:"url"`
}

func (r *Renderer) SitemapXML() ([]byte, error) {
	last := staticDate
	posts := r.posts
	urls := make([]sitemapURL, 0, len(homeLangs)+len(r.landings)+4+len(posts))
	for _, l := range homeLangs {
		urls = append(urls, sitemapURL{Loc: HomeURL(l), LastMod: last})
	}
	for _, l := range r.landings {
		urls = append(urls, sitemapURL{Loc: BaseURL + "/" + l.Slug, LastMod: last})
	}
	urls = append(urls,
		sitemapURL{Loc: BaseURL + "/support", LastMod: last},
		sitemapURL{Loc: BaseURL + "/blog", LastMod: last},
	)
	for _, p := range posts {
		urls = append(urls, sitemapURL{Loc: BaseURL + "/blog/" + p.Slug, LastMod: p.Date})
	}
	out, err := xml.MarshalIndent(sitemapSet{XMLNS: "http://www.sitemaps.org/schemas/sitemap/0.9", URLs: urls}, "", "  ")
	if err != nil {
		return nil, err
	}
	return append([]byte(xml.Header), out...), nil
}

func (r *Renderer) SitemapHandler() http.HandlerFunc {
	return func(w http.ResponseWriter, req *http.Request) {
		body, err := r.SitemapXML()
		if err != nil {
			http.Error(w, "not available", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/xml; charset=utf-8")
		w.Header().Set("Cache-Control", "public, max-age=3600")
		_, _ = w.Write(body)
	}
}

func (r *Renderer) RobotsHandler() http.HandlerFunc {
	return func(w http.ResponseWriter, req *http.Request) {
		body, err := fs.ReadFile(web.FS, "seo/robots.txt")
		if err != nil {
			http.NotFound(w, req)
			return
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("Cache-Control", "public, max-age=3600")
		_, _ = w.Write(body)
	}
}

// RegisterRoutes mounts the localized homepages, landing pages, blog, sitemap
// and robots. The caller registers "/" so it can preserve the postmortem mode.
func (r *Renderer) RegisterRoutes(mux *http.ServeMux, onLanding func(*http.Request)) {
	for _, l := range r.landings {
		mux.HandleFunc("/"+l.Slug, r.LandingHandler(l.Slug, onLanding))
	}
	for _, lang := range homeLangs {
		if lang == "en" {
			continue
		}
		l := lang
		mux.HandleFunc("/"+l+"/", r.HomeHandler(l, onLanding))
		mux.HandleFunc("/"+l, func(w http.ResponseWriter, req *http.Request) {
			http.Redirect(w, req, "/"+l+"/", http.StatusMovedPermanently)
		})
	}
	mux.HandleFunc("/blog", r.blogListHandler)
	mux.HandleFunc("/blog/", func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path == "/blog/" {
			r.blogListHandler(w, req)
			return
		}
		r.blogPostHandler(w, req)
	})
	mux.HandleFunc("/sitemap.xml", r.SitemapHandler())
	mux.HandleFunc("/robots.txt", r.RobotsHandler())
}
