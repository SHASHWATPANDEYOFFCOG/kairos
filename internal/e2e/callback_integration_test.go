//go:build integration

package e2e

import (
	"context"
	"encoding/hex"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/types/known/structpb"

	"github.com/shashwatpandeyoffcog/kairos/internal/callback"
	v1 "github.com/shashwatpandeyoffcog/kairos/internal/gen/kairos/v1"
	"github.com/shashwatpandeyoffcog/kairos/internal/httpexec"
	kairos "github.com/shashwatpandeyoffcog/kairos/sdk/go"
)

// An http.request job goes enqueue -> scheduler -> kairos-worker handler ->
// signed callback, and the receiver verifies the signature with the secret
// the admin got from RotateSigningSecret. After a second rotation the worker
// signs with the new secret while the old one stays valid in its overlap window.
func TestHTTPCallbackSignedWithRotatedSecret(t *testing.T) {
	e := newEnv(t)
	n := e.startNode("node-a")
	e.waitOwned(n)
	ten := e.newTenant(n, "a@example.com", map[string]int32{"callbacks": 1})
	ctx := context.Background()

	// No secret yet: the worker key sees an empty secret.
	wk := kairos.NewClient(n.srv.URL, ten.workerKey, nil)
	if r, err := wk.Workers.GetSigningSecret(ctx, &v1.GetSigningSecretRequest{}); err != nil || r.GetSecret() != "" {
		t.Fatalf("before rotation: %v %v", r, err)
	}
	rot1, err := ten.admin.Auth.RotateSigningSecret(ctx, &v1.RotateSigningSecretRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if rot1.GetPreviousExpiresAt() != nil || len(rot1.GetSecret()) != 64 {
		t.Fatalf("first rotation: %v", rot1)
	}
	secret1, _ := hex.DecodeString(rot1.GetSecret())
	var accept atomic.Pointer[[]byte] // the secret the receiver accepts; read on the server goroutine
	accept.Store(&secret1)

	got := make(chan error, 4)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		got <- httpexec.Verify(r.Header.Get(httpexec.SignatureHeader), body, [][]byte{*accept.Load()}, time.Now())
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()

	// The real handler with the server-backed secret cache. Only the SSRF policy is
	// loosened, because the test receiver listens on loopback.
	h := &callback.Handler{
		Client: httpexec.NewClient(func(netip.AddrPort) bool { return true }, 5*time.Second),
		Secrets: &callback.Cached{TTL: time.Millisecond, Fetch: func(ctx context.Context) ([]byte, error) {
			r, err := wk.Workers.GetSigningSecret(ctx, &v1.GetSigningSecretRequest{})
			if err != nil {
				return nil, err
			}
			return hex.DecodeString(r.GetSecret())
		}},
	}
	stop := runWorker(t, n.srv.URL, ten.workerKey, []string{"callbacks"}, map[string]kairos.Handler{callback.Kind: h.Handle})
	defer stop()

	payload := func() *v1.EnqueueRequest {
		p, _ := structpb.NewStruct(map[string]any{"url": srv.URL + "/hooks/settled", "body": map[string]any{"invoice": "inv_42"}})
		return &v1.EnqueueRequest{Queue: "callbacks", Kind: callback.Kind, Payload: p}
	}
	job := enqueue(t, ten.admin, payload()).GetJob().GetId()
	select {
	case err := <-got:
		if err != nil {
			t.Fatalf("receiver rejected signature: %v", err)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("callback never arrived")
	}
	e.waitState(ten.admin, job, v1.JobState_JOB_STATE_SUCCEEDED, 10*time.Second)

	// Rotate: the old secret gets a 24 h overlap window and the worker switches to the new one.
	rot2, err := ten.admin.Auth.RotateSigningSecret(ctx, &v1.RotateSigningSecretRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if until := time.Until(rot2.GetPreviousExpiresAt().AsTime()); until < 23*time.Hour || until > 25*time.Hour {
		t.Fatalf("overlap window ends in %v, want ~24h", until)
	}
	secret2, _ := hex.DecodeString(rot2.GetSecret())
	time.Sleep(5 * time.Millisecond) // past the cache TTL
	accept.Store(&secret2)           // the receiver now accepts only the new secret
	job2 := enqueue(t, ten.admin, payload()).GetJob().GetId()
	select {
	case err := <-got:
		if err != nil {
			t.Fatalf("after rotation the worker still signed with the old secret: %v", err)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("second callback never arrived")
	}
	e.waitState(ten.admin, job2, v1.JobState_JOB_STATE_SUCCEEDED, 10*time.Second)

	// Developers cannot read secrets; neither can unauthenticated callers.
	if _, err := kairos.NewClient(n.srv.URL, "", nil).Workers.GetSigningSecret(ctx, &v1.GetSigningSecretRequest{}); connect.CodeOf(err) != connect.CodeUnauthenticated {
		t.Fatalf("anonymous GetSigningSecret: %v", err)
	}
	t.Logf("two signed callbacks delivered across a rotation")
}
