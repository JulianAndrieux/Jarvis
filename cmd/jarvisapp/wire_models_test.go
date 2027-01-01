package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/JulianAndrieux/Jarvis/internal/models"
)

// warmDocumentModels n'est jamais appelé ici : il démarrerait des serveurs.
func TestNewModelGate(t *testing.T) {
	g, profiles, err := newModelGate("")
	if err != nil || g == nil || g.Switch != nil || profiles != nil {
		t.Fatalf("sans profils : %v %v %v", g, profiles, err)
	}

	dir := t.TempDir()
	bad := filepath.Join(dir, "bad.json")
	if err := os.WriteFile(bad, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := newModelGate(bad); err == nil {
		t.Error("fichier illisible accepté")
	}
	if _, _, err := newModelGate(filepath.Join(dir, "absent.json")); err == nil {
		t.Error("fichier absent accepté")
	}

	good := filepath.Join(dir, "models.json")
	cfg := models.Config{Binary: "llama-server", Profiles: map[string][]models.Server{"documents": {{Port: 8080}}}}
	if err := models.SaveConfig(good, cfg); err != nil {
		t.Fatal(err)
	}
	g, profiles, err = newModelGate(good)
	if err != nil {
		t.Fatal(err)
	}
	if g.Switch == nil || len(profiles["documents"]) != 1 {
		t.Errorf("profils : %v", profiles)
	}
}
