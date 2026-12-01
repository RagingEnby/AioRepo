// Package fetch retrieves third-party source files over HTTP.
package fetch

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"syscall"
	"time"
)

const (
	userAgent      = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/136.0.0.0 Safari/537.36"
	maxBodyBytes   = 64 << 20
	globalLimit    = 32
	perHostLimit   = 4
	requestTimeout = 30 * time.Second
	maxAttempts    = 3
)

// Client makes GET requests with a global and a per-host concurrency limit
// and retries network errors, 429s, and 5xx responses.
type Client struct {
	client *http.Client
	global chan struct{}

	mu    sync.Mutex
	hosts map[string]chan struct{}

	// sleep waits between retries. Tests replace it.
	sleep func(context.Context, time.Duration) error
}

// New returns a client with the default concurrency limits.
func New() *Client {
	return &Client{
		client: &http.Client{},
		global: make(chan struct{}, globalLimit),
		hosts:  map[string]chan struct{}{},
		sleep:  Wait,
	}
}

// Wait returns after d or when ctx is canceled.
func Wait(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// Validators are the cache headers for a conditional GET.
type Validators struct {
	ETag         string
	LastModified string
}

// Response contains the body, final URL, and cache headers from a GET.
type Response struct {
	Body         []byte
	FinalURL     string
	ETag         string
	LastModified string
	NotModified  bool
}

// HTTPError is an HTTP status that ended a request.
type HTTPError struct{ Status int }

func (e *HTTPError) Error() string { return fmt.Sprintf("http %d", e.Status) }

func retryable(err error) bool {
	var he *HTTPError
	if errors.As(err, &he) {
		return he.Status == http.StatusTooManyRequests || he.Status >= 500
	}
	// Every *url.Error is a net.Error, so check Timeout rather than the type.
	// DNS misses and certificate errors will not fix themselves in seconds.
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		return true
	}
	return errors.Is(err, syscall.ECONNRESET) || errors.Is(err, syscall.ECONNREFUSED) ||
		errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, io.EOF) ||
		errors.Is(err, context.DeadlineExceeded)
}

// Options overrides the request timeout, retry count, and cache validators.
type Options struct {
	Timeout     time.Duration
	Attempts    int
	Conditional *Validators
}

// Get fetches rawURL. It retries transient failures with a short backoff.
func (f *Client) Get(ctx context.Context, rawURL string, opt Options) (*Response, error) {
	if opt.Timeout == 0 {
		opt.Timeout = requestTimeout
	}
	if opt.Attempts == 0 {
		opt.Attempts = maxAttempts
	}
	var err error
	for attempt := 1; attempt <= opt.Attempts; attempt++ {
		var resp *Response
		resp, err = f.once(ctx, rawURL, opt)
		if err == nil {
			return resp, nil
		}
		if attempt == opt.Attempts || !retryable(err) || ctx.Err() != nil {
			break
		}
		if serr := f.sleep(ctx, time.Duration(attempt)*2*time.Second); serr != nil {
			return nil, serr
		}
	}
	return nil, err
}

func (f *Client) hostSem(host string) chan struct{} {
	f.mu.Lock()
	defer f.mu.Unlock()
	s, ok := f.hosts[host]
	if !ok {
		s = make(chan struct{}, perHostLimit)
		f.hosts[host] = s
	}
	return s
}

func acquire(ctx context.Context, sem chan struct{}) error {
	select {
	case sem <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (f *Client) once(ctx context.Context, rawURL string, opt Options) (*Response, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return nil, err
	}
	if err := acquire(ctx, f.global); err != nil {
		return nil, err
	}
	defer func() { <-f.global }()
	hs := f.hostSem(strings.ToLower(u.Host))
	if err := acquire(ctx, hs); err != nil {
		return nil, err
	}
	defer func() { <-hs }()

	ctx, cancel := context.WithTimeout(ctx, opt.Timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Accept", "application/json,text/html;q=0.9,*/*;q=0.8")
	req.Header.Set("Accept-Language", "en-US,en;q=0.9")
	if opt.Conditional != nil {
		if opt.Conditional.ETag != "" {
			req.Header.Set("If-None-Match", opt.Conditional.ETag)
		}
		if opt.Conditional.LastModified != "" {
			req.Header.Set("If-Modified-Since", opt.Conditional.LastModified)
		}
	}
	resp, err := f.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	out := &Response{
		FinalURL:     resp.Request.URL.String(),
		ETag:         resp.Header.Get("ETag"),
		LastModified: resp.Header.Get("Last-Modified"),
	}
	if resp.StatusCode == http.StatusNotModified && opt.Conditional != nil {
		out.NotModified = true
		return out, nil
	}
	if resp.StatusCode >= 400 {
		return nil, &HTTPError{resp.StatusCode}
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBodyBytes+1))
	if err != nil {
		return nil, err
	}
	if len(body) > maxBodyBytes {
		return nil, fmt.Errorf("body is larger than %d MB", maxBodyBytes>>20)
	}
	out.Body = body
	return out, nil
}

// GetUpgrading tries an http:// URL over https first, then falls back to the
// URL as given.
func (f *Client) GetUpgrading(ctx context.Context, rawURL string, opt Options) (*Response, error) {
	if rest, ok := strings.CutPrefix(rawURL, "http://"); ok {
		once := opt
		once.Attempts = 1
		if resp, err := f.Get(ctx, "https://"+rest, once); err == nil {
			return resp, nil
		}
	}
	return f.Get(ctx, rawURL, opt)
}
