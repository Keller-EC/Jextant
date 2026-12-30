package fetch

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Keller-EC/Jextant/internal/target"
)

type fakeClock struct {
	mu     sync.Mutex
	now    time.Time
	sleeps []time.Duration
}

func newFakeClock() *fakeClock {
	return &fakeClock{now: time.Unix(1700000000, 0)}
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
	defer c.mu.Unlock()
	c.sleeps = append(c.sleeps, d)
	c.now = c.now.Add(d)
	return nil
}

func (c *fakeClock) Sleeps() []time.Duration {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]time.Duration(nil), c.sleeps...)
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

func newQuietServer(t *testing.T, handler http.HandlerFunc) *httptest.Server {
	t.Helper()
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("unexpected method %s for %s", r.Method, r.URL.Path)
		}
		handler(w, r)
	}))
	srv.Config.ErrorLog = log.New(io.Discard, "", 0)
	srv.Start()
	t.Cleanup(srv.Close)
	return srv
}

func newTLSTestServer(t *testing.T, handler http.HandlerFunc) *httptest.Server {
	t.Helper()
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("unexpected method %s for %s", r.Method, r.URL.Path)
		}
		handler(w, r)
	}))
	srv.Config.ErrorLog = log.New(io.Discard, "", 0)
	srv.StartTLS()
	t.Cleanup(srv.Close)
	return srv
}

func mustTarget(t *testing.T, raw string) target.Target {
	t.Helper()
	tgt, err := target.Parse(raw)
	if err != nil {
		t.Fatalf("target.Parse(%q): %v", raw, err)
	}
	return tgt
}

func TestRateLimit(t *testing.T) {
	clock := newFakeClock()
	var mu sync.Mutex
	var arrived []time.Time

	srv := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		at := clock.Now()
		mu.Lock()
		arrived = append(arrived, at)
		mu.Unlock()
		_, _ = io.WriteString(w, "ok")
	})

	client, err := NewClient(mustTarget(t, srv.URL), "v0.1.0", Options{Rate: 5, Clock: clock})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}

	for i := 0; i < 20; i++ {
		resp, err := client.Get(context.Background(), fmt.Sprintf("p%d", i))
		if err != nil {
			t.Fatalf("Get(%d): %v", i, err)
		}
		if resp.Status != http.StatusOK {
			t.Fatalf("Get(%d) status = %d", i, resp.Status)
		}
	}

	mu.Lock()
	times := append([]time.Time(nil), arrived...)
	mu.Unlock()
	if len(times) != 20 {
		t.Fatalf("server got %d requests, want 20", len(times))
	}
	for i, at := range times {
		count := 0
		for j := 0; j <= i; j++ {
			if at.Sub(times[j]) < time.Second {
				count++
			}
		}
		if count > 5 {
			t.Errorf("%d requests in one second ending at %s", count, at)
		}
	}
	for i, d := range clock.Sleeps() {
		if d != 200*time.Millisecond {
			t.Errorf("sleep %d = %s, want 200ms", i, d)
		}
	}
}

func TestConcurrencyLimit(t *testing.T) {
	var active, maxActive, total atomic.Int32
	srv := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		total.Add(1)
		n := active.Add(1)
		for {
			old := maxActive.Load()
			if n <= old || maxActive.CompareAndSwap(old, n) {
				break
			}
		}
		defer active.Add(-1)
		time.Sleep(25 * time.Millisecond)
		_, _ = io.WriteString(w, "ok")
	})

	client, err := NewClient(mustTarget(t, srv.URL), "v0.1.0", Options{
		Rate:        100000,
		Concurrency: 4,
		Clock:       newFakeClock(),
	})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}

	var wg sync.WaitGroup
	errs := make(chan error, 10)
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			resp, err := client.Get(context.Background(), fmt.Sprintf("p%d", i))
			if err != nil {
				errs <- err
				return
			}
			if resp.Status != http.StatusOK {
				errs <- fmt.Errorf("status %d", resp.Status)
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
	if total.Load() != 10 {
		t.Errorf("total requests = %d, want 10", total.Load())
	}
	if got := maxActive.Load(); got > 4 {
		t.Errorf("max active requests = %d, want at most 4", got)
	}
}

func TestBodyLimitNonHTML(t *testing.T) {
	const limit = 256 << 10
	srv := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/octet-stream")
		_, _ = w.Write(bytes.Repeat([]byte("a"), limit+1000))
	})

	client, err := NewClient(mustTarget(t, srv.URL), "v0.1.0", Options{Clock: newFakeClock()})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	resp, err := client.Get(context.Background(), "big")
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if len(resp.Body) != limit {
		t.Errorf("len(Body) = %d, want %d", len(resp.Body), limit)
	}
	if !resp.Truncated {
		t.Error("Truncated = false, want true")
	}
}

func TestBodyExactlyAtLimitIsNotTruncated(t *testing.T) {
	const limit = 256 << 10
	srv := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/octet-stream")
		_, _ = w.Write(bytes.Repeat([]byte("a"), limit))
	})

	client, err := NewClient(mustTarget(t, srv.URL), "v0.1.0", Options{Clock: newFakeClock()})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	resp, err := client.Get(context.Background(), "exact")
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if len(resp.Body) != limit {
		t.Errorf("len(Body) = %d, want %d", len(resp.Body), limit)
	}
	if resp.Truncated {
		t.Error("Truncated = true, want false")
	}
}

func TestGzipBombIsTruncated(t *testing.T) {
	const limit = 2 << 20
	srv := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Content-Encoding", "gzip")
		gz := gzip.NewWriter(w)
		chunk := make([]byte, 32*1024)
		for written := 0; written < 1<<30; {
			if _, err := gz.Write(chunk); err != nil {
				return
			}
			written += len(chunk)
			if written%(1<<20) == 0 {
				if err := gz.Flush(); err != nil {
					return
				}
			}
		}
		_ = gz.Close()
	})

	client, err := NewClient(mustTarget(t, srv.URL), "v0.1.0", Options{Clock: newFakeClock()})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	resp, err := client.Get(context.Background(), "bomb")
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if len(resp.Body) != limit {
		t.Errorf("len(Body) = %d, want %d", len(resp.Body), limit)
	}
	if !resp.Truncated {
		t.Error("Truncated = false, want true")
	}
}

func TestGzipSmallBodyIsDecoded(t *testing.T) {
	srv := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		w.Header().Set("Content-Encoding", "gzip")
		gz := gzip.NewWriter(w)
		_, _ = io.WriteString(gz, "<html>ok</html>")
		_ = gz.Close()
	})

	client, err := NewClient(mustTarget(t, srv.URL), "v0.1.0", Options{Clock: newFakeClock()})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	resp, err := client.Get(context.Background(), "")
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if string(resp.Body) != "<html>ok</html>" || resp.Truncated {
		t.Errorf("Body = %q, Truncated = %v", resp.Body, resp.Truncated)
	}
}

func TestTimeoutRetriesOnce(t *testing.T) {
	var attempts atomic.Int32
	srv := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		attempts.Add(1)
		<-r.Context().Done()
	})

	client, err := NewClient(mustTarget(t, srv.URL), "v0.1.0", Options{
		Timeout: 50 * time.Millisecond,
		Clock:   newFakeClock(),
	})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	start := time.Now()
	resp, err := client.Get(context.Background(), "")
	if err == nil {
		t.Fatal("Get succeeded, want timeout error")
	}
	if resp != nil {
		t.Errorf("response = %+v, want nil", resp)
	}
	if got := attempts.Load(); got != 2 {
		t.Errorf("attempts = %d, want 2", got)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Errorf("timeout test took %s, want under 1s", elapsed)
	}
}

func TestRetryAfterPausesAndHalvesRate(t *testing.T) {
	clock := newFakeClock()
	var attempts atomic.Int32
	srv := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		if attempts.Add(1) == 1 {
			w.Header().Set("Retry-After", "2")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		_, _ = io.WriteString(w, "ok")
	})

	client, err := NewClient(mustTarget(t, srv.URL), "v0.1.0", Options{Rate: 5, Clock: clock})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	resp, err := client.Get(context.Background(), "first")
	if err != nil {
		t.Fatalf("Get first: %v", err)
	}
	if resp.Status != http.StatusOK || string(resp.Body) != "ok" {
		t.Fatalf("first response = %d %q", resp.Status, resp.Body)
	}
	resp, err = client.Get(context.Background(), "second")
	if err != nil {
		t.Fatalf("Get second: %v", err)
	}
	if resp.Status != http.StatusOK {
		t.Fatalf("second status = %d", resp.Status)
	}
	if got := attempts.Load(); got != 3 {
		t.Errorf("attempts = %d, want 3", got)
	}
	sleeps := clock.Sleeps()
	want := []time.Duration{2 * time.Second, 400 * time.Millisecond}
	if len(sleeps) != len(want) {
		t.Fatalf("sleeps = %v, want %v", sleeps, want)
	}
	for i := range want {
		if sleeps[i] != want[i] {
			t.Errorf("sleep %d = %s, want %s", i, sleeps[i], want[i])
		}
	}
}

type transportFunc func(*http.Request) (*http.Response, error)

func (f transportFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func emptyResponse(r *http.Request, status int, header http.Header) *http.Response {
	return &http.Response{StatusCode: status, Header: header, Body: http.NoBody, Request: r}
}

func TestRetryAfterPausesParallelRequests(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		var mu sync.Mutex
		var sent []time.Duration

		client, err := NewClient(mustTarget(t, "http://example.test/"), "v0.1.0", Options{Rate: 40})
		if err != nil {
			t.Fatalf("NewClient: %v", err)
		}
		client.httpClient.Transport = transportFunc(func(r *http.Request) (*http.Response, error) {
			mu.Lock()
			n := len(sent)
			sent = append(sent, time.Since(start))
			mu.Unlock()
			if n >= 3 {
				return emptyResponse(r, http.StatusNotFound, http.Header{}), nil
			}
			// The first three are in flight together. The fourth waits for its slot.
			time.Sleep(60*time.Millisecond - time.Since(start))
			return emptyResponse(r, http.StatusTooManyRequests, http.Header{"Retry-After": {"2"}}), nil
		})

		var wg sync.WaitGroup
		for i := range 12 {
			wg.Go(func() {
				if _, err := client.Get(context.Background(), fmt.Sprintf("file-%d", i)); err != nil {
					t.Errorf("Get: %v", err)
				}
			})
		}
		wg.Wait()

		if len(sent) != 15 {
			t.Fatalf("sent %d requests, want 15", len(sent))
		}
		for i, at := range sent[3:] {
			if want := 2060*time.Millisecond + time.Duration(i)*50*time.Millisecond; at != want {
				t.Errorf("request %d after the pause was sent at %s, want %s", i, at, want)
			}
		}
	})
}

func TestRepeatedOverloadHasSlowdownLimit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		client, err := NewClient(mustTarget(t, "http://example.test/"), "v0.1.0", Options{Rate: 5})
		if err != nil {
			t.Fatalf("NewClient: %v", err)
		}
		seen := map[string]bool{}
		client.httpClient.Transport = transportFunc(func(r *http.Request) (*http.Response, error) {
			if seen[r.URL.Path] {
				return emptyResponse(r, http.StatusOK, http.Header{}), nil
			}
			seen[r.URL.Path] = true
			return emptyResponse(r, http.StatusServiceUnavailable, http.Header{}), nil
		})

		want := []time.Duration{400, 800, 1600, 1600, 1600}
		for i, interval := range want {
			if _, err := client.Get(context.Background(), fmt.Sprintf("file-%d", i)); err != nil {
				t.Fatalf("Get: %v", err)
			}
			if got := client.rateInterval; got != interval*time.Millisecond {
				t.Errorf("interval after overload %d = %s, want %s", i+1, got, interval*time.Millisecond)
			}
		}
	})
}

func TestPauseStopsOnCancel(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		client, err := NewClient(mustTarget(t, "http://example.test/"), "v0.1.0", Options{})
		if err != nil {
			t.Fatalf("NewClient: %v", err)
		}
		client.httpClient.Transport = transportFunc(func(r *http.Request) (*http.Response, error) {
			return emptyResponse(r, http.StatusTooManyRequests, http.Header{"Retry-After": {"60"}}), nil
		})
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		start := time.Now()
		if _, err := client.Get(ctx, ""); !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("error = %v, want DeadlineExceeded", err)
		}
		if got := time.Since(start); got != time.Second {
			t.Errorf("Get returned after %s, want 1s", got)
		}
	})
}

func TestRetryAfterCapAndDefault(t *testing.T) {
	tests := []struct {
		name   string
		status int
		header string
		want   time.Duration
	}{
		{"capped", http.StatusTooManyRequests, "86400", 60 * time.Second},
		{"default", http.StatusServiceUnavailable, "", 5 * time.Second},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			clock := newFakeClock()
			var attempts atomic.Int32
			srv := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
				if attempts.Add(1) == 1 {
					if tt.header != "" {
						w.Header().Set("Retry-After", tt.header)
					}
					w.WriteHeader(tt.status)
					return
				}
				_, _ = io.WriteString(w, "ok")
			})
			client, err := NewClient(mustTarget(t, srv.URL), "v0.1.0", Options{Clock: clock})
			if err != nil {
				t.Fatalf("NewClient: %v", err)
			}
			start := time.Now()
			resp, err := client.Get(context.Background(), "")
			if err != nil {
				t.Fatalf("Get: %v", err)
			}
			if resp.Status != http.StatusOK {
				t.Fatalf("status = %d", resp.Status)
			}
			if got := attempts.Load(); got != 2 {
				t.Errorf("attempts = %d, want 2", got)
			}
			sleeps := clock.Sleeps()
			if len(sleeps) == 0 {
				t.Fatal("no pause recorded")
			}
			if sleeps[0] != tt.want {
				t.Errorf("pause = %s, want %s", sleeps[0], tt.want)
			}
			if elapsed := time.Since(start); elapsed > time.Second {
				t.Errorf("retry test took %s, want under 1s", elapsed)
			}
		})
	}
}

func TestRetryAfterHeader(t *testing.T) {
	now := time.Unix(1700000000, 0).UTC()
	tests := []struct {
		name  string
		value string
		want  time.Duration
	}{
		{"seconds", "3", 3 * time.Second},
		{"zero", "0", 0},
		{"date", now.Add(4 * time.Second).Format(http.TimeFormat), 4 * time.Second},
		{"past date", now.Add(-time.Second).Format(http.TimeFormat), 0},
		{"future date capped", now.Add(2 * time.Minute).Format(http.TimeFormat), maxRetryAfter},
		{"invalid", "soon", defaultRetryAfter},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			header := http.Header{}
			if tt.value != "" {
				header.Set("Retry-After", tt.value)
			}
			if got := retryAfter(header, now); got != tt.want {
				t.Errorf("retryAfter(%q) = %s, want %s", tt.value, got, tt.want)
			}
		})
	}
}

func TestStopsAfterTenConsecutiveFailures(t *testing.T) {
	var requests atomic.Int32
	srv := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if strings.HasPrefix(r.URL.Path, "/ok") {
			_, _ = io.WriteString(w, "ok")
			return
		}
		w.WriteHeader(http.StatusInternalServerError)
	})

	client, err := NewClient(mustTarget(t, srv.URL), "v0.1.0", Options{Rate: 1000, Clock: newFakeClock()})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}

	for i := 0; i < 9; i++ {
		resp, err := client.Get(context.Background(), fmt.Sprintf("fail%d", i))
		if err != nil {
			t.Fatalf("failure %d: %v", i, err)
		}
		if resp.Status != http.StatusInternalServerError {
			t.Fatalf("failure %d status = %d", i, resp.Status)
		}
	}
	resp, err := client.Get(context.Background(), "ok")
	if err != nil || resp.Status != http.StatusOK {
		t.Fatalf("success reset: resp=%v err=%v", resp, err)
	}
	for i := 0; i < 9; i++ {
		resp, err := client.Get(context.Background(), fmt.Sprintf("again%d", i))
		if err != nil {
			t.Fatalf("second failure %d: %v", i, err)
		}
		if resp.Status != http.StatusInternalServerError {
			t.Fatalf("second failure %d status = %d", i, resp.Status)
		}
	}

	resp, err = client.Get(context.Background(), "last")
	if err == nil || resp != nil {
		t.Fatalf("10th failure: resp=%v err=%v, want error", resp, err)
	}
	if !errors.Is(err, ErrTooManyFailures) {
		t.Errorf("10th failure error = %v, want ErrTooManyFailures", err)
	}

	before := requests.Load()
	if _, err := client.Get(context.Background(), "after-stop"); !errors.Is(err, ErrTooManyFailures) {
		t.Errorf("after stop error = %v, want ErrTooManyFailures", err)
	}
	if requests.Load() != before {
		t.Errorf("request sent after stop: before=%d after=%d", before, requests.Load())
	}
}

func TestRequestLimit(t *testing.T) {
	var requests atomic.Int32
	srv := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		_, _ = io.WriteString(w, "ok")
	})

	client, err := NewClient(mustTarget(t, srv.URL), "v0.1.0", Options{
		MaxRequests: 2,
		Rate:        1000,
		Clock:       newFakeClock(),
	})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	for i := 0; i < 2; i++ {
		if _, err := client.Get(context.Background(), fmt.Sprintf("p%d", i)); err != nil {
			t.Fatalf("Get(%d): %v", i, err)
		}
	}
	if _, err := client.Get(context.Background(), "third"); !errors.Is(err, ErrRequestLimit) {
		t.Fatalf("third request error = %v, want ErrRequestLimit", err)
	}
	if requests.Load() != 2 {
		t.Errorf("server got %d requests, want 2", requests.Load())
	}
	if got := client.Requests(); got != 2 {
		t.Errorf("client.Requests() = %d, want 2", got)
	}
	if resp, err := client.Get(context.Background(), "p0"); err != nil || resp.Status != http.StatusOK {
		t.Errorf("cached request after limit: resp=%v err=%v", resp, err)
	}
}

func TestUserAgent(t *testing.T) {
	var gotUA atomic.Value
	srv := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		gotUA.Store(r.Header.Get("User-Agent"))
		w.Header().Set("X-Test", "yes")
		_, _ = io.WriteString(w, "ok")
	})

	client, err := NewClient(mustTarget(t, srv.URL), "v0.1.0", Options{Clock: newFakeClock()})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	resp, err := client.Get(context.Background(), "")
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	want := "Jextant/v0.1.0 (+https://github.com/Keller-EC/Jextant)"
	if got := gotUA.Load().(string); got != want {
		t.Errorf("User-Agent = %q, want %q", got, want)
	}
	if resp.Header.Get("X-Test") != "yes" {
		t.Errorf("response header X-Test = %q", resp.Header.Get("X-Test"))
	}

	custom, err := NewClient(mustTarget(t, srv.URL), "v0.1.0", Options{
		UserAgent: "Custom/2.0",
		Clock:     newFakeClock(),
	})
	if err != nil {
		t.Fatalf("NewClient custom: %v", err)
	}
	if _, err := custom.Get(context.Background(), "custom"); err != nil {
		t.Fatalf("Get custom: %v", err)
	}
	if got := gotUA.Load().(string); got != "Custom/2.0" {
		t.Errorf("custom User-Agent = %q, want %q", got, "Custom/2.0")
	}
}

func TestSchemeFallback(t *testing.T) {
	srv := newQuietServer(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "ok")
	})
	raw := strings.TrimPrefix(srv.URL, "http://")
	tgt, err := target.Parse(raw)
	if err != nil {
		t.Fatalf("target.Parse: %v", err)
	}
	if tgt.String() != "https://"+raw+"/" {
		t.Fatalf("target = %q, want https candidate", tgt.String())
	}

	client, err := NewClient(tgt, "v0.1.0", Options{Clock: newFakeClock()})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	resp, err := client.Get(context.Background(), "")
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if resp.Status != http.StatusOK || string(resp.Body) != "ok" {
		t.Errorf("response = %d %q", resp.Status, resp.Body)
	}
	if got := client.Target().String(); got != srv.URL+"/" {
		t.Errorf("target after fallback = %q, want %q", got, srv.URL+"/")
	}
}

func TestNoSchemeFallbackOnBadCertificate(t *testing.T) {
	secure := newTLSTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "secure")
	})
	client, err := NewClient(mustTarget(t, "example.test"), "v0.1.0", Options{Clock: newFakeClock()})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	// The certificate of the test server is self-signed. Port 80 is open too.
	transport := client.httpClient.Transport.(*http.Transport)
	transport.Proxy = nil
	var mu sync.Mutex
	var ports []string
	transport.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		_, port, err := net.SplitHostPort(addr)
		if err != nil {
			return nil, err
		}
		mu.Lock()
		ports = append(ports, port)
		mu.Unlock()
		return (&net.Dialer{}).DialContext(ctx, network, secure.Listener.Addr().String())
	}

	_, err = client.Get(context.Background(), "")
	var certErr *tls.CertificateVerificationError
	if !errors.As(err, &certErr) {
		t.Fatalf("error = %v, want CertificateVerificationError", err)
	}
	if got := client.Target().String(); got != "https://example.test/" {
		t.Errorf("target = %q, want https", got)
	}
	mu.Lock()
	defer mu.Unlock()
	if slices.Contains(ports, "80") {
		t.Errorf("dialed ports %v, want 443 only", ports)
	}
}

func TestTLSVerification(t *testing.T) {
	srv := newTLSTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "secure")
	})
	tgt := mustTarget(t, srv.URL)

	verified, err := NewClient(tgt, "v0.1.0", Options{Clock: newFakeClock()})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	if _, err := verified.Get(context.Background(), ""); err == nil {
		t.Fatal("Get with verified TLS succeeded for a self-signed certificate")
	}

	insecure, err := NewClient(tgt, "v0.1.0", Options{Insecure: true, Clock: newFakeClock()})
	if err != nil {
		t.Fatalf("NewClient insecure: %v", err)
	}
	resp, err := insecure.Get(context.Background(), "")
	if err != nil {
		t.Fatalf("Get insecure: %v", err)
	}
	if string(resp.Body) != "secure" {
		t.Errorf("Body = %q, want %q", resp.Body, "secure")
	}
}

func TestFirstRequestFollowsSameHostRedirect(t *testing.T) {
	var mu sync.Mutex
	var paths []string
	srv := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		paths = append(paths, r.URL.Path)
		mu.Unlock()
		switch r.URL.Path {
		case "/":
			http.Redirect(w, r, "/site/", http.StatusFound)
		case "/site/":
			_, _ = io.WriteString(w, "home")
		case "/site/file.xml":
			_, _ = io.WriteString(w, "file")
		default:
			http.NotFound(w, r)
		}
	})

	client, err := NewClient(mustTarget(t, srv.URL), "v0.1.0", Options{Clock: newFakeClock()})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	resp, err := client.Get(context.Background(), "")
	if err != nil {
		t.Fatalf("Get root: %v", err)
	}
	if resp.Status != http.StatusOK || string(resp.Body) != "home" {
		t.Errorf("root response = %d %q", resp.Status, resp.Body)
	}
	if resp.URL != srv.URL+"/site/" {
		t.Errorf("root URL = %q, want %q", resp.URL, srv.URL+"/site/")
	}
	if got := client.Target().String(); got != srv.URL+"/site/" {
		t.Errorf("target after redirect = %q, want %q", got, srv.URL+"/site/")
	}

	resp, err = client.Get(context.Background(), "file.xml")
	if err != nil {
		t.Fatalf("Get file: %v", err)
	}
	if string(resp.Body) != "file" {
		t.Errorf("file body = %q, want %q", resp.Body, "file")
	}
	if resp.URL != srv.URL+"/site/file.xml" {
		t.Errorf("file URL = %q, want %q", resp.URL, srv.URL+"/site/file.xml")
	}

	mu.Lock()
	gotPaths := append([]string(nil), paths...)
	mu.Unlock()
	wantPaths := []string{"/", "/site/", "/site/file.xml"}
	if len(gotPaths) != len(wantPaths) {
		t.Fatalf("paths = %v, want %v", gotPaths, wantPaths)
	}
	for i := range wantPaths {
		if gotPaths[i] != wantPaths[i] {
			t.Errorf("path %d = %q, want %q", i, gotPaths[i], wantPaths[i])
		}
	}
}

type route struct {
	base      *url.URL
	transport http.RoundTripper
}

type routeTransport struct {
	routes map[string]route
}

func (rt *routeTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	r, ok := rt.routes[req.URL.Scheme+"://"+req.URL.Host]
	if !ok {
		return nil, fmt.Errorf("unexpected request URL %s", req.URL)
	}
	clone := req.Clone(req.Context())
	clone.URL.Scheme = r.base.Scheme
	clone.URL.Host = r.base.Host
	resp, err := r.transport.RoundTrip(clone)
	if err != nil {
		return nil, err
	}
	resp.Request = req
	return resp, nil
}

func TestRedirectToHTTPSAndWWWUpdatesBase(t *testing.T) {
	plain := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		http.Redirect(w, r, "https://www.example.test/site/", http.StatusFound)
	})
	var mu sync.Mutex
	var paths []string
	secure := newTLSTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		paths = append(paths, r.URL.Path)
		mu.Unlock()
		switch r.URL.Path {
		case "/site/":
			_, _ = io.WriteString(w, "secure-home")
		case "/site/file.xml":
			_, _ = io.WriteString(w, "secure-file")
		default:
			http.NotFound(w, r)
		}
	})

	plainURL, err := url.Parse(plain.URL)
	if err != nil {
		t.Fatalf("parse plain URL: %v", err)
	}
	secureURL, err := url.Parse(secure.URL)
	if err != nil {
		t.Fatalf("parse secure URL: %v", err)
	}
	secureTransport := secure.Client().Transport.(*http.Transport)
	defer secureTransport.CloseIdleConnections()

	client, err := NewClient(mustTarget(t, "http://example.test/"), "v0.1.0", Options{Clock: newFakeClock()})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	client.httpClient.Transport = &routeTransport{routes: map[string]route{
		"http://example.test":      {base: plainURL, transport: http.DefaultTransport},
		"https://www.example.test": {base: secureURL, transport: secureTransport},
	}}

	resp, err := client.Get(context.Background(), "")
	if err != nil {
		t.Fatalf("Get root: %v", err)
	}
	if resp.Status != http.StatusOK || string(resp.Body) != "secure-home" {
		t.Errorf("root response = %d %q", resp.Status, resp.Body)
	}
	if resp.URL != "https://www.example.test/site/" {
		t.Errorf("root URL = %q", resp.URL)
	}
	if got := client.Target().String(); got != "https://www.example.test/site/" {
		t.Errorf("target after redirect = %q", got)
	}

	resp, err = client.Get(context.Background(), "file.xml")
	if err != nil {
		t.Fatalf("Get file: %v", err)
	}
	if string(resp.Body) != "secure-file" {
		t.Errorf("file body = %q, want %q", resp.Body, "secure-file")
	}
	if resp.URL != "https://www.example.test/site/file.xml" {
		t.Errorf("file URL = %q", resp.URL)
	}

	mu.Lock()
	gotPaths := append([]string(nil), paths...)
	mu.Unlock()
	wantPaths := []string{"/site/", "/site/file.xml"}
	if len(gotPaths) != len(wantPaths) {
		t.Fatalf("secure paths = %v, want %v", gotPaths, wantPaths)
	}
	for i := range wantPaths {
		if gotPaths[i] != wantPaths[i] {
			t.Errorf("secure path %d = %q, want %q", i, gotPaths[i], wantPaths[i])
		}
	}
}

func TestRedirectToOtherHostFails(t *testing.T) {
	var otherHits atomic.Int32
	other := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		otherHits.Add(1)
		_, _ = io.WriteString(w, "other")
	})
	location := other.URL + "/landing"
	main := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, location, http.StatusFound)
	})

	client, err := NewClient(mustTarget(t, main.URL), "v0.1.0", Options{Clock: newFakeClock()})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	_, err = client.Get(context.Background(), "")
	if err == nil {
		t.Fatal("Get succeeded, want redirect error")
	}
	if !strings.Contains(err.Error(), location) {
		t.Errorf("error %q does not contain redirect address %q", err, location)
	}
	if otherHits.Load() != 0 {
		t.Errorf("other host got %d requests, want 0", otherHits.Load())
	}
}

func TestRedirectLimit(t *testing.T) {
	srv := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		var n int
		if _, err := fmt.Sscanf(r.URL.Path, "/r%d", &n); err != nil {
			http.NotFound(w, r)
			return
		}
		if n < 6 {
			http.Redirect(w, r, fmt.Sprintf("/r%d", n+1), http.StatusFound)
			return
		}
		_, _ = io.WriteString(w, "done")
	})

	client, err := NewClient(mustTarget(t, srv.URL), "v0.1.0", Options{Clock: newFakeClock()})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	if _, err := client.Get(context.Background(), "r0"); !errors.Is(err, ErrTooManyRedirects) {
		t.Fatalf("redirect chain error = %v, want ErrTooManyRedirects", err)
	}
}

func TestFileRedirectReturnedAsIs(t *testing.T) {
	var elsewhereHits atomic.Int32
	srv := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/":
			_, _ = io.WriteString(w, "home")
		case "/file.xml":
			w.Header().Set("Location", "/elsewhere")
			w.WriteHeader(http.StatusFound)
			_, _ = io.WriteString(w, "moved")
		case "/elsewhere":
			elsewhereHits.Add(1)
			_, _ = io.WriteString(w, "other")
		default:
			http.NotFound(w, r)
		}
	})

	client, err := NewClient(mustTarget(t, srv.URL), "v0.1.0", Options{Clock: newFakeClock()})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	if _, err := client.Get(context.Background(), ""); err != nil {
		t.Fatalf("Get root: %v", err)
	}
	resp, err := client.Get(context.Background(), "file.xml")
	if err != nil {
		t.Fatalf("Get file: %v", err)
	}
	if resp.Status != http.StatusFound {
		t.Errorf("status = %d, want 302", resp.Status)
	}
	if resp.Header.Get("Location") != "/elsewhere" {
		t.Errorf("Location = %q, want /elsewhere", resp.Header.Get("Location"))
	}
	if string(resp.Body) != "moved" {
		t.Errorf("Body = %q, want %q", resp.Body, "moved")
	}
	if resp.URL != srv.URL+"/file.xml" {
		t.Errorf("URL = %q, want %q", resp.URL, srv.URL+"/file.xml")
	}
	if elsewhereHits.Load() != 0 {
		t.Errorf("redirect target got %d requests, want 0", elsewhereHits.Load())
	}
}

func TestRejectsPathsOutsideTarget(t *testing.T) {
	var requests atomic.Int32
	srv := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		_, _ = io.WriteString(w, "ok")
	})
	client, err := NewClient(mustTarget(t, srv.URL), "v0.1.0", Options{Clock: newFakeClock()})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	for _, path := range []string{"../../x", "//evil.test/x", "https://evil.test/x"} {
		if _, err := client.Get(context.Background(), path); err == nil {
			t.Errorf("Get(%q) succeeded, want error", path)
		}
	}
	if requests.Load() != 0 {
		t.Errorf("server got %d requests, want 0", requests.Load())
	}
}

func TestContextCancellation(t *testing.T) {
	var attempts atomic.Int32
	entered := make(chan struct{}, 1)
	srv := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		attempts.Add(1)
		select {
		case entered <- struct{}{}:
		default:
		}
		<-r.Context().Done()
	})
	client, err := NewClient(mustTarget(t, srv.URL), "v0.1.0", Options{Clock: newFakeClock()})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	result := make(chan error, 1)
	start := time.Now()
	go func() {
		_, err := client.Get(ctx, "")
		result <- err
	}()

	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("server was not reached")
	}
	cancel()
	select {
	case err := <-result:
		if !errors.Is(err, context.Canceled) {
			t.Errorf("error = %v, want context.Canceled", err)
		}
		if elapsed := time.Since(start); elapsed > time.Second {
			t.Errorf("cancellation took %s, want under 1s", elapsed)
		}
	case <-time.After(time.Second):
		t.Fatal("Get did not return after cancellation")
	}
	if got := attempts.Load(); got != 1 {
		t.Errorf("attempts = %d, want 1", got)
	}
}

func TestCanceledBeforeRequest(t *testing.T) {
	var requests atomic.Int32
	srv := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		_, _ = io.WriteString(w, "ok")
	})
	client, err := NewClient(mustTarget(t, srv.URL), "v0.1.0", Options{Clock: newFakeClock()})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := client.Get(ctx, ""); !errors.Is(err, context.Canceled) {
		t.Errorf("error = %v, want context.Canceled", err)
	}
	if requests.Load() != 0 {
		t.Errorf("server got %d requests, want 0", requests.Load())
	}
}

func TestSetBaseSeparatesCachedPaths(t *testing.T) {
	srv := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, r.URL.Path)
	})
	client, err := NewClient(mustTarget(t, srv.URL+"/en/"), "v0.1.0", Options{Clock: newFakeClock()})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	for _, base := range []string{"/en/", "/"} {
		if err := client.SetBase(mustTarget(t, srv.URL+base)); err != nil {
			t.Fatalf("SetBase(%q): %v", base, err)
		}
		resp, err := client.Get(context.Background(), "file.xml")
		if err != nil {
			t.Fatalf("Get below %q: %v", base, err)
		}
		if want := base + "file.xml"; string(resp.Body) != want {
			t.Errorf("body below %q = %q, want %q", base, resp.Body, want)
		}
	}
	if err := client.SetBase(mustTarget(t, "http://evil.test/")); err == nil {
		t.Error("SetBase accepted another host")
	}
}

func TestCacheRequestsPathOnce(t *testing.T) {
	var requests atomic.Int32
	srv := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		n := requests.Add(1)
		_, _ = fmt.Fprintf(w, "body-%d", n)
	})
	client, err := NewClient(mustTarget(t, srv.URL), "v0.1.0", Options{Clock: newFakeClock()})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	first, err := client.Get(context.Background(), "same")
	if err != nil {
		t.Fatalf("first Get: %v", err)
	}
	second, err := client.Get(context.Background(), "same")
	if err != nil {
		t.Fatalf("second Get: %v", err)
	}
	if requests.Load() != 1 {
		t.Errorf("server got %d requests, want 1", requests.Load())
	}
	if string(first.Body) != "body-1" || string(second.Body) != "body-1" {
		t.Errorf("bodies = %q, %q", first.Body, second.Body)
	}
	first.Body[0] = 'X'
	first.Header.Set("X-Mutated", "yes")
	third, err := client.Get(context.Background(), "same")
	if err != nil {
		t.Fatalf("third Get: %v", err)
	}
	if string(third.Body) != "body-1" {
		t.Errorf("cached body was mutated: %q", third.Body)
	}
	if third.Header.Get("X-Mutated") != "" {
		t.Error("cached header was mutated")
	}
}
