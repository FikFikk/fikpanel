package mail

import (
	"strings"
	"sync"
	"testing"
)

func TestSanitizeBlocksXSSVectors(t *testing.T) {
	cases := []struct {
		name    string
		in      string
		mustNot []string
		must    []string
	}{
		{"script", `<p>hai</p><script>alert(1)</script>`, []string{"<script", "alert(1)"}, []string{"<p>hai</p>"}},
		{"event handler", `<img src="data:image/png;base64,iVBORw0KGgo=" onerror="alert(1)">`, []string{"onerror"}, nil},
		{"javascript href", `<a href="javascript:alert(1)">x</a>`, []string{"javascript:"}, nil},
		{"srcset bypass", `<img src="cid:a" srcset="https://evil.test/x.png 2x">`, []string{"evil.test"}, nil},
		{"background attr", `<table background="https://evil.test/bg.png"><tr><td>x</td></tr></table>`, []string{"evil.test"}, nil},
		{"css url", `<div style="background-image:url(https://evil.test/t.png);color:red">x</div>`, []string{"evil.test", "url("}, []string{"color"}},
		{"iframe", `<iframe src="https://evil.test"></iframe>`, []string{"<iframe"}, nil},
		{"form phishing", `<form action="https://evil.test"><input name="p"></form>`, []string{"<form", "<input"}, nil},
		{"meta refresh", `<meta http-equiv="refresh" content="0;url=https://evil.test">`, []string{"refresh"}, nil},
		{"base hijack", `<base href="https://evil.test/">`, []string{"<base"}, nil},
		{"svg script", `<svg><script>alert(1)</script></svg>`, []string{"<svg", "alert"}, nil},
		{"style tag", `<style>body{background:url(https://evil.test)}</style><p>x</p>`, []string{"evil.test"}, []string{"<p>x</p>"}},
		{"relative href", `<a href="/api/auth/logout">x</a>`, []string{"/api/auth"}, nil},
		{"svg data uri", `<img src="data:image/svg+xml;base64,PHN2Zz48L3N2Zz4=">`, []string{"svg+xml"}, nil},
		{"link aman", `<a href="https://example.test/a">x</a>`, nil, []string{`href="https://example.test/a"`, "noopener", "noreferrer"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			out, _ := SanitizeHTML(SanitizeInput{HTML: c.in})
			for _, bad := range c.mustNot {
				if strings.Contains(out, bad) {
					t.Fatalf("output masih memuat %q: %s", bad, out)
				}
			}
			for _, good := range c.must {
				if !strings.Contains(out, good) {
					t.Fatalf("output harus memuat %q: %s", good, out)
				}
			}
		})
	}
}

func TestSanitizeImages(t *testing.T) {
	inline := map[string]string{"logo@x": "data:image/png;base64,iVBORw0KGgo="}
	out, blocked := SanitizeHTML(SanitizeInput{HTML: `<img src="cid:logo@x"><img src="https://t.example/p.gif">`, Inline: inline})
	if !strings.Contains(out, "data:image/png;base64,") || strings.Contains(out, "t.example") || blocked != 1 {
		t.Fatalf("mode blok salah: blocked=%d out=%s", blocked, out)
	}
	proxy := func(raw string) string { return "/api/mail/img?u=signed" }
	out, blocked = SanitizeHTML(SanitizeInput{HTML: `<img src="//t.example/p.gif">`, Mode: ImagesProxy, Proxy: proxy})
	if !strings.Contains(out, `/api/mail/img?u=signed`) || blocked != 0 {
		t.Fatalf("mode proxy salah: blocked=%d out=%s", blocked, out)
	}
}

func TestSanitizeConcurrentSafe(t *testing.T) {
	var wg sync.WaitGroup
	for i := 0; i < 32; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if out, _ := SanitizeHTML(SanitizeInput{HTML: `<b onclick="x()">a</b>`}); strings.Contains(out, "onclick") {
				t.Errorf("race menghasilkan output tidak aman: %s", out)
			}
		}()
	}
	wg.Wait()
}
