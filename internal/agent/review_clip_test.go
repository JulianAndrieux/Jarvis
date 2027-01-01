package agent

import (
	"context"
	"strings"
	"testing"
)

// Ticket « Sécu relecture-auto-diff-tronque-fichiers-sen » : le relecteur
// local reçoit les listes de fichiers et signale un diff qu'il n'a pas vu
// en entier.
func TestReviewer_ReportsClippedDiff(t *testing.T) {
	req := reviewRequest(writeRepo(t))
	req.ChangedFiles = []string{"a.go", "internal/sandbox/p.go"}
	req.SensitiveFiles = []string{"internal/sandbox/p.go"}
	verdict := func() *scriptedModel {
		return &scriptedModel{replies: []Message{call("v", "submit_review", `{"verdict": "acceptable", "summary": "ok"}`)}}
	}
	model := verdict()
	res, err := (&Reviewer{Model: model}).Review(context.Background(), req, nil)
	if err != nil || res.DiffClipped {
		t.Fatalf("res = %+v, err = %v", res, err)
	}
	user := model.calls[0][1].Content
	for _, want := range []string{"Fichiers touchés", "a.go", "Fichiers sensibles", "internal/sandbox/p.go"} {
		if !strings.Contains(user, want) {
			t.Errorf("user prompt lacks %q", want)
		}
	}
	if strings.Contains(user, "tronqué") {
		t.Error("unclipped diff announced as clipped")
	}

	req.Diff = strings.Repeat("x", 50)
	model = verdict()
	res, _ = (&Reviewer{Model: model, DiffChars: 10}).Review(context.Background(), req, nil)
	if !res.DiffClipped || !strings.Contains(model.calls[0][1].Content, "ATTENTION") {
		t.Errorf("oversized diff: res = %+v", res)
	}
	req.Diff, req.DiffClipped = "+x", true
	if res, _ = (&Reviewer{Model: verdict()}).Review(context.Background(), req, nil); !res.DiffClipped {
		t.Error("clipped by the Manager: not reported")
	}
}
