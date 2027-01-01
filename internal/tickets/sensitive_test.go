package tickets

import (
	"reflect"
	"testing"
)

const threeFilesDiff = `diff --git a/internal/a.go b/internal/a.go
index 1..2 100644
--- a/internal/a.go
+++ b/internal/a.go
@@ -1 +1,2 @@
+diff --git a/z b/z
 x
diff --git a/old/name.go b/new/name.go
similarity index 90%
rename from old/name.go
rename to new/name.go
diff --git a/gone.go b/gone.go
deleted file mode 100644
--- a/gone.go
+++ /dev/null
diff --git a/internal/a.go b/internal/a.go
`

func TestChangedFiles(t *testing.T) {
	got := ChangedFiles(threeFilesDiff)
	want := []string{"internal/a.go", "new/name.go", "gone.go"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("ChangedFiles = %q, want %q", got, want)
	}
	if got := ChangedFiles(""); got != nil {
		t.Errorf("empty diff: %q, want nil", got)
	}
}

func TestIsSensitivePath(t *testing.T) {
	for _, c := range []struct {
		path string
		want bool
	}{
		{"go.mod", true},
		{"sub/go.sum", true},
		{"go.work", true},
		{"Makefile", true},
		{"scripts/deploy.sh", true},
		{"internal/deploy/deploy.go", true},
		{"internal/webguard/guard.go", true},
		{"internal/claudecode/runner.go", true},
		{"internal/safecmd/cmd.go", true},
		{"internal/sandbox/bwrap.go", true},
		{"cmd/jarvisapp/main.go", true},
		{"cmd/jarvisapp/main_test.go", false},
		{"internal/deployer/x.go", false},
		{"docs/scripts.md", false},
		{"internal/webapp/store.go", false},
		// Ticket « Sécu sandbox-claude-project-settings-copie ».
		{".claude/settings.json", true},
		{".mcp.json", true},
		{"CLAUDE.local.md", true},
	} {
		if got := IsSensitivePath(c.path); got != c.want {
			t.Errorf("IsSensitivePath(%q) = %v, want %v", c.path, got, c.want)
		}
	}
}

func TestSensitiveFiles(t *testing.T) {
	diff := "diff --git a/internal/webapp/x.go b/internal/webapp/x.go\n" +
		"diff --git a/go.mod b/go.mod\n" +
		"diff --git a/internal/deploy/deploy.go b/internal/deploy/deploy.go\n"
	want := []string{"go.mod", "internal/deploy/deploy.go"}
	if got := SensitiveFiles(diff); !reflect.DeepEqual(got, want) {
		t.Errorf("SensitiveFiles = %q, want %q", got, want)
	}
	if got := SensitiveFiles(threeFilesDiff); len(got) != 0 {
		t.Errorf("no sensitive file: %q", got)
	}
}
