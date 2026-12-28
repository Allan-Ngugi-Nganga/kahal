package web

import (
	"bytes"
	"compress/gzip"
	"testing"
)

func TestFrontendBudget(t *testing.T) {
	var total bytes.Buffer
	for _, name := range []string{"index.html", "style.css", "app.js"} {
		b, err := FS.ReadFile(name)
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		total.Write(b)
	}
	var gz bytes.Buffer
	w := gzip.NewWriter(&gz)
	if _, err := w.Write(total.Bytes()); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if gz.Len() >= 16*1024 {
		t.Fatalf("frontend gzip = %d bytes, budget is 16384", gz.Len())
	}
}

func TestPostmortemTemplateIsEmbedded(t *testing.T) {
	b, err := FS.ReadFile("postmortem.html")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(b, []byte("{{.Reason}}")) {
		t.Fatal("postmortem template placeholder missing")
	}
}
