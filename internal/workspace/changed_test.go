package workspace

import (
	"context"
	"reflect"
	"testing"
)

func TestChangedFiles(t *testing.T) {
	ctx := context.Background()
	repo := newRepo(t)
	m := Manager{Repo: repo, Root: t.TempDir()}
	from := gitIn(t, repo, "rev-parse", "HEAD")
	commitFile(t, repo, "a.go", "package a\n\nvar X = 1\n", "modifie a")
	commitFile(t, repo, "b.go", "package a\n", "ajoute b")

	got, err := m.ChangedFiles(ctx, from)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, []string{"a.go", "b.go"}) {
		t.Errorf("ChangedFiles = %v", got)
	}
	short, err := m.ChangedFiles(ctx, from[:7])
	if err != nil || len(short) != 2 {
		t.Errorf("short hash = %v, %v", short, err)
	}
	if got, err := m.ChangedFiles(ctx, ""); got != nil || err != nil {
		t.Errorf("empty from = %v, %v", got, err)
	}
	for _, bad := range []string{"main", "--all", "HEAD~1", "abc"} {
		if _, err := m.ChangedFiles(ctx, bad); err == nil {
			t.Errorf("ChangedFiles(%q) accepted", bad)
		}
	}
	if _, err := m.ChangedFiles(ctx, "0123456789abcdef0123456789abcdef01234567"); err == nil {
		t.Error("unknown commit accepted")
	}
}
