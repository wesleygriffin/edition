package site_test

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os/exec"
	"strings"
	"testing"

	"golang.org/x/net/html"
)

// Exercise the shipped pages under a project prefix: a link that happens to
// work at localhost's root can strand a reader or agent on a project site.
func TestPublishedReadingAndInstallPaths(t *testing.T) {
	out := t.TempDir()
	cmd := exec.Command("go", "run", "./cmd/edition-site", "-out", out)
	cmd.Dir = ".."
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build the public site: %v\n%s", err, output)
	}
	mux := http.NewServeMux()
	mux.Handle("/edition/", http.StripPrefix("/edition/", http.FileServer(http.Dir(out))))
	server := httptest.NewServer(mux)
	defer server.Close()

	for _, page := range []string{"/edition/", "/edition/setup/"} {
		t.Run(page, func(t *testing.T) {
			res, err := http.Get(server.URL + page)
			if err != nil {
				t.Fatal(err)
			}
			defer res.Body.Close()
			rawBody, err := io.ReadAll(res.Body)
			if err != nil {
				t.Fatal(err)
			}
			bodyLower := strings.ToLower(string(rawBody))
			for _, banned := range []string{"attention firewall", "techmeme", "twitter", "threads", "honest", "leica-q3.webp", "login is off by default", "\u2014"} {
				if strings.Contains(bodyLower, banned) {
					t.Errorf("%s contains disallowed term %q", page, banned)
				}
			}

			doc, err := html.Parse(bytes.NewReader(rawBody))
			if err != nil {
				t.Fatal(err)
			}
			ids := map[string]bool{}
			links := map[string]bool{}
			var fragments []string
			h1 := 0
			for node := range doc.Descendants() {
				if node.Type != html.ElementNode {
					continue
				}
				if node.Data == "h1" {
					h1++
				}
				if node.Data == "script" {
					src := strings.TrimSpace(attr(node, "src"))
					if src == "" {
						t.Error("inline <script> is disallowed; progressive JS must live in a local relative file")
					}
					if strings.HasPrefix(src, "/") || strings.Contains(src, "://") {
						t.Errorf("script src %q must be a local relative URL", src)
					}
					if node.FirstChild != nil {
						t.Errorf("script %q must not have inline body content", src)
					}
				}
				if node.Data == "img" && attr(node, "alt") == "" {
					t.Errorf("image lacks an alternative: %s", attr(node, "src"))
				}
				if id := attr(node, "id"); id != "" {
					if ids[id] {
						t.Errorf("duplicate id %q", id)
					}
					ids[id] = true
				}
				for _, key := range []string{"href", "src"} {
					raw := attr(node, key)
					if raw == "" {
						continue
					}
					if strings.HasPrefix(strings.ToLower(strings.TrimSpace(raw)), "javascript:") {
						t.Errorf("disallowed javascript URL %q", raw)
						continue
					}
					u, err := res.Request.URL.Parse(raw)
					if err != nil {
						t.Fatalf("invalid URL %q: %v", raw, err)
					}
					if u.Host != res.Request.URL.Host {
						continue
					}
					if !strings.HasPrefix(u.Path, "/edition/") {
						t.Errorf("internal URL %q resolved outside /edition/: %s", raw, u.Path)
					}
					if u.Path == page && u.Fragment != "" {
						fragments = append(fragments, u.Fragment)
					}
					if node.Data == "a" {
						links[u.Path] = true
					}
					checkResource(t, u)
				}
			}
			if h1 != 1 {
				t.Errorf("expected one page title, got %d", h1)
			}
			for _, id := range fragments {
				if !ids[id] {
					t.Errorf("link to missing section #%s", id)
				}
			}
			want := []string{"/edition/llms.txt"}
			if page == "/edition/" {
				want = append(want, "/edition/setup/")
				for _, name := range []string{"front-page", "desktop", "reader-open", "custom-topics", "manage-feeds", "saved", "mobile"} {
					want = append(want, "/edition/media/edition-"+name+".png")
				}
			} else {
				want = append(want, "/edition/", "/edition/docs/setup.md")
			}
			for _, path := range want {
				if !links[path] {
					t.Errorf("no link to %s", path)
				}
			}
		})
	}
	t.Run("agent runbook", func(t *testing.T) {
		res, err := http.Get(server.URL + "/edition/llms.txt")
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		body, err := io.ReadAll(res.Body)
		if err != nil {
			t.Fatal(err)
		}
		text := string(body)
		for _, step := range []string{
			"git clone --branch openai https://github.com/wesleygriffin/edition.git",
			"127.0.0.1:${EDITION_PORT:-8080}:8080",
			"up -d --build",
			"/api/health",
			"/api/auth/status",
			"Create your account",
			"(docs/setup.md)",
		} {
			if !strings.Contains(text, step) {
				t.Errorf("published agent runbook missing %q", step)
			}
		}
		for _, stale := range []string{"with no login", "Login is off by default", "\u2014"} {
			if strings.Contains(text, stale) {
				t.Errorf("published agent runbook contains stale or disallowed text %q", stale)
			}
		}
	})
}

func attr(node *html.Node, key string) string {
	for _, a := range node.Attr {
		if a.Key == key {
			return a.Val
		}
	}
	return ""
}

func checkResource(t *testing.T, u *url.URL) {
	t.Helper()
	res, err := http.Head(u.String())
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Errorf("%s returned %s", u.RequestURI(), res.Status)
	}
	if strings.HasSuffix(u.Path, "/llms.txt") && !strings.HasPrefix(res.Header.Get("Content-Type"), "text/plain") {
		t.Errorf("%s is not a plain-text agent guide", u.Path)
	}
}
