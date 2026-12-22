//go:build integration

package rpc_test

import (
	"bytes"
	"net/http"
	"strings"
	"testing"
)

// cookieCall posts an empty Connect JSON request carrying an optional refresh
// cookie and returns the status plus any new refresh cookie value.
func cookieCall(t *testing.T, base, proc, token, refresh string) (int, string, bool) {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPost, base+proc, bytes.NewReader([]byte("{}")))
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if refresh != "" {
		req.AddCookie(&http.Cookie{Name: "kairos_refresh", Value: refresh})
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	for _, c := range resp.Cookies() {
		if c.Name == "kairos_refresh" {
			return resp.StatusCode, c.Value, true
		}
	}
	return resp.StatusCode, "", false
}

func signupCookie(t *testing.T, base, email string) string {
	t.Helper()
	body := `{"email":"` + email + `","password":"correct horse battery","tenantName":"Acme"}`
	req, _ := http.NewRequest(http.MethodPost, base+"/kairos.v1.AuthService/Signup", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	for _, c := range resp.Cookies() {
		if c.Name == "kairos_refresh" {
			if !c.HttpOnly || c.SameSite != http.SameSiteStrictMode || c.Path != "/kairos.v1.AuthService/" {
				t.Fatalf("refresh cookie attributes: %+v", c)
			}
			return c.Value
		}
	}
	t.Fatal("signup set no refresh cookie")
	return ""
}

func TestRefreshRotatesAndDetectsReuse(t *testing.T) {
	c, count := newAPI(t)
	first := signupCookie(t, c.base, "rotate@example.com")

	status, second, ok := cookieCall(t, c.base, "/kairos.v1.AuthService/Refresh", "", first)
	if status != http.StatusOK || !ok || second == "" || second == first {
		t.Fatalf("refresh: HTTP %d, rotated=%v", status, ok && second != first)
	}
	// The rotated cookie works once more.
	status, third, _ := cookieCall(t, c.base, "/kairos.v1.AuthService/Refresh", "", second)
	if status != http.StatusOK {
		t.Fatalf("second refresh: HTTP %d", status)
	}
	// Replaying the first (already rotated) token is treated as theft:
	// it fails and revokes every live session of that user.
	if status, _, _ := cookieCall(t, c.base, "/kairos.v1.AuthService/Refresh", "", first); status != http.StatusUnauthorized {
		t.Fatalf("reuse: want 401, got %d", status)
	}
	if status, _, _ := cookieCall(t, c.base, "/kairos.v1.AuthService/Refresh", "", third); status != http.StatusUnauthorized {
		t.Fatalf("after reuse the newest token must be revoked too, got %d", status)
	}
	if n := count(`SELECT count(*) FROM refresh_tokens WHERE revoked_at IS NULL`); n != 0 {
		t.Fatalf("%d refresh tokens still live after reuse detection", n)
	}
	// Both replays (the rotated token, then the swept one) are audited.
	if n := count(`SELECT count(*) FROM audit_log WHERE action = 'session.refresh_reuse'`); n != 2 {
		t.Fatalf("reuse audit rows = %d, want 2", n)
	}
}

func TestRefreshWithoutCookieIsUnauthenticated(t *testing.T) {
	c, _ := newAPI(t)
	if status, _, _ := cookieCall(t, c.base, "/kairos.v1.AuthService/Refresh", "", ""); status != http.StatusUnauthorized {
		t.Fatalf("want 401, got %d", status)
	}
	if status, _, _ := cookieCall(t, c.base, "/kairos.v1.AuthService/Refresh", "", "not-a-real-token"); status != http.StatusUnauthorized {
		t.Fatalf("unknown token: want 401, got %d", status)
	}
}

func TestLogoutRevokesRefreshToken(t *testing.T) {
	c, count := newAPI(t)
	refresh := signupCookie(t, c.base, "logout@example.com")
	access := c.ok("/kairos.v1.AuthService/Login", "", map[string]any{
		"email": "logout@example.com", "password": "correct horse battery"})["accessToken"].(string)
	status, cleared, ok := cookieCall(t, c.base, "/kairos.v1.AuthService/Logout", access, refresh)
	if status != http.StatusOK || !ok || cleared != "" {
		t.Fatalf("logout: HTTP %d, cookie cleared=%v", status, ok && cleared == "")
	}
	if status, _, _ := cookieCall(t, c.base, "/kairos.v1.AuthService/Refresh", "", refresh); status != http.StatusUnauthorized {
		t.Fatalf("refresh after logout: want 401, got %d", status)
	}
	if n := count(`SELECT count(*) FROM audit_log WHERE action = 'session.logout'`); n != 1 {
		t.Fatalf("logout audit rows = %d, want 1", n)
	}
	// Logout needs an access token.
	if status, _, _ := cookieCall(t, c.base, "/kairos.v1.AuthService/Logout", "", refresh); status != http.StatusUnauthorized {
		t.Fatalf("anonymous logout: want 401, got %d", status)
	}
}
