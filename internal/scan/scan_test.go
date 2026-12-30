package scan

import (
	"context"
	"errors"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Keller-EC/Jextant/internal/fetch"
	"github.com/Keller-EC/Jextant/internal/joomla"
	"github.com/Keller-EC/Jextant/internal/model"
)

type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) Sleep(ctx context.Context, d time.Duration) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.mu.Unlock()
	return nil
}

type route struct {
	status      int
	contentType string
	location    string
	body        []byte
}

type testSite struct {
	srv   *httptest.Server
	mu    sync.Mutex
	paths []string
}

func newRouteSite(t *testing.T, routes map[string]route) *testSite {
	t.Helper()
	s := &testSite{}
	s.srv = newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		s.paths = append(s.paths, r.URL.Path)
		s.mu.Unlock()
		rt, ok := routes[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		if rt.contentType != "" {
			w.Header().Set("Content-Type", rt.contentType)
		}
		if rt.location != "" {
			w.Header().Set("Location", rt.location)
		}
		if rt.status != 0 {
			w.WriteHeader(rt.status)
		}
		if len(rt.body) > 0 {
			_, _ = w.Write(rt.body)
		}
	})
	return s
}

func newTestServer(t *testing.T, handler http.HandlerFunc) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("unexpected method %s for %s", r.Method, r.URL.Path)
		}
		handler(w, r)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func (s *testSite) Paths() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.paths...)
}

func fixture(t *testing.T, tag, rel string) []byte {
	t.Helper()
	path := filepath.Join("..", "..", "testdata", "joomla", tag, filepath.FromSlash(rel))
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read fixture %s/%s: %v", tag, rel, err)
	}
	return data
}

func xmlRoute(t *testing.T, tag, rel string) route {
	t.Helper()
	return route{status: 200, contentType: "application/xml", body: fixture(t, tag, rel)}
}

func htmlRoute(body string) route {
	return route{status: 200, contentType: "text/html; charset=utf-8", body: []byte(body)}
}

func statusRoute(status int) route {
	return route{status: status, contentType: "text/html; charset=utf-8", body: []byte("<html>blocked</html>")}
}

func testOptions() Options {
	return Options{
		Version: "v0.1.0",
		Fetch: fetch.Options{
			Rate:    100000,
			Timeout: 2 * time.Second,
			Clock:   &fakeClock{now: time.Unix(1700000000, 0)},
		},
	}
}

func requireOutcome(t *testing.T, report *model.Report, err error, status string, code int) *Error {
	t.Helper()
	if report == nil {
		t.Fatal("report is nil")
	}
	if report.Status != status {
		t.Errorf("report.Status = %q, want %q", report.Status, status)
	}
	if code == ExitOK {
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		return nil
	}
	if err == nil {
		t.Fatalf("error is nil, want exit code %d", code)
	}
	var exitErr *Error
	if !errors.As(err, &exitErr) {
		t.Fatalf("error %T = %v, want *scan.Error", err, err)
	}
	if exitErr.ExitCode() != code {
		t.Errorf("ExitCode() = %d, want %d", exitErr.ExitCode(), code)
	}
	return exitErr
}

func TestScanCoreFixtures(t *testing.T) {
	manifest := "/" + joomla.PathJoomlaManifest
	langMeta := "/" + joomla.PathLanguageMeta
	langLegacy := "/" + joomla.PathLanguageLegacy

	tests := []struct {
		name         string
		routes       map[string]route
		wantCode     int
		wantStatus   string
		wantSignals  []string
		wantVerStat  string
		wantRaw      string
		wantCands    []string
		wantReason   string
		wantEvidence []model.Evidence
		wantSoft     bool
		wantXMLBlock bool
	}{
		{
			name: "6.2.2 manifest only",
			routes: map[string]route{
				manifest: xmlRoute(t, "6.2.2", "administrator/manifests/files/joomla.xml"),
			},
			wantCode:    ExitOK,
			wantStatus:  model.StatusOK,
			wantSignals: []string{joomla.SignalJoomlaXML},
			wantVerStat: model.VersionExact,
			wantRaw:     "6.2.2",
			wantCands:   []string{"6.2.2"},
			wantEvidence: []model.Evidence{
				{Kind: "manifest", Path: joomla.PathJoomlaManifest, HTTPStatus: 200, Value: "6.2.2"},
			},
		},
		{
			name: "3.10.12 manifest and language",
			routes: map[string]route{
				manifest:   xmlRoute(t, "3.10.12", "administrator/manifests/files/joomla.xml"),
				langLegacy: xmlRoute(t, "3.10.12", "language/en-GB/en-GB.xml"),
			},
			wantCode:    ExitOK,
			wantStatus:  model.StatusOK,
			wantSignals: []string{joomla.SignalJoomlaXML, joomla.SignalLanguageFile},
			wantVerStat: model.VersionExact,
			wantRaw:     "3.10.12",
			wantCands:   []string{"3.10.12"},
			wantEvidence: []model.Evidence{
				{Kind: "manifest", Path: joomla.PathJoomlaManifest, HTTPStatus: 200, Value: "3.10.12"},
				{Kind: "language", Path: joomla.PathLanguageLegacy, HTTPStatus: 200, Value: "3.10.12"},
			},
		},
		{
			name: "manifest closed language 6.2.2",
			routes: map[string]route{
				manifest: statusRoute(403),
				langMeta: xmlRoute(t, "6.2.2", "language/en-GB/langmetadata.xml"),
			},
			wantCode:    ExitOK,
			wantStatus:  model.StatusOK,
			wantSignals: []string{joomla.SignalLanguageFile},
			wantVerStat: model.VersionExact,
			wantRaw:     "6.2.2",
			wantCands:   []string{"6.2.2"},
			wantEvidence: []model.Evidence{
				{Kind: "language", Path: joomla.PathLanguageMeta, HTTPStatus: 200, Value: "6.2.2"},
			},
		},
		{
			name: "manifest closed language 3.4.3 ambiguous",
			routes: map[string]route{
				manifest:   statusRoute(403),
				langLegacy: xmlRoute(t, "3.4.8", "language/en-GB/en-GB.xml"),
			},
			wantCode:    ExitOK,
			wantStatus:  model.StatusOK,
			wantSignals: []string{joomla.SignalLanguageFile},
			wantVerStat: model.VersionAmbiguous,
			wantRaw:     "3.4.3",
			wantCands:   []string{"3.4.4", "3.4.5", "3.4.6", "3.4.7", "3.4.8"},
			wantEvidence: []model.Evidence{
				{Kind: "language", Path: joomla.PathLanguageLegacy, HTTPStatus: 200, Value: "3.4.3"},
			},
		},
		{
			name: "5.4.12 and 5.4.10 conflict",
			routes: map[string]route{
				manifest: xmlRoute(t, "5.4.12", "administrator/manifests/files/joomla.xml"),
				langMeta: xmlRoute(t, "5.4.10", "language/en-GB/langmetadata.xml"),
			},
			wantCode:    ExitOK,
			wantStatus:  model.StatusOK,
			wantSignals: []string{joomla.SignalJoomlaXML, joomla.SignalLanguageFile},
			wantVerStat: model.VersionConflict,
			wantRaw:     "5.4.12",
			wantCands:   []string{"5.4.12", "5.4.10"},
			wantEvidence: []model.Evidence{
				{Kind: "manifest", Path: joomla.PathJoomlaManifest, HTTPStatus: 200, Value: "5.4.12"},
				{Kind: "language", Path: joomla.PathLanguageMeta, HTTPStatus: 200, Value: "5.4.10"},
			},
		},
		{
			name: "3.4.8 and 3.4.3 known lag",
			routes: map[string]route{
				manifest:   xmlRoute(t, "3.4.8", "administrator/manifests/files/joomla.xml"),
				langLegacy: xmlRoute(t, "3.4.8", "language/en-GB/en-GB.xml"),
			},
			wantCode:    ExitOK,
			wantStatus:  model.StatusOK,
			wantSignals: []string{joomla.SignalJoomlaXML, joomla.SignalLanguageFile},
			wantVerStat: model.VersionExact,
			wantRaw:     "3.4.8",
			wantCands:   []string{"3.4.8"},
			wantEvidence: []model.Evidence{
				{Kind: "manifest", Path: joomla.PathJoomlaManifest, HTTPStatus: 200, Value: "3.4.8"},
				{Kind: "language", Path: joomla.PathLanguageLegacy, HTTPStatus: 200, Value: "3.4.3"},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			site := newRouteSite(t, tt.routes)
			report, err := Run(context.Background(), site.srv.URL, testOptions())
			_ = requireOutcome(t, report, err, tt.wantStatus, tt.wantCode)

			if !report.Joomla.Detected {
				t.Error("Joomla.Detected = false, want true")
			}
			if !slices.Equal(report.Joomla.Signals, tt.wantSignals) {
				t.Errorf("Signals = %v, want %v", report.Joomla.Signals, tt.wantSignals)
			}
			v := report.Joomla.Version
			if v.Status != tt.wantVerStat || v.Raw != tt.wantRaw || v.Reason != tt.wantReason {
				t.Errorf("Version = %+v, want status=%q raw=%q reason=%q", v, tt.wantVerStat, tt.wantRaw, tt.wantReason)
			}
			if !slices.Equal(v.Candidates, tt.wantCands) {
				t.Errorf("Candidates = %v, want %v", v.Candidates, tt.wantCands)
			}
			if !slices.Equal(v.Evidence, tt.wantEvidence) {
				t.Errorf("Evidence = %+v, want %+v", v.Evidence, tt.wantEvidence)
			}
			if report.Coverage.Soft404 != tt.wantSoft || report.Coverage.XMLBlocked != tt.wantXMLBlock {
				t.Errorf("Coverage = %+v", report.Coverage)
			}
			if report.Target.BaseURL != site.srv.URL+"/" {
				t.Errorf("Target.BaseURL = %q, want %q", report.Target.BaseURL, site.srv.URL+"/")
			}
			if report.Target.Input != site.srv.URL {
				t.Errorf("Target.Input = %q, want %q", report.Target.Input, site.srv.URL)
			}
			if report.Schema != model.SchemaVersion || report.Tool.Name != "jextant" || report.Tool.Version != "v0.1.0" {
				t.Errorf("report header = %+v", report)
			}
			if report.StartedAt.IsZero() || report.FinishedAt.IsZero() {
				t.Errorf("timestamps are zero: %+v", report)
			}
		})
	}
}

func TestScanDetectionCases(t *testing.T) {
	tests := []struct {
		name           string
		routes         map[string]route
		wantStatus     string
		wantCode       int
		wantDetected   bool
		wantSignals    []string
		wantVerStat    string
		wantReason     string
		wantSoft404    bool
		wantXMLBlocked bool
	}{
		{
			name: "generator only",
			routes: map[string]route{
				"/": htmlRoute(`<html><head><meta name="generator" content="Joomla! - Open Source Content Management"></head></html>`),
			},
			wantStatus:  model.StatusNotJoomla,
			wantCode:    ExitNotJoomla,
			wantSignals: []string{joomla.SignalGenerator},
			wantVerStat: model.VersionUnknown,
			wantReason:  model.ReasonNotFound,
		},
		{
			name: "generator and option",
			routes: map[string]route{
				"/": htmlRoute(`<meta name="generator" content="Joomla! 5"><a href="/index.php?option=com_content">Content</a>`),
			},
			wantStatus:   model.StatusOK,
			wantCode:     ExitOK,
			wantDetected: true,
			wantSignals:  []string{joomla.SignalGenerator, joomla.SignalOptionCom},
			wantVerStat:  model.VersionUnknown,
			wantReason:   model.ReasonNotFound,
		},
		{
			name: "article text",
			routes: map[string]route{
				"/": htmlRoute(`<html><body>Joomla com_content</body></html>`),
			},
			wantStatus:  model.StatusNotJoomla,
			wantCode:    ExitNotJoomla,
			wantSignals: []string{},
			wantVerStat: model.VersionUnknown,
			wantReason:  model.ReasonNotFound,
		},
		{
			name: "admin page has script options",
			routes: map[string]route{
				"/":               htmlRoute(`<html><body>Hello</body></html>`),
				"/administrator/": htmlRoute(`<script type="application/json" class="joomla-script-options">{}</script>`),
			},
			wantStatus:   model.StatusOK,
			wantCode:     ExitOK,
			wantDetected: true,
			wantSignals:  []string{joomla.SignalScriptOptions},
			wantVerStat:  model.VersionUnknown,
			wantReason:   model.ReasonNotFound,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			site := newRouteSite(t, tt.routes)
			report, err := Run(context.Background(), site.srv.URL, testOptions())
			_ = requireOutcome(t, report, err, tt.wantStatus, tt.wantCode)
			if report.Joomla.Detected != tt.wantDetected {
				t.Errorf("Detected = %v, want %v", report.Joomla.Detected, tt.wantDetected)
			}
			if !slices.Equal(report.Joomla.Signals, tt.wantSignals) {
				t.Errorf("Signals = %v, want %v", report.Joomla.Signals, tt.wantSignals)
			}
			if report.Joomla.Version.Status != tt.wantVerStat || report.Joomla.Version.Reason != tt.wantReason {
				t.Errorf("Version = %+v, want status=%q reason=%q", report.Joomla.Version, tt.wantVerStat, tt.wantReason)
			}
			if report.Coverage.Soft404 != tt.wantSoft404 || report.Coverage.XMLBlocked != tt.wantXMLBlocked {
				t.Errorf("Coverage = %+v", report.Coverage)
			}
		})
	}
}

func TestScanFindsInstallationDirectory(t *testing.T) {
	const (
		manifestPath = "/" + joomla.PathJoomlaManifest
		languagePath = "/" + joomla.PathLanguageMeta
	)
	page := func(root string) route {
		return htmlRoute(`<script type="application/json" class="joomla-script-options">{"system.paths":{"root":"` + root + `"}}</script>`)
	}
	redirect := func(to string) route { return route{status: http.StatusFound, location: to} }
	plain := htmlRoute("<html><body>Hello</body></html>")

	tests := []struct {
		name     string
		input    string
		install  string
		pages    map[string]route
		wantBase string
	}{
		{"redirect to a language", "/", "", map[string]route{"/": redirect("/en/"), "/en/": page("")}, "/"},
		{"redirect to a language without rewrite", "/", "", map[string]route{"/": redirect("/index.php/en/"), "/index.php/en/": page("")}, "/"},
		{"redirect to a language, page has no paths", "/", "", map[string]route{"/": redirect("/en/"), "/en/": plain}, "/"},
		{"redirect to a subdirectory", "/", "/joomla", map[string]route{"/": redirect("/joomla/"), "/joomla/": page("/joomla")}, "/joomla/"},
		{"redirect to a subdirectory, page has no paths", "/", "/joomla", map[string]route{"/": redirect("/joomla/"), "/joomla/": plain}, "/joomla/"},
		{"subdirectory without a slash", "/joomla", "/joomla", map[string]route{"/": plain, "/joomla": redirect("/joomla/"), "/joomla/": page("/joomla")}, "/joomla/"},
		{"subdirectory without a slash and a redirect", "/joomla", "/joomla", map[string]route{"/": plain, "/joomla": page("/joomla")}, "/joomla/"},
		{"link to an inner page", "/en/about", "", map[string]route{"/": page(""), "/en/about": page("")}, "/"},
		{"link to a page behind index.php", "/index.php/en/about?task=x", "", map[string]route{"/index.php/en/about": page("")}, "/"},
		{"link to the back end", "/joomla/administrator/index.php", "/joomla", map[string]route{"/joomla/": page("/joomla")}, "/joomla/"},
		{"site rewritten to the web root", "/", "/joomla", map[string]route{"/": page("/joomla")}, "/joomla/"},
		{"internal path of a reverse proxy", "/", "", map[string]route{"/": page("/internal")}, "/"},
		{"unrelated path in the page", "/joomla/", "/joomla", map[string]route{"/joomla/": page("/other")}, "/joomla/"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			routes := map[string]route{
				tt.install + manifestPath: xmlRoute(t, "6.2.2", "administrator/manifests/files/joomla.xml"),
				tt.install + languagePath: xmlRoute(t, "6.2.2", "language/en-GB/langmetadata.xml"),
			}
			maps.Copy(routes, tt.pages)
			site := newRouteSite(t, routes)

			report, err := Run(context.Background(), site.srv.URL+tt.input, testOptions())
			_ = requireOutcome(t, report, err, model.StatusOK, ExitOK)
			if want := site.srv.URL + tt.wantBase; report.Target.BaseURL != want {
				t.Errorf("BaseURL = %q, want %q", report.Target.BaseURL, want)
			}
			if v := report.Joomla.Version; v.Status != model.VersionExact || v.Raw != "6.2.2" {
				t.Errorf("Version = %+v, want exact 6.2.2", v)
			}
			seen := map[string]bool{}
			for _, path := range site.Paths() {
				if seen[path] {
					t.Errorf("%s was requested twice", path)
				}
				seen[path] = true
			}
		})
	}
}

func TestScanTrustsPagePathWhenXMLIsBlocked(t *testing.T) {
	srv := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, ".xml"):
			http.Error(w, "Forbidden", http.StatusForbidden)
		case r.URL.Path == "/":
			http.Redirect(w, r, "/en/", http.StatusFound)
		case r.URL.Path == "/en/":
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte(`<script type="application/json" class="joomla-script-options">{"system.paths":{"root":""}}</script>`))
		default:
			http.NotFound(w, r)
		}
	})
	report, err := Run(context.Background(), srv.URL, testOptions())
	_ = requireOutcome(t, report, err, model.StatusOK, ExitOK)
	if report.Target.BaseURL != srv.URL+"/" {
		t.Errorf("BaseURL = %q, want %q", report.Target.BaseURL, srv.URL+"/")
	}
	if v := report.Joomla.Version; v.Status != model.VersionUnknown || v.Reason != model.ReasonBlocked {
		t.Errorf("Version = %+v, want unknown/blocked", v)
	}
}

func TestScanHardenedXML(t *testing.T) {
	srv := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, ".xml") {
			http.Error(w, "Forbidden", http.StatusForbidden)
			return
		}
		if r.URL.Path == "/" {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte(`<script type="application/json" class="joomla-script-options">{}</script>`))
			return
		}
		http.NotFound(w, r)
	})
	report, err := Run(context.Background(), srv.URL, testOptions())
	_ = requireOutcome(t, report, err, model.StatusOK, ExitOK)
	if !report.Joomla.Detected {
		t.Error("Detected = false, want true")
	}
	if !slices.Equal(report.Joomla.Signals, []string{joomla.SignalScriptOptions}) {
		t.Errorf("Signals = %v", report.Joomla.Signals)
	}
	if report.Joomla.Version.Status != model.VersionUnknown || report.Joomla.Version.Reason != model.ReasonBlocked {
		t.Errorf("Version = %+v, want unknown/blocked", report.Joomla.Version)
	}
	if !report.Coverage.XMLBlocked {
		t.Error("Coverage.XMLBlocked = false, want true")
	}
	if report.Coverage.Soft404 {
		t.Error("Coverage.Soft404 = true, want false")
	}
}

func TestScanSoft404EveryPath(t *testing.T) {
	srv := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte("<html><body>Nothing here</body></html>"))
	})
	report, err := Run(context.Background(), srv.URL, testOptions())
	_ = requireOutcome(t, report, err, model.StatusNotJoomla, ExitNotJoomla)
	if report.Joomla.Detected {
		t.Error("Detected = true, want false")
	}
	if len(report.Joomla.Signals) != 0 {
		t.Errorf("Signals = %v, want empty", report.Joomla.Signals)
	}
	if !report.Coverage.Soft404 {
		t.Error("Coverage.Soft404 = false, want true")
	}
	if report.Joomla.Version.Status != model.VersionUnknown || report.Joomla.Version.Reason != model.ReasonInvalid {
		t.Errorf("Version = %+v, want unknown/invalid", report.Joomla.Version)
	}
}

func TestScanBlockedHomepage(t *testing.T) {
	site := newRouteSite(t, map[string]route{
		"/": statusRoute(403),
	})
	report, err := Run(context.Background(), site.srv.URL, testOptions())
	exitErr := requireOutcome(t, report, err, model.StatusBlocked, ExitError)
	if !strings.Contains(strings.ToLower(exitErr.Error()), "blocked") {
		t.Errorf("error = %q, want blocked message", exitErr)
	}
	if report.Joomla.Detected {
		t.Error("Detected = true, want false")
	}
	if got := site.Paths(); len(got) != 1 || got[0] != "/" {
		t.Errorf("requested paths = %v, want only /", got)
	}
}

func TestScanServerErrorOnHomepage(t *testing.T) {
	const (
		generator = `<meta name="generator" content="Joomla! - Open Source Content Management">`
		loginForm = `<form action="/index.php" method="post"><input type="hidden" name="option" value="com_users"></form>`
	)
	page := func(status int, body string) route {
		return route{status: status, contentType: "text/html; charset=utf-8", body: []byte(body)}
	}
	manifest := map[string]route{
		"/" + joomla.PathJoomlaManifest: xmlRoute(t, "6.2.2", "administrator/manifests/files/joomla.xml"),
	}

	tests := []struct {
		name        string
		home        route
		files       map[string]route
		wantStatus  string
		wantCode    int
		wantVersion string
		wantPaths   int
	}{
		{"offline mode", page(503, generator+loginForm), manifest, model.StatusOK, ExitOK, "6.2.2", 0},
		{"error page with a generator", page(500, generator), manifest, model.StatusOK, ExitOK, "6.2.2", 0},
		{"offline mode, files are closed", page(503, generator+loginForm), nil, model.StatusOK, ExitOK, "", 0},
		{"one weak signal and no files", page(500, generator), nil, model.StatusUnreachable, ExitError, "", 0},
		{"no signals", page(500, "<html>Error</html>"), manifest, model.StatusUnreachable, ExitError, "", 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			routes := map[string]route{"/": tt.home}
			maps.Copy(routes, tt.files)
			site := newRouteSite(t, routes)
			report, err := Run(context.Background(), site.srv.URL, testOptions())
			_ = requireOutcome(t, report, err, tt.wantStatus, tt.wantCode)
			if report.Joomla.Version.Raw != tt.wantVersion {
				t.Errorf("Version = %+v, want %q", report.Joomla.Version, tt.wantVersion)
			}
			if got := site.Paths(); tt.wantPaths != 0 && len(got) != tt.wantPaths {
				t.Errorf("requested paths = %v, want %d", got, tt.wantPaths)
			}
		})
	}
}

func TestScanUnreachable(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()

	report, err := Run(context.Background(), "http://"+addr+"/", testOptions())
	exitErr := requireOutcome(t, report, err, model.StatusUnreachable, ExitError)
	if !strings.Contains(strings.ToLower(exitErr.Error()), "unreachable") {
		t.Errorf("error = %q, want unreachable message", exitErr)
	}
}

func TestScanPartialOnRequestLimit(t *testing.T) {
	srv := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(`<script type="application/json" class="joomla-script-options">{}</script>`))
	})
	opts := testOptions()
	opts.Fetch.MaxRequests = 1
	report, err := Run(context.Background(), srv.URL, opts)
	_ = requireOutcome(t, report, err, model.StatusPartial, ExitPartial)
	if !errors.Is(err, fetch.ErrRequestLimit) {
		t.Errorf("error = %v, want ErrRequestLimit", err)
	}
	if !slices.Equal(report.Joomla.Signals, []string{joomla.SignalScriptOptions}) {
		t.Errorf("Signals = %v", report.Joomla.Signals)
	}
	if report.Coverage.Requests != 1 {
		t.Errorf("Requests = %d, want 1", report.Coverage.Requests)
	}
}

func TestScanInterrupted(t *testing.T) {
	srv := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("ok"))
	})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	report, err := Run(ctx, srv.URL, testOptions())
	_ = requireOutcome(t, report, err, model.StatusInterrupted, ExitPartial)
	if !errors.Is(err, context.Canceled) {
		t.Errorf("error = %v, want context.Canceled", err)
	}
}

func TestScanInputError(t *testing.T) {
	report, err := Run(context.Background(), "ftp://example.com", testOptions())
	if err == nil {
		t.Fatal("Run succeeded, want input error")
	}
	if report != nil {
		t.Errorf("report = %+v, want nil", report)
	}
	var exitErr *Error
	if errors.As(err, &exitErr) {
		t.Errorf("input error = %T, want plain error", err)
	}
}

func TestScanEmptyArraysInReport(t *testing.T) {
	site := newRouteSite(t, map[string]route{
		"/": statusRoute(403),
	})
	report, err := Run(context.Background(), site.srv.URL, testOptions())
	_ = requireOutcome(t, report, err, model.StatusBlocked, ExitError)
	if report.Joomla.Signals == nil {
		t.Error("Joomla.Signals is nil, want empty slice")
	}
	if report.Joomla.Version.Candidates == nil {
		t.Error("Version.Candidates is nil, want empty slice")
	}
	if report.Joomla.Version.Evidence == nil {
		t.Error("Version.Evidence is nil, want empty slice")
	}
}
