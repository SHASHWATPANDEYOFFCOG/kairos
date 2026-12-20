package callback

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"sync/atomic"
	"testing"
	"time"

	"github.com/shashwatpandeyoffcog/kairos/internal/httpexec"
	kairos "github.com/shashwatpandeyoffcog/kairos/sdk/go"
)

func allowAll(netip.AddrPort) bool { return true }

func TestDecodeValidation(t *testing.T) {
	bad := []map[string]any{
		{},
		{"url": "https://x.example", "method": "TRACE"},
		{"url": "https://x.example", "headers": map[string]any{"A": 1.0}},
		{"url": "https://x.example", "expected_status": []any{99.0}},
		{"url": "https://x.example", "expected_status": []any{200.5}},
		{"url": "https://x.example", "timeout_ms": 0.0},
		{"url": "https://x.example", "timeout_ms": 400000.0},
	}
	for i, p := range bad {
		if _, err := Decode(p); err == nil {
			t.Errorf("case %d: %v accepted", i, p)
		}
	}
	r, err := Decode(map[string]any{"url": "https://x.example/h", "body": map[string]any{"a": 1.0}, "expected_status": []any{200.0, 409.0}, "timeout_ms": 1500.0})
	if err != nil {
		t.Fatal(err)
	}
	if string(r.Body) != `{"a":1}` || r.Headers["Content-Type"] != "application/json" || len(r.ExpectedStatus) != 2 || r.TimeoutMS != 1500 {
		t.Fatalf("decoded %+v", r)
	}
	r, _ = Decode(map[string]any{"url": "https://x.example/h", "body": "raw text"})
	if string(r.Body) != "raw text" || r.Headers["Content-Type"] != "" {
		t.Fatalf("string body: %+v", r)
	}
}

func TestRetryable(t *testing.T) {
	unexpected := fmt.Errorf("%w: x", httpexec.ErrUnexpectedStatus)
	cases := []struct {
		status int
		err    error
		want   bool
	}{
		{0, fmt.Errorf("%w: 10.0.0.1:80", httpexec.ErrBlocked), false},
		{0, errors.New("dial tcp: connection refused"), true},
		{500, unexpected, true},
		{503, unexpected, true},
		{429, unexpected, true},
		{408, unexpected, true},
		{400, unexpected, false},
		{404, unexpected, false},
		{410, unexpected, false},
	}
	for _, c := range cases {
		if got := Retryable(c.status, c.err); got != c.want {
			t.Errorf("Retryable(%d, %v) = %v, want %v", c.status, c.err, got, c.want)
		}
	}
}

func TestHandleSignsAndSetsIdempotencyKey(t *testing.T) {
	secret := []byte("0123456789abcdef0123456789abcdef")
	var gotSig, gotKey, gotBody atomic.Value
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		gotBody.Store(string(b))
		gotSig.Store(r.Header.Get(httpexec.SignatureHeader))
		gotKey.Store(r.Header.Get("Idempotency-Key"))
		if r.Header.Get("Authorization") != "" {
			w.WriteHeader(http.StatusTeapot) // a payload must not be able to set this
			return
		}
		w.WriteHeader(http.StatusAccepted)
	}))
	defer srv.Close()

	h := &Handler{Client: httpexec.NewClient(allowAll, 5*time.Second), Secrets: Static(secret)}
	res, err := h.Handle(context.Background(), &kairos.Task{JobID: "job-1", Payload: map[string]any{
		"url": srv.URL + "/hook", "body": map[string]any{"invoice": "inv_42"},
		"headers": map[string]any{"Authorization": "Bearer stolen", "X-Request-Id": "r1"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if res.(Result).Status != http.StatusAccepted {
		t.Fatalf("result %+v", res)
	}
	if gotKey.Load() != "job-1" {
		t.Fatalf("Idempotency-Key = %v, want the job id", gotKey.Load())
	}
	body := []byte(gotBody.Load().(string))
	if err := httpexec.Verify(gotSig.Load().(string), body, [][]byte{secret}, time.Now()); err != nil {
		t.Fatalf("receiver could not verify signature %q: %v", gotSig.Load(), err)
	}
	if err := httpexec.Verify(gotSig.Load().(string), body, [][]byte{[]byte("wrong")}, time.Now()); err == nil {
		t.Fatal("signature verified with the wrong secret")
	}
}

func TestHandleClassifiesFailures(t *testing.T) {
	status := atomic.Int32{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(int(status.Load())) }))
	defer srv.Close()
	h := &Handler{Client: httpexec.NewClient(allowAll, 5*time.Second)}
	task := &kairos.Task{JobID: "j", Payload: map[string]any{"url": srv.URL}}

	status.Store(503)
	if _, err := h.Handle(context.Background(), task); err == nil || kairos.IsPermanent(err) {
		t.Fatalf("503 should be retryable, got %v", err)
	}
	status.Store(422)
	if _, err := h.Handle(context.Background(), task); err == nil || !kairos.IsPermanent(err) {
		t.Fatalf("422 should be permanent, got %v", err)
	}
	// With the real policy, loopback is refused at connect time: permanent.
	strict := New(nil, 5*time.Second)
	_, err := strict.Handle(context.Background(), task)
	if !errors.Is(err, httpexec.ErrBlocked) || !kairos.IsPermanent(err) {
		t.Fatalf("loopback callback should be blocked permanently, got %v", err)
	}
	// Malformed payloads never retry.
	if _, err := h.Handle(context.Background(), &kairos.Task{Payload: map[string]any{}}); !kairos.IsPermanent(err) {
		t.Fatalf("missing url should be permanent, got %v", err)
	}
}

func TestCachedKeepsLastGoodSecret(t *testing.T) {
	calls := 0
	c := &Cached{TTL: time.Nanosecond, Fetch: func(context.Context) ([]byte, error) {
		calls++
		if calls > 1 {
			return nil, errors.New("server down")
		}
		return []byte("s1"), nil
	}}
	for i := 0; i < 3; i++ {
		s, err := c.Current(context.Background())
		if err != nil || string(s) != "s1" {
			t.Fatalf("call %d: %q %v", i, s, err)
		}
		time.Sleep(time.Millisecond)
	}
	if calls < 2 {
		t.Fatalf("expected refresh attempts, got %d", calls)
	}
}
