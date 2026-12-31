package seo

import (
	"html"
	"html/template"
	"regexp"
	"strings"
)

// parsePost reads a small front-matter block and renders Markdown to HTML.
// Only the embedded, trusted blog directory is expected here, but the
// renderer still escapes raw HTML so a post cannot inject markup.
func parsePost(slug, src string) (BlogPost, bool) {
	src = strings.ReplaceAll(src, "\r\n", "\n")
	if !strings.HasPrefix(src, "---\n") {
		return BlogPost{}, false
	}
	rest := strings.TrimPrefix(src, "---\n")
	end := strings.Index(rest, "\n---")
	if end < 0 {
		return BlogPost{}, false
	}
	meta := rest[:end]
	body := strings.TrimPrefix(rest[end+4:], "\n")
	fields := map[string]string{}
	for _, line := range strings.Split(meta, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		k, v, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		fields[strings.ToLower(strings.TrimSpace(k))] = strings.TrimSpace(v)
	}
	title := fields["title"]
	date := fields["date"]
	desc := fields["description"]
	if title == "" || date == "" || desc == "" || slug == "" {
		return BlogPost{}, false
	}
	return BlogPost{
		Slug: slug, Title: title, Date: date, Description: desc,
		BodyHTML: template.HTML(renderMarkdown(body)),
	}, true
}

var (
	inlineCodeRe = regexp.MustCompile("`([^`]+)`")
	boldRe       = regexp.MustCompile(`\*\*([^*]+)\*\*`)
	italicRe     = regexp.MustCompile(`\*([^*]+)\*`)
	linkRe       = regexp.MustCompile(`\[([^\]]+)\]\(([^)\s]+)\)`)
)

func renderMarkdown(src string) string {
	lines := strings.Split(strings.ReplaceAll(src, "\r\n", "\n"), "\n")
	var b strings.Builder
	inList, listOrdered, inCode := false, false, false
	para := make([]string, 0, 4)

	flushPara := func() {
		if len(para) == 0 {
			return
		}
		b.WriteString("<p>" + renderInline(strings.Join(para, " ")) + "</p>\n")
		para = para[:0]
	}
	closeList := func() {
		if inList {
			if listOrdered {
				b.WriteString("</ol>\n")
			} else {
				b.WriteString("</ul>\n")
			}
			inList = false
		}
	}
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "```") {
			flushPara()
			closeList()
			if inCode {
				b.WriteString("</code></pre>\n")
				inCode = false
			} else {
				b.WriteString("<pre><code>")
				inCode = true
			}
			continue
		}
		if inCode {
			b.WriteString(html.EscapeString(line) + "\n")
			continue
		}
		if trimmed == "" {
			flushPara()
			closeList()
			continue
		}
		if strings.HasPrefix(trimmed, "### ") {
			flushPara()
			closeList()
			b.WriteString("<h3>" + renderInline(strings.TrimPrefix(trimmed, "### ")) + "</h3>\n")
			continue
		}
		if strings.HasPrefix(trimmed, "## ") {
			flushPara()
			closeList()
			b.WriteString("<h2>" + renderInline(strings.TrimPrefix(trimmed, "## ")) + "</h2>\n")
			continue
		}
		if strings.HasPrefix(trimmed, "# ") {
			flushPara()
			closeList()
			// The post title is the page's only h1, so a Markdown h1 becomes h2.
			b.WriteString("<h2>" + renderInline(strings.TrimPrefix(trimmed, "# ")) + "</h2>\n")
			continue
		}
		if strings.HasPrefix(trimmed, "- ") || strings.HasPrefix(trimmed, "* ") {
			flushPara()
			if !inList || listOrdered {
				closeList()
				b.WriteString("<ul>\n")
				inList, listOrdered = true, false
			}
			b.WriteString("<li>" + renderInline(strings.TrimSpace(trimmed[2:])) + "</li>\n")
			continue
		}
		if len(trimmed) > 3 && trimmed[0] >= '0' && trimmed[0] <= '9' && strings.Contains(trimmed, ". ") {
			flushPara()
			if !inList || !listOrdered {
				closeList()
				b.WriteString("<ol>\n")
				inList, listOrdered = true, true
			}
			_, item, _ := strings.Cut(trimmed, ". ")
			b.WriteString("<li>" + renderInline(item) + "</li>\n")
			continue
		}
		para = append(para, trimmed)
	}
	if inCode {
		b.WriteString("</code></pre>\n")
	}
	flushPara()
	closeList()
	return b.String()
}

func renderInline(s string) string {
	// Preserve inline code before processing other inline syntax.
	var codes []string
	s = inlineCodeRe.ReplaceAllStringFunc(s, func(m string) string {
		codes = append(codes, "<code>"+html.EscapeString(m[1:len(m)-1])+"</code>")
		return "\x00" + string(rune('a'+len(codes)-1)) + "\x00"
	})
	var links []string
	s = linkRe.ReplaceAllStringFunc(s, func(m string) string {
		sm := linkRe.FindStringSubmatch(m)
		href := sm[2]
		lhref := strings.ToLower(href)
		if !(strings.HasPrefix(lhref, "http://") || strings.HasPrefix(lhref, "https://") || strings.HasPrefix(lhref, "/") || strings.HasPrefix(lhref, "#") || strings.HasPrefix(lhref, "mailto:")) {
			href = "#"
		}
		links = append(links, `<a href="`+html.EscapeString(href)+`">`+html.EscapeString(sm[1])+`</a>`)
		return "\x01" + string(rune('a'+len(links)-1)) + "\x01"
	})
	s = html.EscapeString(s)
	s = boldRe.ReplaceAllString(s, "<strong>$1</strong>")
	s = italicRe.ReplaceAllString(s, "<em>$1</em>")
	for i, c := range codes {
		s = strings.ReplaceAll(s, "\x00"+string(rune('a'+i))+"\x00", c)
	}
	for i, l := range links {
		s = strings.ReplaceAll(s, "\x01"+string(rune('a'+i))+"\x01", l)
	}
	return s
}
