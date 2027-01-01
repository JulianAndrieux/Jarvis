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
	if strings.Contains(user, "Fichiers générés") {
		t.Error("generated files announced without any")
	}
	// Ticket « Sécu relecture-auto-exclusion-templ-go-par-so » : les fichiers
	// retirés du diff sont nommés.
	req.GeneratedFiles = []string{"cmd/t/p_templ.go"}
	model = verdict()
	if _, err := (&Reviewer{Model: model}).Review(context.Background(), req, nil); err != nil {
		t.Fatal(err)
	}
	if user := model.calls[0][1].Content; !strings.Contains(user, "Fichiers générés") || !strings.Contains(user, "cmd/t/p_templ.go") {
		t.Errorf("generated files not listed:\n%s", user)
	}
	// Ticket « Sécu relecture-templ-source-ignoree-hors-diff ».
	if user := model.calls[0][1].Content; strings.Contains(user, "leur .templ est dans le diff") || !strings.Contains(user, ".templ modifié figure dans les fichiers touchés") {
		t.Errorf("generated files wording:\n%s", user)
	}
	req.GeneratedFiles = nil

	req.Diff, req.DiffClipped = "+x", true
	if res, _ = (&Reviewer{Model: verdict()}).Review(context.Background(), req, nil); !res.DiffClipped {
		t.Error("clipped by the Manager: not reported")
	}
}
