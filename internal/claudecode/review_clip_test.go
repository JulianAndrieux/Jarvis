package claudecode

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/JulianAndrieux/Jarvis/internal/tickets"
)

// Ticket « Sécu relecture-auto-diff-tronque-fichiers-sen » : le relecteur
// reçoit la liste complète des fichiers et des sensibles, et sait quand le
// diff est tronqué ; il le signale dans son verdict.
func TestReviewer_PromptListsFilesAndFlagsClip(t *testing.T) {
	b, _ := json.Marshal(map[string]any{"approved": true, "summary": "ok", "issues": []any{}})
	r := &fakeRunner{res: Result{Structured: b}}
	rv := Reviewer{Runner: r}
	res, err := rv.Review(context.Background(), tickets.ReviewRequest{Diff: "+x", ChangedFiles: []string{"a.go", "internal/sandbox/p.go"}, SensitiveFiles: []string{"internal/sandbox/p.go"}, DiffClipped: true}, func(tickets.AgentStep) {})
	if err != nil || !res.DiffClipped {
		t.Fatalf("res = %+v, err = %v", res, err)
	}
	for _, want := range []string{"Fichiers touchés", "a.go", "internal/sandbox/p.go", "Fichiers sensibles", "tronqué"} {
		if !strings.Contains(r.got.Prompt, want) {
			t.Errorf("prompt lacks %q", want)
		}
	}
	if res, _ := rv.Review(context.Background(), tickets.ReviewRequest{Diff: strings.Repeat("x", maxReviewDiff+1)}, func(tickets.AgentStep) {}); !res.DiffClipped {
		t.Error("oversized diff not flagged as clipped")
	}
	if res, _ := rv.Review(context.Background(), tickets.ReviewRequest{Diff: "+x", ChangedFiles: []string{"a.go"}}, func(tickets.AgentStep) {}); res.DiffClipped {
		t.Error("small diff flagged as clipped")
	}
	if strings.Contains(r.got.Prompt, "tronqué") || strings.Contains(r.got.Prompt, "Fichiers sensibles") {
		t.Errorf("small diff prompt warns: %s", r.got.Prompt)
	}
}

// Ticket « Sécu relecture-auto-exclusion-templ-go-par-so » : le relecteur
// sait quels fichiers ont été retirés du diff.
func TestReviewer_PromptListsGeneratedFiles(t *testing.T) {
	b, _ := json.Marshal(map[string]any{"approved": true, "summary": "ok", "issues": []any{}})
	r := &fakeRunner{res: Result{Structured: b}}
	if _, err := (Reviewer{Runner: r}).Review(context.Background(), tickets.ReviewRequest{Diff: "+x", GeneratedFiles: []string{"cmd/t/p_templ.go"}}, func(tickets.AgentStep) {}); err != nil {
		t.Fatal(err)
	}
	// Ticket « Sécu relecture-templ-source-ignoree-hors-diff ».
	if strings.Contains(r.got.Prompt, "leur .templ est dans le diff") {
		t.Error("prompt claims an unchecked fact")
	}
	for _, want := range []string{"Fichiers générés", "cmd/t/p_templ.go", ".templ modifié figure dans les fichiers touchés"} {
		if !strings.Contains(r.got.Prompt, want) {
			t.Errorf("prompt lacks %q", want)
		}
	}
	if _, err := (Reviewer{Runner: r}).Review(context.Background(), tickets.ReviewRequest{Diff: "+x"}, func(tickets.AgentStep) {}); err != nil || strings.Contains(r.got.Prompt, "Fichiers générés") {
		t.Errorf("no generated file: %v\n%s", err, r.got.Prompt)
	}
}

func TestFileList_Bounded(t *testing.T) {
	var files []string
	for i := 0; i < maxListedFiles+5; i++ {
		files = append(files, "f.go")
	}
	if got := fileList(files); !strings.Contains(got, "… et 5 autres") || strings.Count(got, "f.go") != maxListedFiles {
		t.Errorf("fileList = %d lines", strings.Count(got, "\n"))
	}
}
