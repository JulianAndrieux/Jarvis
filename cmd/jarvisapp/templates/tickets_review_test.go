package templates

import (
	"reflect"
	"testing"

	"github.com/JulianAndrieux/Jarvis/internal/tickets"
)

func TestReviewVerdictLabel(t *testing.T) {
	for _, c := range []struct {
		r    *tickets.ReviewResult
		want string
	}{
		{nil, "Pas de relecture"},
		{&tickets.ReviewResult{Approved: true, Rounds: 1}, "Relecture : approuvé"},
		{&tickets.ReviewResult{Approved: false}, "Relecture : refusé"},
		{&tickets.ReviewResult{Approved: true, Rounds: 3}, "Relecture : approuvé (3 tours)"},
	} {
		if got := reviewVerdictLabel(c.r); got != c.want {
			t.Errorf("reviewVerdictLabel(%+v) = %q, want %q", c.r, got, c.want)
		}
	}
}

func TestReviewIssueLocation(t *testing.T) {
	if got := reviewIssueLocation(tickets.ReviewIssue{File: "a.go"}); got != "a.go" {
		t.Errorf("no line: %q", got)
	}
	if got := reviewIssueLocation(tickets.ReviewIssue{File: "a.go", Line: 7}); got != "a.go:7" {
		t.Errorf("with line: %q", got)
	}
}

func TestTicketDiffHelpers(t *testing.T) {
	diff := "diff --git a/go.mod b/go.mod\ndiff --git a/x.go b/x.go\n"
	want := []TicketDiffFile{{Path: "go.mod", Sensitive: true}, {Path: "x.go"}}
	if got := ticketDiffFiles(diff); !reflect.DeepEqual(got, want) {
		t.Errorf("ticketDiffFiles = %+v", got)
	}
	if got := ticketSensitiveFiles(diff); got != "go.mod" {
		t.Errorf("ticketSensitiveFiles = %q", got)
	}
	if !ticketHasDiff(tickets.Ticket{Diff: diff}) || ticketHasDiff(tickets.Ticket{Diff: "rien"}) {
		t.Error("ticketHasDiff")
	}
	if !ticketDiffClipped(tickets.Ticket{Diff: diff + "\n…"}) || ticketDiffClipped(tickets.Ticket{Diff: diff}) {
		t.Error("ticketDiffClipped")
	}
}
