package httpexec

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"
)

// SSRF table (architecture §6.8): every encoding of an internal address must be refused.
func TestIsBlockedTable(t *testing.T) {
	blocked := []string{
		"127.0.0.1", "127.255.255.254", "10.1.2.3", "172.16.0.1", "172.31.255.255", "192.168.1.1",
		"169.254.169.254",               // cloud metadata
		"100.64.0.1", "100.127.255.255", // CGNAT
		"0.0.0.0", "255.255.255.255", "224.0.0.1", "240.0.0.1",
		"::", "::1", "fe80::1", "fc00::1", "fd12:3456::1", "ff02::1",
		"::ffff:127.0.0.1", "::ffff:169.254.169.254", "::ffff:10.0.0.1", // IPv4-mapped
		"64:ff9b::7f00:1", // NAT64 of 127.0.0.1
		"2002:7f00:1::1",  // 6to4 of 127.0.0.1
	}
	for _, s := range blocked {
		if !IsBlocked(netip.MustParseAddr(s)) {
			t.Errorf("%s should be blocked", s)
		}
	}
	allowed := []string{"1.1.1.1", "8.8.8.8", "100.63.255.255", "100.128.0.0", "172.32.0.1", "2606:4700::1111"}
	for _, s := range allowed {
		if IsBlocked(netip.MustParseAddr(s)) {
			t.Errorf("%s should be allowed", s)
		}
	}
}

func TestValidateURLTable(t *testing.T) {
	bad := []string{
		"ftp://example.com/x",
		"file:///etc/passwd",
		"gopher://example.com",
		"http://user:pass@example.com/",
		"http:///nohost",
		"http://127.0.0.1/",
		"http://[::1]/",
		"http://[::ffff:127.0.0.1]/",
		"http://2130706433/", // decimal 127.0.0.1
		"http://0177.0.0.1/", // octal
		"http://0x7f.0.0.1/", // hex
		"http://0x7f000001/", // single hex
		"http://127.1/",      // short form
		"http://169.254.169.254/latest/meta-data/",
	}
	for _, u := range bad {
		if _, err := ValidateURL(u); !errors.Is(err, ErrBlocked) {
			t.Errorf("ValidateURL(%q) = %v, want ErrBlocked", u, err)
		}
	}
	for _, u := range []string{"https://example.com/hook", "http://hooks.example.co.uk:8080/x?y=1", "https://1.1.1.1/"} {
		if _, err := ValidateURL(u); err != nil {
			t.Errorf("ValidateURL(%q) = %v, want ok", u, err)
		}
	}
}

// A DNS name that resolves to loopback passes URL validation (it is just a
// name) and must be stopped at connect time by the dialer's Control hook.
func TestDialTimeBlocksNameResolvingToLoopback(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		t.Error("request reached a loopback server")
	}))
	defer srv.Close()
	port := srv.URL[strings.LastIndex(srv.URL, ":"):]

	c := NewClient(nil, 5*time.Second)
	_, err := Do(context.Background(), c, Request{URL: "http://localhost" + port + "/"}, nil, time.Now())
	if !errors.Is(err, ErrBlocked) || !strings.Contains(err.Error(), "127.0.0.1"+port) && !strings.Contains(err.Error(), "[::1]"+port) {
		t.Fatalf("err = %v, want ErrBlocked from the dialer naming the resolved loopback address", err)
	}
}

// Redirect from an allowed server to a forbidden one is refused per hop.
func TestRedirectToPrivateBlocked(t *testing.T) {
	internal := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		t.Error("redirect reached the internal server")
	}))
	defer internal.Close()
	publicHit := false
	public := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		publicHit = true
		http.Redirect(w, r, internal.URL+"/admin", http.StatusFound)
	}))
	defer public.Close()

	publicAP := netip.MustParseAddrPort(strings.TrimPrefix(public.URL, "http://"))
	onlyPublic := func(ap netip.AddrPort) bool { return ap == publicAP }
	c := NewClient(onlyPublic, 5*time.Second)
	_, err := Do(context.Background(), c, Request{URL: public.URL + "/"}, nil, time.Now())
	if !errors.Is(err, ErrBlocked) {
		t.Fatalf("err = %v, want ErrBlocked on redirect hop", err)
	}
	internalAddr := strings.TrimPrefix(internal.URL, "http://")
	if !publicHit || !strings.Contains(err.Error(), internalAddr) {
		t.Fatalf("blocked at the wrong hop (publicHit=%v, err=%v); want the block on %s", publicHit, err, internalAddr)
	}
}

func TestRedirectLimitAndSchemeChange(t *testing.T) {
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/loop":
			http.Redirect(w, r, srv.URL+"/loop", http.StatusFound)
		case "/ftp":
			http.Redirect(w, r, "ftp://example.com/", http.StatusFound)
		}
	}))
	defer srv.Close()
	ap := netip.MustParseAddrPort(strings.TrimPrefix(srv.URL, "http://"))
	c := NewClient(func(x netip.AddrPort) bool { return x == ap }, 5*time.Second)

	for path, want := range map[string]string{"/loop": "more than 3 redirects", "/ftp": "scheme \"ftp\" not allowed"} {
		_, err := Do(context.Background(), c, Request{URL: srv.URL + path}, nil, time.Now())
		if !errors.Is(err, ErrBlocked) || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: err = %v, want ErrBlocked containing %q", path, err, want)
		}
	}
}

func TestResponseCapHeadersAndSignature(t *testing.T) {
	secret := []byte("whsec_test_secret")
	var gotSig, gotHost, gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotSig, gotHost, gotAuth = r.Header.Get(SignatureHeader), r.Header.Get("X-Forwarded-Host"), r.Header.Get("Authorization")
		_, _ = w.Write(make([]byte, MaxResponseBytes+500))
	}))
	defer srv.Close()
	ap := netip.MustParseAddrPort(strings.TrimPrefix(srv.URL, "http://"))
	c := NewClient(func(x netip.AddrPort) bool { return x == ap }, 5*time.Second)

	now := time.Now()
	body := []byte(`{"order":"o_781"}`)
	resp, err := Do(context.Background(), c, Request{
		URL: srv.URL, Body: body,
		Headers: map[string]string{"X-Forwarded-Host": "evil", "Authorization": "Bearer x", "Content-Type": "application/json"},
	}, NewSigner(secret), now)
	if err != nil {
		t.Fatal(err)
	}
	if !resp.Truncated || len(resp.Body) != MaxResponseBytes {
		t.Errorf("response not capped: len=%d truncated=%v", len(resp.Body), resp.Truncated)
	}
	if gotHost != "" || gotAuth != "" {
		t.Errorf("non-allow-listed headers forwarded: host=%q auth=%q", gotHost, gotAuth)
	}
	if err := Verify(gotSig, body, [][]byte{secret}, now); err != nil {
		t.Errorf("receiver could not verify signature %q: %v", gotSig, err)
	}
}

// Test vector computed independently with:
//
//	printf '%s' '1767225600.{"order":"o_781"}' | openssl dgst -sha256 -hmac 'whsec_test_secret'
func TestHMACVector(t *testing.T) {
	now := time.Unix(1767225600, 0)
	got := NewSigner([]byte("whsec_test_secret")).Sign(now, []byte(`{"order":"o_781"}`))
	want := "t=1767225600,v1=f5e5358770947526c501794d77fff1f531a9f4d2939fdc96ac715ea181f93571"
	if got != want {
		t.Fatalf("Sign = %s\nwant   %s", got, want)
	}
}

func TestVerifyFailures(t *testing.T) {
	secret, old := []byte("new"), []byte("old")
	now := time.Unix(1767225600, 0)
	body := []byte("payload")
	hdr := NewSigner(old).Sign(now, body)

	if err := Verify(hdr, body, [][]byte{secret, old}, now); err != nil {
		t.Errorf("rotation overlap: %v", err)
	}
	if err := Verify(hdr, body, [][]byte{secret}, now); !errors.Is(err, ErrSignatureMismatch) {
		t.Errorf("retired secret: %v", err)
	}
	if err := Verify(hdr, []byte("tampered"), [][]byte{old}, now); !errors.Is(err, ErrSignatureMismatch) {
		t.Errorf("tampered body: %v", err)
	}
	if err := Verify(hdr, body, [][]byte{old}, now.Add(6*time.Minute)); !errors.Is(err, ErrSignatureExpired) {
		t.Errorf("stale timestamp: %v", err)
	}
	for _, h := range []string{"", "t=abc,v1=00", "v1=00", "t=1767225600", "t=1767225600,v1=zz", "garbage"} {
		if err := Verify(h, body, [][]byte{old}, now); !errors.Is(err, ErrBadSignatureHeader) {
			t.Errorf("header %q: %v", h, err)
		}
	}
}
