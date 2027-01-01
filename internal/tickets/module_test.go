package tickets

import (
	"context"
	"reflect"
	"testing"
)

func TestModuleFiles(t *testing.T) {
	cases := map[string]struct {
		diff string
		want []string
	}{
		"go.mod":       {"diff --git a/go.mod b/go.mod\n--- a/go.mod\n+++ b/go.mod\n+require x v1", []string{"go.mod"}},
		"go.sum seul":  {"diff --git a/go.sum b/go.sum\n+x h1:abc", []string{"go.sum"}},
		"supprimé":     {"diff --git a/go.sum b/go.sum\ndeleted file mode 100644\n--- a/go.sum\n+++ /dev/null\n-x", []string{"go.sum"}},
		"imbriqué":     {"diff --git a/tools/go.mod b/tools/go.mod\n+x\ndiff --git a/go.work b/go.work\n+x\ndiff --git a/go.work.sum b/go.work.sum\n+x", []string{"tools/go.mod", "go.work", "go.work.sum"}},
		"sans rapport": {"diff --git a/internal/x/gomod.go b/internal/x/gomod.go\n+go.mod\ndiff --git a/docs/go.mod.md b/docs/go.mod.md\n+diff --git a/go.mod b/go.mod", nil},
		"vide":         {"", nil},
		"doublons":     {"diff --git a/go.mod b/go.mod\n+x\ndiff --git a/go.sum b/go.sum\n+y\ndiff --git a/go.mod b/go.mod\n+z", []string{"go.mod", "go.sum"}},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			if got := ModuleFiles(c.diff); !reflect.DeepEqual(got, c.want) {
				t.Errorf("ModuleFiles() = %q, want %q", got, c.want)
			}
		})
	}
}

// ModulePaths filtre la liste stable de Workspace.ChangedPaths (ticket
// « Sécu sec04-detection-go-mod-prefixes-git »).
func TestModulePaths(t *testing.T) {
	in := []string{"a.go", "tools/go.mod", "go.sum", "docs/go.mod.md", "go.mod", "go.sum", "go.work", "go.work.sum", "café/go.mod"}
	want := []string{"tools/go.mod", "go.sum", "go.mod", "go.work", "go.work.sum", "café/go.mod"}
	if got := ModulePaths(in); !reflect.DeepEqual(got, want) {
		t.Errorf("ModulePaths() = %q, want %q", got, want)
	}
	if got := ModulePaths(nil); got != nil {
		t.Errorf("ModulePaths(nil) = %q, want nil", got)
	}
}

func TestModuleChangesApproved(t *testing.T) {
	if ModuleChangesApproved(context.Background()) {
		t.Error("approved without a user click")
	}
	if !ModuleChangesApproved(WithModuleChangesApproved(context.Background())) {
		t.Error("approval lost")
	}
}
