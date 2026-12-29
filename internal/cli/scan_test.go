package cli

import (
	"bytes"
	"context"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func cliFixture(t *testing.T, tag, rel string) []byte {
	t.Helper()
	path := filepath.Join("..", "..", "testdata", "joomla", tag, filepath.FromSlash(rel))
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read fixture %s/%s: %v", tag, rel, err)
	}
	return data
}

func newCLIServer(t *testing.T, handler http.HandlerFunc) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("unexpected method %s", r.Method)
		}
		handler(w, r)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func newCLITLSServer(t *testing.T, handler http.HandlerFunc) *httptest.Server {
	t.Helper()
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("unexpected method %s", r.Method)
		}
		handler(w, r)
	}))
	srv.Config.ErrorLog = log.New(io.Discard, "", 0)
	srv.StartTLS()
	t.Cleanup(srv.Close)
	return srv
}

func executeScan(t *testing.T, ctx context.Context, args ...string) (string, error) {
	t.Helper()
	var out bytes.Buffer
	cmd := NewRootCommand("v0.1.0")
	cmd.SetOut(&out)
	cmd.SetErr(io.Discard)
	cmd.SetArgs(append([]string{"scan"}, args...))
	err := cmd.ExecuteContext(ctx)
	return out.String(), err
}

func TestScanCommandJoomla(t *testing.T) {
	manifest := cliFixture(t, "6.2.2", "administrator/manifests/files/joomla.xml")
	language := cliFixture(t, "6.2.2", "language/en-GB/langmetadata.xml")
	srv := newCLIServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/administrator/manifests/files/joomla.xml":
			w.Header().Set("Content-Type", "application/xml")
			_, _ = w.Write(manifest)
		case "/language/en-GB/langmetadata.xml":
			w.Header().Set("Content-Type", "application/xml")
			_, _ = w.Write(language)
		default:
			http.NotFound(w, r)
		}
	})

	out, err := executeScan(t, context.Background(), "--rate", "100000", srv.URL)
	if err != nil {
		t.Fatalf("scan error: %v", err)
	}
	for _, want := range []string{
		"Status    ok",
		"Signals   joomla_xml, language_file",
		"Version   exact    6.2.2",
		"administrator/manifests/files/joomla.xml",
		"language/en-GB/langmetadata.xml",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output does not contain %q:\n%s", want, out)
		}
	}
}

func TestScanCommandExitCodes(t *testing.T) {
	t.Run("not joomla", func(t *testing.T) {
		srv := newCLIServer(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte("<html><body>Hello</body></html>"))
		})
		out, err := executeScan(t, context.Background(), "--rate", "100000", srv.URL)
		if err == nil {
			t.Fatal("scan succeeded, want exit code 3")
		}
		if got := ExitCode(err); got != 3 {
			t.Errorf("ExitCode = %d, want 3", got)
		}
		if !strings.Contains(strings.ToLower(err.Error()), "not joomla") {
			t.Errorf("error = %q, want not Joomla message", err)
		}
		if !strings.Contains(out, "Status    not_joomla") {
			t.Errorf("output does not contain not_joomla status:\n%s", out)
		}
	})

	t.Run("blocked", func(t *testing.T) {
		srv := newCLIServer(t, func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusForbidden)
		})
		out, err := executeScan(t, context.Background(), "--rate", "100000", srv.URL)
		if err == nil || ExitCode(err) != 1 {
			t.Fatalf("err=%v ExitCode=%d, want exit code 1", err, ExitCode(err))
		}
		if !strings.Contains(strings.ToLower(err.Error()), "blocked") {
			t.Errorf("error = %q, want blocked message", err)
		}
		if !strings.Contains(out, "Status    blocked") {
			t.Errorf("output does not contain blocked status:\n%s", out)
		}
	})

	t.Run("unreachable", func(t *testing.T) {
		srv := newCLIServer(t, func(w http.ResponseWriter, r *http.Request) {})
		url := srv.URL
		srv.Close()

		out, err := executeScan(t, context.Background(), "--rate", "100000", "--timeout", "500ms", url)
		if err == nil || ExitCode(err) != 1 {
			t.Fatalf("err=%v ExitCode=%d, want exit code 1", err, ExitCode(err))
		}
		if !strings.Contains(strings.ToLower(err.Error()), "unreachable") {
			t.Errorf("error = %q, want unreachable message", err)
		}
		if !strings.Contains(out, "Status    unreachable") {
			t.Errorf("output does not contain unreachable status:\n%s", out)
		}
	})

	t.Run("invalid target", func(t *testing.T) {
		out, err := executeScan(t, context.Background(), "ftp://example.com")
		if err == nil || ExitCode(err) != 1 {
			t.Fatalf("err=%v ExitCode=%d, want exit code 1", err, ExitCode(err))
		}
		if out != "" {
			t.Errorf("output = %q, want empty", out)
		}
	})

	t.Run("partial", func(t *testing.T) {
		srv := newCLIServer(t, func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/" {
				http.NotFound(w, r)
				return
			}
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte(`<script type="application/json" class="joomla-script-options">{}</script>`))
		})
		out, err := executeScan(t, context.Background(), "--rate", "100000", "--max-requests", "1", srv.URL)
		if err == nil || ExitCode(err) != 2 {
			t.Fatalf("err=%v ExitCode=%d, want exit code 2", err, ExitCode(err))
		}
		if !strings.Contains(out, "Status    partial") {
			t.Errorf("output does not contain partial status:\n%s", out)
		}
	})

	t.Run("interrupted", func(t *testing.T) {
		srv := newCLIServer(t, func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte("ok"))
		})
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		out, err := executeScan(t, ctx, "--rate", "100000", srv.URL)
		if err == nil || ExitCode(err) != 2 {
			t.Fatalf("err=%v ExitCode=%d, want exit code 2", err, ExitCode(err))
		}
		if !strings.Contains(strings.ToLower(err.Error()), "interrupted") {
			t.Errorf("error = %q, want interrupted message", err)
		}
		if !strings.Contains(out, "Status    interrupted") {
			t.Errorf("output does not contain interrupted status:\n%s", out)
		}
	})

	t.Run("unreachable port is not blocked", func(t *testing.T) {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatalf("listen: %v", err)
		}
		addr := ln.Addr().String()
		_ = ln.Close()
		_, err = executeScan(t, context.Background(), "--rate", "100000", "--timeout", "500ms", "http://"+addr+"/")
		if err == nil || ExitCode(err) != 1 {
			t.Fatalf("err=%v ExitCode=%d, want exit code 1", err, ExitCode(err))
		}
	})
}

func TestScanCommandInsecure(t *testing.T) {
	manifest := cliFixture(t, "6.2.2", "administrator/manifests/files/joomla.xml")
	srv := newCLITLSServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/administrator/manifests/files/joomla.xml" {
			w.Header().Set("Content-Type", "application/xml")
			_, _ = w.Write(manifest)
			return
		}
		http.NotFound(w, r)
	})

	out, err := executeScan(t, context.Background(), "--rate", "100000", srv.URL)
	if err == nil || ExitCode(err) != 1 {
		t.Fatalf("default TLS: err=%v ExitCode=%d, want exit code 1", err, ExitCode(err))
	}
	if !strings.Contains(out, "Status    unreachable") {
		t.Errorf("default TLS output:\n%s", out)
	}

	out, err = executeScan(t, context.Background(), "--rate", "100000", "--insecure", srv.URL)
	if err != nil {
		t.Fatalf("insecure scan error: %v\n%s", err, out)
	}
	if !strings.Contains(out, "Version   exact    6.2.2") {
		t.Errorf("insecure output does not contain version:\n%s", out)
	}
}
