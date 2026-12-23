package triage

import (
	"strings"
	"testing"
)

func job(attempts, max string) element {
	return element{tag: "job", attrs: map[string]string{
		"ref": "job_1", "kind": "email.send", "queue": "emails", "attempts": attempts, "max_attempts": max,
	}}
}

func TestPermanentRejectionIsNotAnOutage(t *testing.T) {
	a := localAnswer(parsed{
		job:     job("1", "5"),
		errText: "smtp: 550 5.1.1 <a@b.example>: recipient address rejected: mailbox unavailable",
	})
	if !strings.Contains(a.SuspectedCause, "refused this specific request") {
		t.Fatalf("want the permanent-rejection cause, got %q", a.SuspectedCause)
	}
	if strings.Contains(a.SuspectedCause, "unreachable") {
		t.Fatalf("a 550 rejection was diagnosed as an outage: %q", a.SuspectedCause)
	}
	if !strings.Contains(a.Summary, "failed permanently on attempt 1 of 5") {
		t.Fatalf("summary should say the job failed early, got %q", a.Summary)
	}
	if a.Confidence != "low" {
		t.Fatalf("no evidence was given, so confidence must stay low; got %q", a.Confidence)
	}
}

func TestExhaustedRetriesSummary(t *testing.T) {
	a := localAnswer(parsed{job: job("5", "5"), errText: "dial tcp 10.0.0.7:443: connection refused"})
	if !strings.Contains(a.Summary, "used all 5 attempts") {
		t.Fatalf("got %q", a.Summary)
	}
	if !strings.Contains(a.SuspectedCause, "unreachable") {
		t.Fatalf("got %q", a.SuspectedCause)
	}
}

func TestNoteRaisesConfidenceAndQuotesResolution(t *testing.T) {
	a := localAnswer(parsed{
		job:     job("1", "5"),
		errText: "smtp: 550 recipient address rejected",
		notes: []element{{tag: "note", attrs: map[string]string{"ref": "note_1", "title": "Receipts bouncing"},
			body: "Closed mailboxes bounce.\nResolution: suppress closed customers before sending."}},
	})
	if a.Confidence != "high" {
		t.Fatalf("confidence = %q, want high", a.Confidence)
	}
	if !strings.Contains(a.SuspectedCause, "suppress closed customers before sending [[note_1]]") {
		t.Fatalf("resolution not cited: %q", a.SuspectedCause)
	}
}

func TestIrrelevantRunbookIsNotCited(t *testing.T) {
	cron := element{tag: "evidence", attrs: map[string]string{"ref": "doc_1", "title": "Cron delay", "vector_rank": "1", "text_rank": "0"},
		body: "Schedules fire late when the owning node is overloaded."}
	a := localAnswer(parsed{job: job("1", "5"), errText: "smtp: 550 recipient address rejected", evidence: []element{cron}})
	if strings.Contains(a.SuspectedCause, "doc_1") {
		t.Fatalf("cited an unrelated runbook: %q", a.SuspectedCause)
	}

	poison := element{tag: "evidence", attrs: map[string]string{"ref": "doc_2", "title": "Poison jobs", "vector_rank": "1", "text_rank": "2"},
		body: "A template with no entry for a key fails on every attempt. Wrap the error as permanent."}
	a = localAnswer(parsed{job: job("3", "3"), errText: `template: executing "tax-summary": map has no entry for key "VATID"`, evidence: []element{poison}})
	if !strings.Contains(a.SuspectedCause, "[[doc_2]]") {
		t.Fatalf("relevant runbook not cited: %q", a.SuspectedCause)
	}
	if a.Confidence != "medium" {
		t.Fatalf("a runbook matched by both methods should give medium confidence, got %q", a.Confidence)
	}
}

func TestParsePrompt(t *testing.T) {
	p := parsePrompt(`<job ref="job_1" kind="report.render" queue="reports" attempts="3" max_attempts="3"/>
<error>
boom &amp; more
</error>
<similar_failure ref="fg_1" kind="report.render" queue="reports" similarity="0.91" occurrences="4">x</similar_failure>`)
	if p.job.attrs["kind"] != "report.render" || p.errText != "boom &amp; more" {
		t.Fatalf("parsed %+v", p)
	}
	if len(p.similar) != 1 || p.similar[0].attrs["similarity"] != "0.91" {
		t.Fatalf("similar = %+v", p.similar)
	}
}
