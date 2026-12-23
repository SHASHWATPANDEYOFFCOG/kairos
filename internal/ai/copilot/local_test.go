package copilot

import (
	"slices"
	"strings"
	"testing"
)

// toolNames plans q the way LocalResponder does: lastQuestion lowercases it.
func toolNames(q string) []string {
	var names []string
	for _, b := range plan(strings.ToLower(q)).Content {
		names = append(names, b.Name)
	}
	return names
}

func TestPlanPicksReadOnlyLookups(t *testing.T) {
	cases := []struct {
		q    string
		want []string
	}{
		{"What is failing right now? Should I replay it?", []string{ToolListDeadJobs, ToolSearchKnowledge}},
		{"Why is the emails queue backlog growing?", []string{ToolQueueStats, ToolSearchKnowledge}},
		{"Which node owns partition 12?", []string{ToolClusterStatus}},
		{"How do I rotate the callback secret?", []string{ToolSearchKnowledge}},
	}
	for _, c := range cases {
		if got := toolNames(c.q); !slices.Equal(got, c.want) {
			t.Errorf("plan(%q) = %v, want %v", c.q, got, c.want)
		}
	}
}

func TestPlanCapsLookups(t *testing.T) {
	got := toolNames("Why are dead jobs piling up in the queue while a node lost its partition lease?")
	if len(got) > 3 {
		t.Fatalf("plan made %d calls, the cap is 3: %v", len(got), got)
	}
}

func TestSectionPathDropsRepeatedTitle(t *testing.T) {
	if got := sectionPath("Poison jobs", "Poison jobs > Mitigation"); got != "Poison jobs › Mitigation" {
		t.Fatalf("got %q", got)
	}
	if got := sectionPath("Cron delay", ""); got != "Cron delay" {
		t.Fatalf("got %q", got)
	}
}

func TestLeadSkipsHeadingsAndMarkers(t *testing.T) {
	s := "## Mitigation\n- Stop the bleeding: wrap known-unrecoverable errors as permanent. Then replay.\n"
	want := "Stop the bleeding: wrap known-unrecoverable errors as permanent."
	if got := lead(s); got != want {
		t.Fatalf("lead = %q, want %q", got, want)
	}
}
