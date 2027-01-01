package main

import (
	"bytes"
	"flag"
	"strings"
	"testing"
)

func TestSetupLogging_JSON(t *testing.T) {
	var buf bytes.Buffer
	lg, err := setupLogging(&buf, logFlags{Format: "json"})
	if err != nil {
		t.Fatal(err)
	}
	lg.Info("démarrage")
	if !strings.HasPrefix(strings.TrimSpace(buf.String()), "{") || !strings.Contains(buf.String(), `"msg":"démarrage"`) {
		t.Fatalf("sortie = %q", buf.String())
	}
}

func TestSetupLogging_RejectsUnknownFormat(t *testing.T) {
	var buf bytes.Buffer
	if _, err := setupLogging(&buf, logFlags{Format: "xml"}); err == nil {
		t.Fatal("format inconnu accepté")
	}
}

func TestRegisterFlags_LogFormatDefault(t *testing.T) {
	f := registerFlags(flag.NewFlagSet("x", flag.ContinueOnError))
	if f.Log.Format != "text" {
		t.Fatalf("défaut = %q", f.Log.Format)
	}
	fs := flag.NewFlagSet("y", flag.ContinueOnError)
	f = registerFlags(fs)
	if err := fs.Parse([]string{"-log-format", "json"}); err != nil {
		t.Fatal(err)
	}
	if f.Log.Format != "json" {
		t.Fatalf("lu = %q", f.Log.Format)
	}
}
