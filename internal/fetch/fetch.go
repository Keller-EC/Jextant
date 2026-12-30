// Package fetch performs HTTP GET requests with rate, size and scope limits.
package fetch

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Keller-EC/Jextant/internal/target"
)

const (
	defaultRate           = 5
	defaultConcurrency    = 4
	defaultTimeout        = 10 * time.Second
	defaultMaxRequests    = 2000
	maxHTMLBody           = 2 << 20
	maxOtherBody          = 256 << 10
	maxRedirects          = 5
	maxConsecutiveFailure = 10
	defaultRetryAfter     = 5 * time.Second
	maxRetryAfter         = 60 * time.Second
	maxSlowdowns          = 3
	readChunkSize         = 32 * 1024
)

var (
	// ErrTooManyFailures reports that the client stopped after ten failures.
	ErrTooManyFailures = errors.New("too many consecutive failures")
	// ErrRequestLimit reports that the per-run request budget is exhausted.
	ErrRequestLimit = errors.New("request limit reached")
	// ErrTooManyRedirects reports that the initial request exceeded five redirects.
	ErrTooManyRedirects = errors.New("too many redirects")
)

// Response is the result of a single HTTP GET request.
type Response struct {
	URL       string
	Status    int
	Header    http.Header
	Body      []byte
	Truncated bool
}

// Clock supplies time and waits for the client.
type Clock interface {
	Now() time.Time
	Sleep(ctx context.Context, d time.Duration) error
}

// Options configures a Client. Zero values use the defaults.
type Options struct {
	Rate        float64
	Concurrency int
	Timeout     time.Duration
	MaxRequests int
	UserAgent   string
	Proxy       string
	Insecure    bool
	Clock       Clock
}

// DefaultUserAgent returns the default User-Agent for a tool version.
func DefaultUserAgent(version string) string {
	if version == "" {
		version = "dev"
	}
	return fmt.Sprintf("Jextant/%s (+https://github.com/Keller-EC/Jextant)", version)
}

// Client fetches paths below a target with rate, size and request limits.
type Client struct {
	mu        sync.Mutex
	target    target.Target
	stopped   bool
	connected bool
	failures  int
	requests  int
	started   bool

	rateMu       sync.Mutex
	rateInterval time.Duration
	nextSlot     time.Time
	pausedUntil  time.Time
	pauses       int

	cacheMu sync.Mutex
	cache   map[string]*Response
	calls   map[string]*cacheCall

	sem         chan struct{}
	httpClient  *http.Client
	clock       Clock
	timeout     time.Duration
	maxRequests int
	userAgent   string
}

type cacheCall struct {
	done chan struct{}
	resp *Response
	err  error
}

type realClock struct{}

func (realClock) Now() time.Time {
	return time.Now()
}

func (realClock) Sleep(ctx context.Context, d time.Duration) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if d <= 0 {
		return nil
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// NewClient creates a client for the parsed target.
func NewClient(t target.Target, version string, opts Options) (*Client, error) {
	if t.String() == "" {
		return nil, errors.New("target is not initialized")
	}

	rate := opts.Rate
	if rate == 0 {
		rate = defaultRate
	}
	if rate < 0 {
		return nil, errors.New("rate must be positive")
	}
	concurrency := opts.Concurrency
	if concurrency == 0 {
		concurrency = defaultConcurrency
	}
	if concurrency < 0 {
		return nil, errors.New("concurrency must be positive")
	}
	timeout := opts.Timeout
	if timeout == 0 {
		timeout = defaultTimeout
	}
	if timeout < 0 {
		return nil, errors.New("timeout must be positive")
	}
	maxRequests := opts.MaxRequests
	if maxRequests == 0 {
		maxRequests = defaultMaxRequests
	}
	if maxRequests < 0 {
		return nil, errors.New("max requests must be positive")
	}
	clock := opts.Clock
	if clock == nil {
		clock = realClock{}
	}
	userAgent := opts.UserAgent
	if userAgent == "" {
		userAgent = DefaultUserAgent(version)
	}

	transport := http.DefaultTransport.(*http.Transport).Clone()
	if opts.Proxy != "" {
		proxyURL, err := parseProxy(opts.Proxy)
		if err != nil {
			return nil, err
		}
		transport.Proxy = http.ProxyURL(proxyURL)
	} else {
		transport.Proxy = http.ProxyFromEnvironment
	}
	transport.TLSClientConfig = &tls.Config{InsecureSkipVerify: opts.Insecure}

	httpClient := &http.Client{
		Transport: transport,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}

	interval := time.Duration(float64(time.Second) / rate)
	if interval < 0 {
		interval = 0
	}

	return &Client{
		target:       t,
		rateInterval: interval,
		cache:        make(map[string]*Response),
		calls:        make(map[string]*cacheCall),
		sem:          make(chan struct{}, concurrency),
		httpClient:   httpClient,
		clock:        clock,
		timeout:      timeout,
		maxRequests:  maxRequests,
		userAgent:    userAgent,
	}, nil
}

// Target returns the current target base, updated after allowed redirects.
func (c *Client) Target() target.Target {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.target
}

// SetBase moves the client to another base on the current host.
func (c *Client) SetBase(t target.Target) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.target.SameHost(t) {
		return fmt.Errorf("base %s is not on the target host", t)
	}
	c.target = t
	return nil
}

// Requests returns the number of HTTP requests sent so far.
func (c *Client) Requests() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.requests
}

// Get fetches a path below the target base.
func (c *Client) Get(ctx context.Context, path string) (*Response, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := c.checkStopped(); err != nil {
		return nil, err
	}
	// The key is the full URL: the base can move during a scan, and the same
	// relative path then means another file.
	key, err := c.Target().Resolve(path)
	if err != nil {
		return nil, err
	}

	c.cacheMu.Lock()
	if resp, ok := c.cache[key]; ok {
		c.cacheMu.Unlock()
		return cloneResponse(resp), nil
	}
	if call, ok := c.calls[key]; ok {
		c.cacheMu.Unlock()
		select {
		case <-call.done:
			if call.err != nil {
				return nil, call.err
			}
			return cloneResponse(call.resp), nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	call := &cacheCall{done: make(chan struct{})}
	c.calls[key] = call
	c.cacheMu.Unlock()

	first := c.claimFirst()
	resp, err := c.getOnce(ctx, path, key, first)

	c.cacheMu.Lock()
	if err == nil && shouldCache(resp.Status) {
		c.cache[key] = cloneResponse(resp)
		c.cache[resp.URL] = cloneResponse(resp)
	}
	call.resp = resp
	call.err = err
	delete(c.calls, key)
	c.cacheMu.Unlock()
	close(call.done)

	if err != nil {
		return nil, err
	}
	return resp, nil
}

func (c *Client) getOnce(ctx context.Context, path, currentURL string, first bool) (*Response, error) {
	redirects := 0
	networkRetried := false
	statusRetried := false

	for {
		resp, pauses, err := c.doAttempt(ctx, currentURL)
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			if errors.Is(err, ErrTooManyFailures) || errors.Is(err, ErrRequestLimit) {
				return nil, err
			}
			if !networkRetried {
				networkRetried = true
				if !isCertificateError(err) {
					if fallbackURL, ok := c.useFallback(path); ok {
						currentURL = fallbackURL
					}
				}
				continue
			}
			if failErr := c.recordFailure(); failErr != nil {
				return nil, fmt.Errorf("%w: %w", ErrTooManyFailures, err)
			}
			return nil, fmt.Errorf("get %s: %w", currentURL, err)
		}

		if (resp.Status == http.StatusTooManyRequests || resp.Status == http.StatusServiceUnavailable) && !statusRetried {
			statusRetried = true
			c.pause(retryAfter(resp.Header, c.clock.Now()), pauses)
			continue
		}

		if first && isRedirectStatus(resp.Status) && resp.Header.Get("Location") != "" {
			if redirects >= maxRedirects {
				return nil, ErrTooManyRedirects
			}
			baseURL, err := url.Parse(resp.URL)
			if err != nil {
				return nil, fmt.Errorf("parse redirect base: %w", err)
			}
			location, err := baseURL.Parse(strings.TrimSpace(resp.Header.Get("Location")))
			if err != nil {
				return nil, fmt.Errorf("parse redirect location: %w", err)
			}
			newTarget, err := c.Target().Redirect(location.String())
			if err != nil {
				return nil, err
			}
			c.setTarget(newTarget)
			c.recordSuccess()
			currentURL = location.String()
			redirects++
			networkRetried = false
			statusRetried = false
			continue
		}

		if isFailureStatus(resp.Status) {
			if failErr := c.recordFailure(); failErr != nil {
				return nil, fmt.Errorf("%w: status %d", ErrTooManyFailures, resp.Status)
			}
		} else {
			c.recordSuccess()
		}
		return resp, nil
	}
}

// doAttempt sends one request. It also returns the number of pauses that had
// happened before the request was sent.
func (c *Client) doAttempt(ctx context.Context, rawURL string) (*Response, int, error) {
	select {
	case c.sem <- struct{}{}:
	case <-ctx.Done():
		return nil, 0, ctx.Err()
	}
	defer func() { <-c.sem }()

	pauses, err := c.waitRate(ctx)
	if err != nil {
		return nil, 0, err
	}
	if err := c.countRequest(); err != nil {
		return nil, 0, err
	}
	resp, err := c.send(ctx, rawURL)
	return resp, pauses, err
}

func (c *Client) countRequest() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.stopped {
		return ErrTooManyFailures
	}
	if c.requests >= c.maxRequests {
		return ErrRequestLimit
	}
	c.requests++
	return nil
}

func (c *Client) send(ctx context.Context, rawURL string) (*Response, error) {
	attemptCtx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()

	req, err := http.NewRequestWithContext(attemptCtx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", c.userAgent)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	c.mu.Lock()
	c.connected = true
	c.mu.Unlock()
	defer func() { _ = resp.Body.Close() }()

	body, truncated, err := readBody(resp.Body, bodyLimit(resp.Header.Get("Content-Type")))
	if err != nil {
		return nil, err
	}
	return &Response{
		URL:       resp.Request.URL.String(),
		Status:    resp.StatusCode,
		Header:    resp.Header.Clone(),
		Body:      body,
		Truncated: truncated,
	}, nil
}

// waitRate waits for the next free slot and returns the number of pauses so
// far. A pause can start while a request waits, so the slot is checked again.
func (c *Client) waitRate(ctx context.Context) (int, error) {
	for {
		c.rateMu.Lock()
		now := c.clock.Now()
		slot := now
		if c.nextSlot.After(now) {
			slot = c.nextSlot
		}
		c.nextSlot = slot.Add(c.rateInterval)
		c.rateMu.Unlock()

		if delay := slot.Sub(now); delay > 0 {
			if err := c.clock.Sleep(ctx, delay); err != nil {
				return 0, err
			}
		}

		c.rateMu.Lock()
		paused := c.clock.Now().Before(c.pausedUntil)
		pauses := c.pauses
		c.rateMu.Unlock()
		if !paused {
			return pauses, ctx.Err()
		}
	}
}

// pause stops all requests for d and halves the rate. Requests sent before the
// last pause report the same overload, so their answers only extend the pause.
// The number of slowdowns is limited, otherwise a site that answers 503 to
// some files would stretch the scan to hours.
func (c *Client) pause(d time.Duration, pausesBefore int) {
	c.rateMu.Lock()
	defer c.rateMu.Unlock()
	if until := c.clock.Now().Add(d); until.After(c.pausedUntil) {
		c.pausedUntil = until
	}
	if c.nextSlot.Before(c.pausedUntil) {
		c.nextSlot = c.pausedUntil
	}
	if pausesBefore != c.pauses {
		return
	}
	c.pauses++
	if c.pauses <= maxSlowdowns {
		c.rateInterval *= 2
	}
}

func (c *Client) useFallback(path string) (string, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.connected {
		return "", false
	}
	fallback, ok := c.target.Fallback()
	if !ok {
		return "", false
	}
	resolved, err := fallback.Resolve(path)
	if err != nil {
		return "", false
	}
	c.target = fallback
	return resolved, true
}

func (c *Client) setTarget(t target.Target) {
	c.mu.Lock()
	c.target = t
	c.mu.Unlock()
}

func (c *Client) claimFirst() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.started {
		return false
	}
	c.started = true
	return true
}

func (c *Client) checkStopped() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.stopped {
		return ErrTooManyFailures
	}
	return nil
}

func (c *Client) recordFailure() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.failures++
	if c.failures >= maxConsecutiveFailure {
		c.stopped = true
		return ErrTooManyFailures
	}
	return nil
}

func (c *Client) recordSuccess() {
	c.mu.Lock()
	c.failures = 0
	c.mu.Unlock()
}

func parseProxy(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return nil, errors.New("invalid proxy URL")
	}
	switch u.Scheme {
	case "http", "https", "socks5":
	default:
		return nil, errors.New("unsupported proxy scheme")
	}
	if u.Hostname() == "" {
		return nil, errors.New("invalid proxy URL")
	}
	return u, nil
}

func retryAfter(header http.Header, now time.Time) time.Duration {
	value := strings.TrimSpace(header.Get("Retry-After"))
	if value == "" {
		return defaultRetryAfter
	}
	if seconds, err := strconv.ParseInt(value, 10, 64); err == nil {
		if seconds <= 0 {
			return 0
		}
		if seconds > int64(maxRetryAfter/time.Second) {
			return maxRetryAfter
		}
		return time.Duration(seconds) * time.Second
	}
	if at, err := http.ParseTime(value); err == nil {
		delay := at.Sub(now)
		if delay <= 0 {
			return 0
		}
		if delay > maxRetryAfter {
			return maxRetryAfter
		}
		return delay
	}
	return defaultRetryAfter
}

func bodyLimit(contentType string) int64 {
	ct := strings.ToLower(strings.TrimSpace(contentType))
	if strings.HasPrefix(ct, "text/html") || strings.HasPrefix(ct, "application/xhtml+xml") {
		return maxHTMLBody
	}
	return maxOtherBody
}

func readBody(r io.Reader, limit int64) ([]byte, bool, error) {
	initialCap := int64(readChunkSize)
	if limit < initialCap {
		initialCap = limit
	}
	body := make([]byte, 0, initialCap)
	buf := make([]byte, readChunkSize)
	for {
		n, err := r.Read(buf)
		if n > 0 {
			remaining := limit - int64(len(body))
			if int64(n) > remaining {
				if remaining > 0 {
					body = append(body, buf[:remaining]...)
				}
				return body, true, nil
			}
			body = append(body, buf[:n]...)
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				return body, false, nil
			}
			return nil, false, err
		}
	}
}

// isCertificateError reports whether the server speaks TLS but its certificate
// is not trusted. Such a site has https, and going on over http would hide it.
func isCertificateError(err error) bool {
	var certErr *tls.CertificateVerificationError
	return errors.As(err, &certErr)
}

func isRedirectStatus(status int) bool {
	switch status {
	case http.StatusMovedPermanently, http.StatusFound, http.StatusSeeOther,
		http.StatusTemporaryRedirect, http.StatusPermanentRedirect:
		return true
	default:
		return false
	}
}

func isFailureStatus(status int) bool {
	return status == http.StatusTooManyRequests || status >= 500
}

func shouldCache(status int) bool {
	return status != http.StatusTooManyRequests && status < 500
}

func cloneResponse(resp *Response) *Response {
	if resp == nil {
		return nil
	}
	out := *resp
	out.Body = append([]byte{}, resp.Body...)
	out.Header = resp.Header.Clone()
	return &out
}
