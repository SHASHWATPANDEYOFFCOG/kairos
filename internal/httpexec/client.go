package httpexec

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"syscall"
	"time"
)

// Limits from architecture §6.8.
const (
	MaxRedirects     = 3
	MaxResponseBytes = 1 << 20 // 1 MB
	DefaultTimeout   = 30 * time.Second
)

// Policy decides whether a resolved destination may be dialled. Production
// uses DefaultPolicy; tests substitute one that admits a specific loopback
// port so redirects to a "private" server can be exercised locally.
type Policy func(netip.AddrPort) bool

// DefaultPolicy allows any address IsBlocked does not refuse.
func DefaultPolicy(ap netip.AddrPort) bool { return !IsBlocked(ap.Addr()) }

// NewClient returns an http.Client whose every connection, including each
// redirect hop and each address tried by Happy Eyeballs, passes `allow` at
// connect time.
func NewClient(allow Policy, timeout time.Duration) *http.Client {
	if allow == nil {
		allow = DefaultPolicy
	}
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	dialer := &net.Dialer{
		Timeout: 10 * time.Second,
		// Control runs after DNS resolution, immediately before connect(2),
		// with the literal IP:port. This is what defeats DNS rebinding.
		Control: func(network, address string, _ syscall.RawConn) error {
			ap, err := netip.ParseAddrPort(address)
			if err != nil {
				return fmt.Errorf("%w: unparseable dial address %q", ErrBlocked, address)
			}
			if !allow(ap) {
				return fmt.Errorf("%w: %s", ErrBlocked, ap)
			}
			return nil
		},
	}
	transport := &http.Transport{
		Proxy:                 nil, // an env proxy would make the proxy, not us, choose the IP
		DialContext:           dialer.DialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          100,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: timeout,
	}
	return &http.Client{
		Transport: transport,
		Timeout:   timeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) > MaxRedirects {
				return fmt.Errorf("%w: more than %d redirects", ErrBlocked, MaxRedirects)
			}
			// Re-check scheme/user-info per hop; the IP is re-checked by Control.
			_, err := checkShape(req.URL.String())
			return err
		},
	}
}

// Request is the `http.request` job payload.
type Request struct {
	URL            string            `json:"url"`
	Method         string            `json:"method"`
	Headers        map[string]string `json:"headers"`
	Body           []byte            `json:"body"`
	ExpectedStatus []int             `json:"expected_status"`
	TimeoutMS      int               `json:"timeout_ms"`
}

// AllowedHeaders is the header allow-list; anything else in the payload is
// dropped so a job cannot set Host, Authorization-like hop headers, etc.
var AllowedHeaders = map[string]bool{
	"Content-Type": true, "Accept": true, "User-Agent": true, "Idempotency-Key": true,
	"X-Request-Id": true,
}

// Response is what the handler records as the job result.
type Response struct {
	Status    int    `json:"status"`
	Body      []byte `json:"-"`
	Truncated bool   `json:"truncated"`
}

// ErrUnexpectedStatus marks a response outside expected_status (retryable
// for 5xx/429, decided by the caller).
var ErrUnexpectedStatus = errors.New("httpexec: unexpected status")

// Do executes a signed callback. signer may be nil (unsigned).
func Do(ctx context.Context, c *http.Client, r Request, signer *Signer, now time.Time) (Response, error) {
	u, err := checkShape(r.URL) // the IP is checked at connect time by the client policy
	if err != nil {
		return Response{}, err
	}
	method := r.Method
	if method == "" {
		method = http.MethodPost
	}
	if r.TimeoutMS > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, time.Duration(r.TimeoutMS)*time.Millisecond)
		defer cancel()
	}
	req, err := http.NewRequestWithContext(ctx, method, u.String(), bytes.NewReader(r.Body))
	if err != nil {
		return Response{}, err
	}
	for k, v := range r.Headers {
		if AllowedHeaders[http.CanonicalHeaderKey(k)] {
			req.Header.Set(k, v)
		}
	}
	if signer != nil {
		req.Header.Set(SignatureHeader, signer.Sign(now, r.Body))
	}
	resp, err := c.Do(req)
	if err != nil {
		return Response{}, err
	}
	defer func() { _ = resp.Body.Close() }() // read-only body; a close error changes nothing
	body, err := io.ReadAll(io.LimitReader(resp.Body, MaxResponseBytes+1))
	if err != nil {
		return Response{}, err
	}
	out := Response{Status: resp.StatusCode, Body: body}
	if len(body) > MaxResponseBytes {
		out.Body, out.Truncated = body[:MaxResponseBytes], true
	}
	expected := r.ExpectedStatus
	if len(expected) == 0 {
		expected = []int{200, 201, 202, 204}
	}
	for _, s := range expected {
		if s == resp.StatusCode {
			return out, nil
		}
	}
	return out, fmt.Errorf("%w: %d", ErrUnexpectedStatus, resp.StatusCode)
}
