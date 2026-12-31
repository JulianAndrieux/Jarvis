package sandboxtest

import (
	"os/exec"
	"strings"
	"testing"

	"github.com/JulianAndrieux/Jarvis/internal/sandbox"
)

func TestFake_RecordsArgsAndRunsCommand(t *testing.T) {
	f := New(t)
	dir := t.TempDir()
	cmd := exec.Command("sh", "-c", "echo bonjour")
	if err := f.Sandbox.Wrap(cmd, sandbox.Policy{Writable: []string{dir}, Network: sandbox.None}); err != nil {
		t.Fatal(err)
	}
	out, err := cmd.Output()
	if err != nil || strings.TrimSpace(string(out)) != "bonjour" {
		t.Fatalf("sortie %q, %v", out, err)
	}
	calls := f.Calls()
	if len(calls) != 1 || !Has(calls[0], "--bind", dir, dir) || !Has(calls[0], "--unshare-net") {
		t.Fatalf("appels = %q", calls)
	}
	if Has(calls[0], "--bind", "/absent") {
		t.Fatal("Has : faux positif")
	}
}
