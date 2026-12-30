//go:debug x509usefallbackroots=1

package scan

import (
	"context"
	"crypto/x509"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/Keller-EC/Jextant/internal/model"
)

// TestMain makes the httptest certificate the only trusted root. It is valid
// for 127.0.0.1 and not for localhost, which gives a good and a bad address.
func TestMain(m *testing.M) {
	srv := httptest.NewTLSServer(http.NotFoundHandler())
	roots := x509.NewCertPool()
	roots.AddCert(srv.Certificate())
	srv.Close()
	x509.SetFallbackRoots(roots)
	os.Exit(m.Run())
}

func TestScanReportsTLSVerification(t *testing.T) {
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("<html>Hello</html>"))
	})
	plain := httptest.NewServer(handler)
	t.Cleanup(plain.Close)
	secure := httptest.NewUnstartedServer(handler)
	secure.Config.ErrorLog = log.New(io.Discard, "", 0)
	secure.StartTLS()
	t.Cleanup(secure.Close)
	badName := strings.Replace(secure.URL, "127.0.0.1", "localhost", 1)

	tests := []struct {
		name     string
		url      string
		insecure bool
		want     bool
		status   string
		code     int
	}{
		{"good certificate", secure.URL, false, true, model.StatusNotJoomla, ExitNotJoomla},
		{"plain http", plain.URL, false, false, model.StatusNotJoomla, ExitNotJoomla},
		{"check is off", secure.URL, true, false, model.StatusNotJoomla, ExitNotJoomla},
		{"bad certificate", badName, false, false, model.StatusUnreachable, ExitError},
		{"bad certificate, no scheme", strings.TrimPrefix(badName, "https://"), false, false, model.StatusUnreachable, ExitError},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			opts := testOptions()
			opts.Fetch.Insecure = tt.insecure
			report, err := Run(context.Background(), tt.url, opts)
			_ = requireOutcome(t, report, err, tt.status, tt.code)
			if report.Target.TLSVerified != tt.want {
				t.Errorf("TLSVerified = %v, want %v", report.Target.TLSVerified, tt.want)
			}
		})
	}
}
