package launcher

import (
	"path/filepath"
	"strings"
	"testing"
)

// Ticket « Version iPhone » : l'adresse publique (Tailscale Serve…) se
// règle dans launcher.json et part à jarvisapp en --public-url.

func TestArgsForJarvisApp_PublicURL(t *testing.T) {
	cfg := testConfig()
	if strings.Contains(strings.Join(ArgsForJarvisApp(cfg), " "), "--public-url") {
		t.Error("sans adresse publique, l'option est absente")
	}
	cfg.PublicURL = "https://jarvis.tail1234.ts.net"
	args := ArgsForJarvisApp(cfg)
	found := false
	for i, a := range args {
		if a == "--public-url" && i+1 < len(args) && args[i+1] == cfg.PublicURL {
			found = true
		}
	}
	if !found {
		t.Errorf("--public-url %s attendu : %v", cfg.PublicURL, args)
	}
}

func TestDefaultConfig_PublicURLEmpty(t *testing.T) {
	if got := DefaultConfig("/home/andri", "/home/andri/Jarvis").PublicURL; got != "" {
		t.Errorf("PublicURL = %q, veut vide (jamais exposé par défaut)", got)
	}
}

func TestSaveThenLoadConfig_KeepsPublicURL(t *testing.T) {
	path := filepath.Join(t.TempDir(), "launcher.json")
	want := testConfig()
	want.PublicURL = "https://jarvis.tail1234.ts.net"
	if err := SaveConfig(path, want); err != nil {
		t.Fatal(err)
	}
	got, err := LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if got.PublicURL != want.PublicURL {
		t.Errorf("PublicURL = %q, veut %q", got.PublicURL, want.PublicURL)
	}
}
