package templates

import (
	"reflect"
	"strings"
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
	if got := ticketDiffFiles(tickets.Ticket{Diff: diff}); !reflect.DeepEqual(got, want) {
		t.Errorf("ticketDiffFiles = %+v", got)
	}
	if got := ticketSensitiveFiles(tickets.Ticket{Diff: diff}); got != "go.mod" {
		t.Errorf("ticketSensitiveFiles = %q", got)
	}
	if !ticketHasDiff(tickets.Ticket{Diff: diff}) || ticketHasDiff(tickets.Ticket{Diff: "rien"}) {
		t.Error("ticketHasDiff")
	}
	if !ticketDiffClipped(tickets.Ticket{Diff: diff + "\n…"}) || ticketDiffClipped(tickets.Ticket{Diff: diff}) {
		t.Error("ticketDiffClipped")
	}
}

// Ticket « Sécu fichiers-sensibles-masques-par-diff-tronque » : la liste
// vient des fichiers enregistrés, pas du diff coupé.
func TestTicketDiffHelpers_UseStoredChangedFiles(t *testing.T) {
	tk := tickets.Ticket{Diff: "diff --git a/x.go b/x.go\n…\n…", ChangedFiles: []string{"x.go", "internal/webguard/g.go"}}
	if got := ticketSensitiveFiles(tk); got != "internal/webguard/g.go" {
		t.Errorf("ticketSensitiveFiles = %q", got)
	}
	want := []TicketDiffFile{{Path: "x.go"}, {Path: "internal/webguard/g.go", Sensitive: true, Hidden: true}}
	if got := ticketDiffFiles(tk); !reflect.DeepEqual(got, want) {
		t.Errorf("ticketDiffFiles = %+v", got)
	}
	if n := ticketHiddenCount(tk); n != 1 {
		t.Errorf("ticketHiddenCount = %d", n)
	}
	tk.Branch = "ticket/x"
	if c := ticketAcceptClippedConfirm(tk); !strings.Contains(c, "1 fichier") || !strings.Contains(c, "ticket/x") {
		t.Errorf("confirm = %q", c)
	}
}
