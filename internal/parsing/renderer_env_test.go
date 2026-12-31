package parsing

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// SEC-10 : pdftoppm ne reçoit ni URI MongoDB ni autre secret.
func TestPdftoppmRenderer_EnvIsAllowlisted(t *testing.T) {
	t.Setenv("MONGO_URI", "mongodb://secret")
	dir := t.TempDir()
	envFile := filepath.Join(dir, "env")
	bin := filepath.Join(dir, "pdftoppm")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\nenv > "+envFile+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	(PdftoppmRenderer{BinPath: bin}).RenderPage(context.Background(), "x.pdf", 1, 72)
	data, err := os.ReadFile(envFile)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "MONGO_URI") {
		t.Error("MONGO_URI transmis à pdftoppm")
	}
}
