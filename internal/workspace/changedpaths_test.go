package workspace

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
)

// Ticket « Sécu sec04-detection-go-mod-prefixes-git » : les réglages git
// qui changent les préfixes, la couleur ou les guillemets du diff ne
// doivent ni cacher go.mod au contrôle SEC-04, ni rendre illisible le diff
// gardé sur le ticket.
func TestManager_DiffAndChangedPathsIgnoreGitPrefixConfig(t *testing.T) {
	cases := map[string][][2]string{
		"mnemonicPrefix": {{"diff.mnemonicPrefix", "true"}},
		"noprefix":       {{"diff.noprefix", "true"}},
		"src/dstPrefix":  {{"diff.srcPrefix", "x/"}, {"diff.dstPrefix", "y/"}},
		"color":          {{"color.diff", "always"}, {"color.ui", "always"}},
		"quotePath":      {{"core.quotePath", "true"}},
		"relative":       {{"diff.relative", "true"}},
	}
	for name, settings := range cases {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			repo := newRepo(t)
			os.MkdirAll(filepath.Join(repo, "old"), 0o755)
			commitFile(t, repo, "old/go.mod", "module old\n", "ajoute old")
			for _, kv := range settings {
				gitIn(t, repo, "config", kv[0], kv[1])
			}
			m := Manager{Repo: repo, Root: t.TempDir()}
			dir, err := m.Prepare(ctx, "t1")
			if err != nil {
				t.Fatal(err)
			}
			os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module m\n\nrequire example.com/x v1.0.0\n"), 0o644)
			os.MkdirAll(filepath.Join(dir, "tools"), 0o755)
			os.WriteFile(filepath.Join(dir, "tools", "go.sum"), []byte("x\n"), 0o644)
			os.MkdirAll(filepath.Join(dir, "café"), 0o755)
			os.WriteFile(filepath.Join(dir, "café", "go.mod"), []byte("module c\n"), 0o644)
			os.WriteFile(filepath.Join(dir, "a.go"), []byte("package a\n\nfunc A() {}\n"), 0o644)
			if err := os.Rename(filepath.Join(dir, "old", "go.mod"), filepath.Join(dir, "old", "mod.txt")); err != nil {
				t.Fatal(err)
			}

			diff, err := m.Diff(ctx, dir)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(diff, "diff --git a/go.mod b/go.mod") {
				t.Errorf("diff headers lost the a/ b/ prefixes:\n%s", diff)
			}
			if strings.Contains(diff, "\x1b[") {
				t.Errorf("diff contains color codes:\n%q", diff)
			}

			got, err := m.ChangedPaths(ctx, dir)
			if err != nil {
				t.Fatal(err)
			}
			sort.Strings(got)
			want := []string{"a.go", "café/go.mod", "go.mod", "old/go.mod", "old/mod.txt", "tools/go.sum"}
			if !reflect.DeepEqual(got, want) {
				t.Errorf("ChangedPaths() = %q, want %q", got, want)
			}
		})
	}
}

// ChangedPaths couvre ce que couvre Diff : le travail commité et non
// commité de la branche, pas ce que main a reçu depuis.
func TestManager_ChangedPathsIncludesCommittedAndUncommitted(t *testing.T) {
	ctx := context.Background()
	repo := newRepo(t)
	m := Manager{Repo: repo, Root: t.TempDir()}
	dir, _ := m.Prepare(ctx, "t1")

	if got, err := m.ChangedPaths(ctx, dir); err != nil || len(got) != 0 {
		t.Fatalf("ChangedPaths() on an untouched workspace = %q, %v", got, err)
	}
	os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module m\n"), 0o644)
	if err := m.Commit(ctx, dir, "go.mod"); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(dir, "b.go"), []byte("package a\n"), 0o644)
	commitFile(t, repo, "main.go", "package a\n", "main avance")

	got, err := m.ChangedPaths(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(got)
	if want := []string{"b.go", "go.mod"}; !reflect.DeepEqual(got, want) {
		t.Errorf("ChangedPaths() = %q, want %q", got, want)
	}
}
