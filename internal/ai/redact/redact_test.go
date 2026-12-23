package redact

import (
	"encoding/json"
	"strings"
	"testing"

	"pgregory.net/rapid"
)

func TestTextTable(t *testing.T) {
	cases := []struct{ in, mustNotContain string }{
		{"key sk-ant-api03-abcdefghijklmnopqrstuvwxyz used", "sk-ant-api03"},
		{"aws AKIAIOSFODNN7EXAMPLE leaked", "AKIAIOSFODNN7EXAMPLE"},
		{"auth eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0In0.dozjgNryP4J3jVmNHl0w5N_XgL0n3I9PlFUP0THsR8U", "eyJzdWIi"},
		{"Authorization: Bearer abcdef123456789", "abcdef123456789"},
		{"connecting with password=hunter2 to db", "hunter2"},
		{`config {"api_key": "zzz-very-secret"}`, "zzz-very-secret"},
		{"postgres://kairos:s3cr3t@db:5432/kairos", "s3cr3t"},
		{"mail alice@example.com about it", "alice@example.com"},
		{"card 4111 1111 1111 1111 declined", "4111 1111 1111 1111"},
		{"card 4111-1111-1111-1111 declined", "4111-1111-1111-1111"},
		{"api key kr_live_9d2e_abcdef", "kr_live_9d2e_abcdef"},
	}
	for _, c := range cases {
		got, n := Text(c.in)
		if strings.Contains(got, c.mustNotContain) || n == 0 {
			t.Errorf("Text(%q) = %q (n=%d), still contains %q", c.in, got, n, c.mustNotContain)
		}
	}
	// Non-Luhn digit runs (order numbers) survive.
	if got, _ := Text("order 1234567890123 shipped"); !strings.Contains(got, "1234567890123") {
		t.Errorf("non-Luhn number was redacted: %q", got)
	}
}

func TestPayloadAllowList(t *testing.T) {
	p := map[string]any{
		"order":    "o_781",
		"card":     "4111111111111111",
		"customer": map[string]any{"country": "IN", "email": "bob@example.com", "note": "pwd=abc123"},
	}
	got := Payload(p, []string{"order", "customer.country", "customer.note", "missing.field"}, false)
	if got["order"] != "o_781" || got["card"] != nil {
		t.Errorf("allow-list not applied: %v", got)
	}
	cust := got["customer"].(map[string]any)
	if cust["country"] != "IN" || cust["email"] != nil {
		t.Errorf("nested allow-list wrong: %v", cust)
	}
	if strings.Contains(cust["note"].(string), "abc123") {
		t.Errorf("allowed string not scrubbed: %v", cust["note"])
	}
	if len(Payload(p, []string{"order"}, true)) != 0 {
		t.Error("payload_sensitive job contributed content")
	}
	if len(Payload(p, nil, false)) != 0 {
		t.Error("default (empty allow-list) must send nothing")
	}
}

// Property (architecture §13): every seeded secret is removed, wherever it lands in
// surrounding noise.
func TestSeededSecretsRemoved(t *testing.T) {
	gens := []func(*rapid.T) string{
		func(t *rapid.T) string { return "sk-" + rapid.StringMatching(`[A-Za-z0-9]{20,40}`).Draw(t, "sk") },
		func(t *rapid.T) string { return "AKIA" + rapid.StringMatching(`[0-9A-Z]{16}`).Draw(t, "akia") },
		func(t *rapid.T) string {
			return "password=" + rapid.StringMatching(`[A-Za-z0-9!#%]{6,20}`).Draw(t, "pw")
		},
		func(t *rapid.T) string {
			return rapid.StringMatching(`[a-z]{3,10}`).Draw(t, "user") + "@" + rapid.StringMatching(`[a-z]{3,10}`).Draw(t, "dom") + ".com"
		},
		func(t *rapid.T) string { return luhnNumber(t) },
	}
	rapid.Check(t, func(t *rapid.T) {
		secret := gens[rapid.IntRange(0, len(gens)-1).Draw(t, "kind")](t)
		pre := rapid.StringMatching(`[a-z ]{0,30}`).Draw(t, "pre")
		post := rapid.StringMatching(`[a-z ]{0,30}`).Draw(t, "post")
		in := pre + " " + secret + " " + post
		out, _ := Text(in)
		if strings.Contains(out, secret) {
			t.Fatalf("secret %q survived: %q", secret, out)
		}
	})
}

func luhnNumber(t *rapid.T) string {
	digits := []byte(rapid.StringMatching(`4[0-9]{14}`).Draw(t, "card"))
	for c := byte('0'); c <= '9'; c++ {
		if luhn(string(append(digits, c))) {
			return string(append(digits, c))
		}
	}
	panic("unreachable: some check digit always satisfies Luhn")
}

// Secrets nested in arrays and objects under an allowed field are still scrubbed;
// non-string scalars pass through unchanged.
func TestPayloadScrubsNested(t *testing.T) {
	p := map[string]any{
		"items": []any{"token=abc12345", map[string]any{"contact": "carol@example.com", "qty": 3.0}, true},
		"order": map[string]any{"id": 42.0},
	}
	got := Payload(p, []string{"items", "order.id.deeper"}, false)
	items := got["items"].([]any)
	if strings.Contains(items[0].(string), "abc12345") {
		t.Errorf("secret in array survived: %v", items[0])
	}
	inner := items[1].(map[string]any)
	if strings.Contains(inner["contact"].(string), "carol@") || inner["qty"] != 3.0 || items[2] != true {
		t.Errorf("nested scrub wrong: %v", items)
	}
	if _, ok := got["order"]; ok {
		t.Errorf("path through a non-object must select nothing: %v", got)
	}
}

func TestUUIDsSurvive(t *testing.T) {
	// 4111-1111-1111-1111 is Luhn-valid; inside a UUID it is an id, not a card.
	in := "see job 41111111-1111-1111-1111-111111111111 and card 4111 1111 1111 1111"
	out, n := Text(in)
	if n != 1 || out != "see job 41111111-1111-1111-1111-111111111111 and card [REDACTED:card]" {
		t.Fatalf("got %q (%d)", out, n)
	}
}

// JSON encoders escape '<' as \u003c. Redaction must not eat the escape, or
// the tool result it protects stops being valid JSON (and loses data).
func TestJSONEscapesSurvive(t *testing.T) {
	in, _ := json.Marshal(map[string]any{
		"error": "smtp: 550 5.1.1 <closed044@example.org>: rejected",
		"log":   "line one\ntoken=abcdef123456 used",
		"inner": `{"api_key": "sk_live_secret_value"}`,
	})
	out, n := Text(string(in))
	var v map[string]string
	if err := json.Unmarshal([]byte(out), &v); err != nil {
		t.Fatalf("redacted JSON no longer parses: %v\n%s", err, out)
	}
	if n != 3 {
		t.Errorf("redactions = %d, want 3: %s", n, out)
	}
	if v["error"] != "smtp: 550 5.1.1 <[REDACTED:email]>: rejected" {
		t.Errorf("error = %q", v["error"])
	}
	if strings.Contains(out, "abcdef123456") || strings.Contains(out, "sk_live_secret_value") {
		t.Errorf("secret survived: %s", out)
	}
}
