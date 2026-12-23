package fingerprint

import (
	"fmt"
	"testing"

	"pgregory.net/rapid"
)

func TestNormalizeTable(t *testing.T) {
	cases := []struct{ in, want string }{
		{"pq: deadlock detected", "pq: deadlock detected"},
		{"ERROR: could not serialize access due to concurrent update (SQLSTATE 40001)", "error: could not serialize access due to concurrent update (sqlstate <n>)"},
		{`job 0193f1aa-2b3c-7d4e-8f90-123456789abc failed after 3 attempts`, "job <uuid> failed after <n> attempts"},
		{`POST https://api.stripe.com/v1/charges/ch_123?x=1 returned 502`, "post https://api.stripe.com/<path> returned <n>"},
		{`dial tcp 10.0.3.7:5432: connect: connection refused`, "dial tcp <ip>: connect: connection refused"},
		{`key "receipt-o_781" already exists`, "key <str> already exists"},
		{"at 2026-03-08T07:00:00Z timeout\nstack line 1\nstack line 2", "at <ts> timeout"},
		{"   lots    of\t space  ", "lots of space"},
		{"checksum deadbeefcafebabe mismatch", "checksum <hex> mismatch"},
		{"smtp: 550 5.1.1 <closed232@example.org>: recipient address rejected", "smtp: <n> <n>.<n> <<email>>: recipient address rejected"},
		{"customer cus_0232 has no default payment method", "customer <id> has no default payment method"},
		{"payments: card_declined: insufficient_funds", "payments: card_declined: insufficient_funds"},
	}
	for _, c := range cases {
		if got := Normalize(c.in); got != c.want {
			t.Errorf("Normalize(%q)\n got %q\nwant %q", c.in, got, c.want)
		}
	}
}

func TestOfDistinguishesKind(t *testing.T) {
	if Of("a", "x") == Of("b", "x") {
		t.Fatal("kind must be part of the fingerprint")
	}
	if len(Of("a", "x")) != 64 {
		t.Fatal("want hex sha256")
	}
}

// Property (architecture §13): the fingerprint is stable when IDs, numbers, IPs and
// quoted values in the error change.
func TestStableUnderSubstitution(t *testing.T) {
	templates := []string{
		"job %s failed: dial tcp %s: i/o timeout after %d ms (key %q)",
		"%[1]s: deadlock detected while updating %[3]d rows from %[2]s, value %[4]q",
	}
	rapid.Check(t, func(t *rapid.T) {
		tpl := templates[rapid.IntRange(0, len(templates)-1).Draw(t, "tpl")]
		gen := func(label string) string {
			u := fmt.Sprintf("%08x-%04x-%04x-%04x-%012x",
				rapid.Uint32().Draw(t, label+"u1"), rapid.Uint16().Draw(t, label+"u2"),
				rapid.Uint16().Draw(t, label+"u3"), rapid.Uint16().Draw(t, label+"u4"),
				rapid.Uint64Range(0, 1<<48-1).Draw(t, label+"u5"))
			ip := fmt.Sprintf("%d.%d.%d.%d:%d", rapid.IntRange(1, 255).Draw(t, label+"a"), rapid.IntRange(0, 255).Draw(t, label+"b"),
				rapid.IntRange(0, 255).Draw(t, label+"c"), rapid.IntRange(0, 255).Draw(t, label+"d"), rapid.IntRange(1, 65535).Draw(t, label+"p"))
			return fmt.Sprintf(tpl, u, ip, rapid.Int64Range(0, 1_000_000_000_000).Draw(t, label+"n"),
				rapid.StringMatching(`[a-z0-9_-]{0,20}`).Draw(t, label+"q"))
		}
		a, b := gen("a"), gen("b")
		if Of("k", Normalize(a)) != Of("k", Normalize(b)) {
			t.Fatalf("fingerprints differ:\n%q -> %q\n%q -> %q", a, Normalize(a), b, Normalize(b))
		}
	})
}
