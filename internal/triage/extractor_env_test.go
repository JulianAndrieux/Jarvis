package triage

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// SEC-10 : pdftotext ne reçoit ni URI MongoDB ni autre secret.
func TestPdftotextExtractor_EnvIsAllowlisted(t *testing.T) {
	t.Setenv("MONGO_URI", "mongodb://secret")
	dir := t.TempDir()
	envFile := filepath.Join(dir, "env")
	bin := filepath.Join(dir, "pdftotext")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\nenv > "+envFile+"\nprintf 'page\\f'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := (PdftotextExtractor{BinPath: bin}).ExtractPerPage(context.Background(), "x.pdf"); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(envFile)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "MONGO_URI") {
		t.Error("MONGO_URI transmis à pdftotext")
	}
}
