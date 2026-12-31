package bbox

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// SEC-10 : pdftotext -bbox ne reçoit ni URI MongoDB ni autre secret.
func TestPdftotextBBoxExtractor_EnvIsAllowlisted(t *testing.T) {
	t.Setenv("MONGO_URI", "mongodb://secret")
	dir := t.TempDir()
	envFile := filepath.Join(dir, "env")
	bin := filepath.Join(dir, "pdftotext")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\nenv > "+envFile+"\necho '<html></html>'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	(PdftotextBBoxExtractor{BinPath: bin}).ExtractWords(context.Background(), "x.pdf")
	data, err := os.ReadFile(envFile)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "MONGO_URI") {
		t.Error("MONGO_URI transmis à pdftotext")
	}
}
