package auth

import (
	"encoding/base64"
	"errors"
	"strings"
	"testing"
	"time"
)

// Cheap parameters keep the suite fast; production uses DefaultParams.
var fast = Params{MemoryKiB: 64, Time: 1, Threads: 1, SaltLen: 16, KeyLen: 32}

func TestHashVerify(t *testing.T) {
	h, err := Hash("correct horse", fast)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(h, "$argon2id$v=19$m=64,t=1,p=1$") {
		t.Fatalf("unexpected encoding %q", h)
	}
	if err := Verify("correct horse", h); err != nil {
		t.Fatalf("Verify(correct) = %v", err)
	}
	if err := Verify("wrong", h); !errors.Is(err, ErrMismatch) {
		t.Fatalf("Verify(wrong) = %v, want ErrMismatch", err)
	}
	h2, _ := Hash("correct horse", fast)
	if h == h2 {
		t.Fatal("two hashes of one secret are identical: salt is not random")
	}
}

func TestDefaultParamsWork(t *testing.T) {
	h, err := Hash("pw", DefaultParams)
	if err != nil || Verify("pw", h) != nil || !strings.Contains(h, "m=19456,t=2,p=1") {
		t.Fatalf("default params: %q %v", h, err)
	}
}

func TestVerifyRejectsMalformed(t *testing.T) {
	for _, h := range []string{"", "plain", "$bcrypt$x$y$z$w", "$argon2id$v=18$m=64,t=1,p=1$c2FsdA$aGFzaA",
		"$argon2id$v=19$garbage$c2FsdA$aGFzaA", "$argon2id$v=19$m=64,t=1,p=1$!!$aGFzaA", "$argon2id$v=19$m=64,t=1,p=1$c2FsdA$"} {
		if err := Verify("x", h); err == nil {
			t.Errorf("Verify accepted malformed hash %q", h)
		}
	}
}

func TestAPIKeyRoundTrip(t *testing.T) {
	for scope, want := range map[Scope]string{ScopeFull: "kr_live_", ScopeWorker: "kr_wkr_", ScopeIngest: "kr_ing_"} {
		full, prefix, err := NewAPIKey(scope)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasPrefix(full, prefix+"_") || !strings.HasPrefix(prefix, want) {
			t.Fatalf("key %q / prefix %q", full, prefix)
		}
		p, s, err := ParseAPIKey(full)
		if err != nil || p != prefix || s != scope {
			t.Fatalf("ParseAPIKey(%q) = %q,%q,%v", full, p, s, err)
		}
	}
	if _, _, err := NewAPIKey("root"); err == nil {
		t.Fatal("unknown scope accepted")
	}
}

func TestParseAPIKeyRejects(t *testing.T) {
	good, _, _ := NewAPIKey(ScopeFull)
	for _, k := range []string{"", "sk-ant-xyz", "kr_live_", "kr_live_zzzzzzzz_" + strings.Repeat("a", 64),
		"kr_live_12345678_" + strings.Repeat("a", 63), good + "x", strings.Replace(good, "_", "-", 2)} {
		if _, _, err := ParseAPIKey(k); err == nil {
			t.Errorf("ParseAPIKey accepted %q", k)
		}
	}
}

func TestScopeAllows(t *testing.T) {
	cases := []struct {
		s    Scope
		proc string
		want bool
	}{
		{ScopeFull, "/kairos.v1.QueueService/CreateQueue", true},
		{ScopeWorker, "/kairos.v1.WorkerService/Poll", true},
		{ScopeWorker, "/kairos.v1.JobService/CancelJob", false},
		{ScopeWorker, "/kairos.v1.ClusterService/ListNodes", true},
		{ScopeWorker, "/kairos.v1.ClusterService/ListPartitions", false},
		{ScopeIngest, "/kairos.v1.KnowledgeService/UpsertDocument", true},
		{ScopeIngest, "/kairos.v1.KnowledgeService/DeleteDocument", false},
		{"bogus", "/kairos.v1.WorkerService/Poll", false},
	}
	for _, c := range cases {
		if got := ScopeAllows(c.s, c.proc); got != c.want {
			t.Errorf("ScopeAllows(%s, %s) = %v", c.s, c.proc, got)
		}
	}
}

func TestRoles(t *testing.T) {
	if !RoleAdmin.AtLeast(RoleOperator) || RoleViewer.AtLeast(RoleDeveloper) {
		t.Fatal("role ordering wrong")
	}
	for _, r := range []Role{RoleViewer, RoleDeveloper, RoleOperator, RoleAdmin} {
		if got, err := ParseRole(r.String()); err != nil || got != r {
			t.Fatalf("role round trip %v", r)
		}
	}
	if _, err := ParseRole("root"); err == nil {
		t.Fatal("unknown role accepted")
	}
}

var key = []byte("0123456789abcdef0123456789abcdef")

func TestTokenRoundTripAndExpiry(t *testing.T) {
	s, err := NewSigner(key)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC)
	tok, exp, err := s.Issue("user-1", "tenant-1", RoleOperator, now)
	if err != nil || !exp.Equal(now.Add(AccessTTL)) {
		t.Fatal(err)
	}
	c, err := s.Parse(tok, now.Add(time.Minute))
	if err != nil || c.Subject != "user-1" || c.TenantID != "tenant-1" || c.Role != "operator" {
		t.Fatalf("claims %+v, %v", c, err)
	}
	if _, err := s.Parse(tok, now.Add(AccessTTL+time.Second)); err == nil {
		t.Fatal("expired token accepted")
	}
	other, _ := NewSigner([]byte("ffffffffffffffffffffffffffffffff"))
	if _, err := other.Parse(tok, now); err == nil {
		t.Fatal("token verified with the wrong key")
	}
	if _, err := NewSigner([]byte("short")); err == nil {
		t.Fatal("short signing key accepted")
	}
}

// The classic JWT attack: change the header to alg "none" and drop the signature.
func TestTokenRejectsAlgNone(t *testing.T) {
	s, _ := NewSigner(key)
	now := time.Now()
	tok, _, _ := s.Issue("u", "t", RoleAdmin, now)
	parts := strings.Split(tok, ".")
	none := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"none","typ":"JWT"}`))
	if _, err := s.Parse(none+"."+parts[1]+".", now); err == nil {
		t.Fatal("alg=none token accepted")
	}
}
