package joomla

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Keller-EC/Jextant/internal/fetch"
	"github.com/Keller-EC/Jextant/internal/model"
)

type getterFunc func(context.Context, string) (*fetch.Response, error)

func (f getterFunc) Get(ctx context.Context, path string) (*fetch.Response, error) {
	return f(ctx, path)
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

func response(status int, body []byte, contentType string) *fetch.Response {
	header := http.Header{}
	if contentType != "" {
		header.Set("Content-Type", contentType)
	}
	return &fetch.Response{
		URL:    "http://example.test/",
		Status: status,
		Header: header,
		Body:   body,
	}
}

func TestParseHTMLSignals(t *testing.T) {
	tests := []struct {
		name     string
		html     string
		want     []string
		detected bool
	}{
		{
			name:     "script options",
			html:     `<html><body><script type="application/json" class="joomla-script-options">{"paths":{}}</script></body></html>`,
			want:     []string{SignalScriptOptions},
			detected: true,
		},
		{
			name:     "script options with extra class",
			html:     `<script class="foo joomla-script-options" type="application/json">{}</script>`,
			want:     []string{SignalScriptOptions},
			detected: true,
		},
		{
			name:     "script options without json type",
			html:     `<script class="joomla-script-options">{}</script>`,
			want:     []string{},
			detected: false,
		},
		{
			name:     "generator only",
			html:     `<html><head><meta name="generator" content="Joomla! - Open Source Content Management"></head></html>`,
			want:     []string{SignalGenerator},
			detected: false,
		},
		{
			name:     "generator and option link",
			html:     `<meta name="generator" content="Joomla! 5"><a href="/index.php?option=com_content">Content</a>`,
			want:     []string{SignalGenerator, SignalOptionCom},
			detected: true,
		},
		{
			name:     "generator and option input",
			html:     `<meta name="generator" content="Joomla!"><form><input name="option" value="com_contact"></form>`,
			want:     []string{SignalGenerator, SignalOptionCom},
			detected: true,
		},
		{
			name:     "generator and media path",
			html:     `<meta name="generator" content="Joomla!"><script src="/media/system/js/core.min.js"></script>`,
			want:     []string{SignalGenerator, SignalMediaPaths},
			detected: true,
		},
		{
			name:     "two media paths are one weak signal",
			html:     `<link href="/media/jui/css/chosen.css"><script src="/media/vendor/joomla-custom-elements/joomla-alert.min.js"></script>`,
			want:     []string{SignalMediaPaths},
			detected: false,
		},
		{
			name:     "option only",
			html:     `<a href="/index.php?option=com_users">Users</a>`,
			want:     []string{SignalOptionCom},
			detected: false,
		},
		{
			name:     "article text is ignored",
			html:     `<html><body>Joomla com_content /media/system/js/core.js option=com_contact</body></html>`,
			want:     []string{},
			detected: false,
		},
		{
			name:     "other generator",
			html:     `<meta name="generator" content="WordPress 6.0">`,
			want:     []string{},
			detected: false,
		},
		{
			name:     "generator not at start",
			html:     `<meta name="generator" content="Not Joomla!">`,
			want:     []string{},
			detected: false,
		},
		{
			name:     "uppercase attributes",
			html:     `<META NAME="Generator" CONTENT="Joomla! 5"><A HREF="/index.php?option=com_content">x</A>`,
			want:     []string{SignalGenerator, SignalOptionCom},
			detected: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := ParseHTML([]byte(tt.html))
			if signals := got.List(); !slices.Equal(signals, tt.want) {
				t.Errorf("signals = %v, want %v", signals, tt.want)
			}
			if got.Detected() != tt.detected {
				t.Errorf("Detected() = %v, want %v", got.Detected(), tt.detected)
			}
		})
	}
}

func TestInstallPath(t *testing.T) {
	const open = `<script type="application/json" class="joomla-script-options new">`
	tests := []struct {
		name string
		html string
		want string
		ok   bool
	}{
		{"web root", open + `{"system.paths":{"root":"","rootFull":"https:\/\/example.com\/","base":"","baseFull":"x"}}</script>`, "", true},
		{"subdirectory", open + `{"csrf.token":"x","system.paths":{"root":"\/joomla","base":"\/joomla\/administrator"}}</script>`, "/joomla", true},
		{"second block", open + `{"a":1}</script>` + open + `{"system.paths":{"root":"/joomla"}}</script>`, "/joomla", true},
		{"no paths", open + `{}</script>`, "", false},
		{"wrong type", open + `{"system.paths":[]}</script>`, "", false},
		{"cut off", open + `{"system.paths":{"root":"/joo`, "", false},
		{"empty block", open + `</script>`, "", false},
		{"other script", `<script type="application/json">{"system.paths":{"root":"/x"}}</script>`, "", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := InstallPath([]byte(tt.html))
			if got != tt.want || ok != tt.ok {
				t.Errorf("InstallPath() = %q, %v, want %q, %v", got, ok, tt.want, tt.ok)
			}
		})
	}
}

func TestIsBlockedResponse(t *testing.T) {
	tests := []struct {
		name string
		resp *fetch.Response
		want bool
	}{
		{"403", response(403, nil, "text/html"), true},
		{"401", response(401, nil, "text/html"), true},
		{"200 normal", response(200, []byte("<html><body>Hello</body></html>"), "text/html"), false},
		{"200 cloudflare", response(200, []byte("<html><title>Just a moment...</title></html>"), "text/html"), true},
		{"503 protection", response(503, []byte("<html>Checking your browser before accessing</html>"), "text/html"), true},
		{"404", response(404, nil, "text/html"), false},
		{"200 cloudflare block", response(200, []byte("<title>Attention Required! | Cloudflare</title>"), "text/html"), true},
		{"200 sucuri script", response(200, []byte("<script>var s='sucuri_cloudproxy_js'</script>"), "text/html"), true},
		{"200 incapsula frame", response(200, []byte("<iframe>Request unsuccessful. Incapsula incident ID: 1</iframe>"), "text/html"), true},
		{"article with the title phrase", response(200, []byte("<title>Blog</title><h2>Just a moment... our new blog</h2>"), "text/html"), false},
		{"article about browser checks", response(200, []byte("<title>Blog</title><p>Checking your browser before accessing</p>"), "text/html"), false},
		{"joomla article with the same title", response(200, []byte(`<title>Just a moment...</title><a href="/index.php?option=com_content">x</a>`), "text/html"), false},
		{"joomla article about cloudflare", response(200, []byte(`<meta name="generator" content="Joomla!"><p>cf-browser-verification</p>`), "text/html"), false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := IsBlockedResponse(tt.resp); got != tt.want {
				t.Errorf("IsBlockedResponse() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestCheckBaseline(t *testing.T) {
	tests := []struct {
		name    string
		handler func(path string) (*fetch.Response, error)
		want    Baseline
	}{
		{
			name: "404 is informative",
			handler: func(string) (*fetch.Response, error) {
				return response(404, nil, "text/html"), nil
			},
			want: Baseline{},
		},
		{
			name: "410 is informative",
			handler: func(string) (*fetch.Response, error) {
				return response(410, nil, "text/html"), nil
			},
			want: Baseline{},
		},
		{
			name: "200 html is soft 404",
			handler: func(string) (*fetch.Response, error) {
				return response(200, []byte("<html><body>Not found</body></html>"), "text/html"), nil
			},
			want: Baseline{Soft404: true},
		},
		{
			name: "soft 404 on media path",
			handler: func(path string) (*fetch.Response, error) {
				if strings.HasPrefix(path, "media/") {
					return response(200, []byte("<html>Not found</html>"), "text/html; charset=utf-8"), nil
				}
				return response(404, nil, "text/html"), nil
			},
			want: Baseline{Soft404: true},
		},
		{
			name: "403 on xml closes xml",
			handler: func(path string) (*fetch.Response, error) {
				if strings.HasPrefix(path, "administrator/components/") {
					return response(403, nil, "text/html"), nil
				}
				return response(404, nil, "text/html"), nil
			},
			want: Baseline{XMLBlocked: true},
		},
		{
			name: "406 on xml closes xml",
			handler: func(path string) (*fetch.Response, error) {
				if strings.HasPrefix(path, "administrator/components/") {
					return response(406, nil, "text/html"), nil
				}
				return response(404, nil, "text/html"), nil
			},
			want: Baseline{XMLBlocked: true},
		},
		{
			name: "302 is not informative",
			handler: func(string) (*fetch.Response, error) {
				return response(302, nil, "text/html"), nil
			},
			want: Baseline{},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := CheckBaseline(context.Background(), getterFunc(func(_ context.Context, path string) (*fetch.Response, error) {
				return tt.handler(path)
			}))
			if err != nil {
				t.Fatalf("CheckBaseline: %v", err)
			}
			if got != tt.want {
				t.Errorf("CheckBaseline = %+v, want %+v", got, tt.want)
			}
		})
	}

	t.Run("fatal error", func(t *testing.T) {
		_, err := CheckBaseline(context.Background(), getterFunc(func(context.Context, string) (*fetch.Response, error) {
			return nil, fetch.ErrRequestLimit
		}))
		if !errors.Is(err, fetch.ErrRequestLimit) {
			t.Fatalf("error = %v, want ErrRequestLimit", err)
		}
	})
}

func TestCheckCore(t *testing.T) {
	m310 := fixture(t, "3.10.12", "administrator/manifests/files/joomla.xml")
	l310 := fixture(t, "3.10.12", "language/en-GB/en-GB.xml")
	m622 := fixture(t, "6.2.2", "administrator/manifests/files/joomla.xml")
	l622 := fixture(t, "6.2.2", "language/en-GB/langmetadata.xml")
	m348 := fixture(t, "3.4.8", "administrator/manifests/files/joomla.xml")
	l348 := fixture(t, "3.4.8", "language/en-GB/en-GB.xml")
	m5412 := fixture(t, "5.4.12", "administrator/manifests/files/joomla.xml")
	l5410 := fixture(t, "5.4.10", "language/en-GB/langmetadata.xml")

	okXML := func(body []byte) *fetch.Response {
		return response(200, body, "application/xml")
	}
	text := func(status int) *fetch.Response {
		return response(status, []byte("blocked"), "text/text")
	}
	html := response(200, []byte("<html><body>Not Joomla</body></html>"), "text/html")

	tests := []struct {
		name       string
		routes     map[string]*fetch.Response
		wantStatus string
		wantRaw    string
		wantCands  []string
		wantReason string
		wantEv     []model.Evidence
		wantSignal []string
	}{
		{
			name: "manifest and language agree 6.2.2",
			routes: map[string]*fetch.Response{
				PathJoomlaManifest: okXML(m622),
				PathLanguageMeta:   okXML(l622),
			},
			wantStatus: model.VersionExact,
			wantRaw:    "6.2.2",
			wantCands:  []string{"6.2.2"},
			wantEv: []model.Evidence{
				{Kind: "manifest", Path: PathJoomlaManifest, HTTPStatus: 200, Value: "6.2.2"},
				{Kind: "language", Path: PathLanguageMeta, HTTPStatus: 200, Value: "6.2.2"},
			},
			wantSignal: []string{SignalJoomlaXML, SignalLanguageFile},
		},
		{
			name: "manifest and legacy language agree 3.10.12",
			routes: map[string]*fetch.Response{
				PathJoomlaManifest: okXML(m310),
				PathLanguageLegacy: okXML(l310),
			},
			wantStatus: model.VersionExact,
			wantRaw:    "3.10.12",
			wantCands:  []string{"3.10.12"},
			wantEv: []model.Evidence{
				{Kind: "manifest", Path: PathJoomlaManifest, HTTPStatus: 200, Value: "3.10.12"},
				{Kind: "language", Path: PathLanguageLegacy, HTTPStatus: 200, Value: "3.10.12"},
			},
			wantSignal: []string{SignalJoomlaXML, SignalLanguageFile},
		},
		{
			name: "manifest closed language 6.2.2",
			routes: map[string]*fetch.Response{
				PathJoomlaManifest: text(403),
				PathLanguageMeta:   okXML(l622),
			},
			wantStatus: model.VersionExact,
			wantRaw:    "6.2.2",
			wantCands:  []string{"6.2.2"},
			wantEv: []model.Evidence{
				{Kind: "language", Path: PathLanguageMeta, HTTPStatus: 200, Value: "6.2.2"},
			},
			wantSignal: []string{SignalLanguageFile},
		},
		{
			name: "manifest closed language 3.4.3 is ambiguous",
			routes: map[string]*fetch.Response{
				PathJoomlaManifest: text(403),
				PathLanguageLegacy: okXML(l348),
			},
			wantStatus: model.VersionAmbiguous,
			wantRaw:    "3.4.3",
			wantCands:  []string{"3.4.4", "3.4.5", "3.4.6", "3.4.7", "3.4.8"},
			wantEv: []model.Evidence{
				{Kind: "language", Path: PathLanguageLegacy, HTTPStatus: 200, Value: "3.4.3"},
			},
			wantSignal: []string{SignalLanguageFile},
		},
		{
			name: "conflict 5.4.12 and 5.4.10",
			routes: map[string]*fetch.Response{
				PathJoomlaManifest: okXML(m5412),
				PathLanguageMeta:   okXML(l5410),
			},
			wantStatus: model.VersionConflict,
			wantRaw:    "5.4.12",
			wantCands:  []string{"5.4.12", "5.4.10"},
			wantEv: []model.Evidence{
				{Kind: "manifest", Path: PathJoomlaManifest, HTTPStatus: 200, Value: "5.4.12"},
				{Kind: "language", Path: PathLanguageMeta, HTTPStatus: 200, Value: "5.4.10"},
			},
			wantSignal: []string{SignalJoomlaXML, SignalLanguageFile},
		},
		{
			name: "known lag 3.4.8 and 3.4.3 is exact",
			routes: map[string]*fetch.Response{
				PathJoomlaManifest: okXML(m348),
				PathLanguageLegacy: okXML(l348),
			},
			wantStatus: model.VersionExact,
			wantRaw:    "3.4.8",
			wantCands:  []string{"3.4.8"},
			wantEv: []model.Evidence{
				{Kind: "manifest", Path: PathJoomlaManifest, HTTPStatus: 200, Value: "3.4.8"},
				{Kind: "language", Path: PathLanguageLegacy, HTTPStatus: 200, Value: "3.4.3"},
			},
			wantSignal: []string{SignalJoomlaXML, SignalLanguageFile},
		},
		{
			name: "blocked xml",
			routes: map[string]*fetch.Response{
				PathJoomlaManifest: text(403),
				PathLanguageMeta:   text(403),
			},
			wantStatus: model.VersionUnknown,
			wantCands:  []string{},
			wantReason: model.ReasonBlocked,
			wantEv:     []model.Evidence{},
			wantSignal: []string{},
		},
		{
			name:       "all not found",
			routes:     map[string]*fetch.Response{},
			wantStatus: model.VersionUnknown,
			wantCands:  []string{},
			wantReason: model.ReasonNotFound,
			wantEv:     []model.Evidence{},
			wantSignal: []string{},
		},
		{
			name: "html everywhere",
			routes: map[string]*fetch.Response{
				PathJoomlaManifest: html,
				PathLanguageMeta:   html,
				PathLanguageLegacy: html,
			},
			wantStatus: model.VersionUnknown,
			wantCands:  []string{},
			wantReason: model.ReasonInvalid,
			wantEv:     []model.Evidence{},
			wantSignal: []string{},
		},
		{
			name: "truncated manifest",
			routes: map[string]*fetch.Response{
				PathJoomlaManifest: {
					URL:       "http://example.test/administrator/manifests/files/joomla.xml",
					Status:    200,
					Header:    http.Header{"Content-Type": []string{"application/xml"}},
					Body:      m622,
					Truncated: true,
				},
			},
			wantStatus: model.VersionUnknown,
			wantCands:  []string{},
			wantReason: model.ReasonInvalid,
			wantEv:     []model.Evidence{},
			wantSignal: []string{},
		},
		{
			name: "language author is not Joomla",
			routes: map[string]*fetch.Response{
				PathLanguageLegacy: okXML([]byte(`<metafile><author>Other</author><version>6.2.2</version></metafile>`)),
			},
			wantStatus: model.VersionUnknown,
			wantCands:  []string{},
			wantReason: model.ReasonInvalid,
			wantEv:     []model.Evidence{},
			wantSignal: []string{},
		},
		{
			name: "language signal with bad version",
			routes: map[string]*fetch.Response{
				PathLanguageLegacy: okXML([]byte(`<metafile><author>Joomla! Project</author><version>@@version@@</version></metafile>`)),
			},
			wantStatus: model.VersionUnknown,
			wantCands:  []string{},
			wantReason: model.ReasonInvalid,
			wantEv:     []model.Evidence{},
			wantSignal: []string{SignalLanguageFile},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var requests []string
			g := getterFunc(func(_ context.Context, path string) (*fetch.Response, error) {
				requests = append(requests, path)
				if resp, ok := tt.routes[path]; ok {
					return resp, nil
				}
				return response(404, nil, "text/html"), nil
			})
			core, err := CheckCore(context.Background(), g)
			if err != nil {
				t.Fatalf("CheckCore: %v", err)
			}
			v := core.Version
			if v.Status != tt.wantStatus {
				t.Errorf("status = %q, want %q", v.Status, tt.wantStatus)
			}
			if v.Raw != tt.wantRaw {
				t.Errorf("raw = %q, want %q", v.Raw, tt.wantRaw)
			}
			if !slices.Equal(v.Candidates, tt.wantCands) {
				t.Errorf("candidates = %v, want %v", v.Candidates, tt.wantCands)
			}
			if v.Reason != tt.wantReason {
				t.Errorf("reason = %q, want %q", v.Reason, tt.wantReason)
			}
			if !slices.Equal(v.Evidence, tt.wantEv) {
				t.Errorf("evidence = %+v, want %+v", v.Evidence, tt.wantEv)
			}
			if signals := core.Signals.List(); !slices.Equal(signals, tt.wantSignal) {
				t.Errorf("signals = %v, want %v", signals, tt.wantSignal)
			}
			if tt.wantStatus == model.VersionExact && tt.wantRaw == "6.2.2" && len(tt.wantEv) == 1 {
				if slices.Contains(requests, PathLanguageLegacy) {
					t.Errorf("legacy language file requested after valid langmetadata: %v", requests)
				}
			}
		})
	}

	t.Run("fatal error is returned", func(t *testing.T) {
		_, err := CheckCore(context.Background(), getterFunc(func(context.Context, string) (*fetch.Response, error) {
			return nil, context.Canceled
		}))
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("error = %v, want context.Canceled", err)
		}
	})
}
