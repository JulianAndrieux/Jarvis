package launcher

import (
	"path/filepath"
	"strings"
	"testing"
)

// Audit SEC-01 : les noms d'hôte acceptés en plus (nom MagicDNS…) se
// règlent dans launcher.json et partent à jarvisapp en --allowed-hosts.

func TestArgsForJarvisApp_AllowedHosts(t *testing.T) {
	cfg := testConfig()
	if strings.Contains(strings.Join(ArgsForJarvisApp(cfg), " "), "--allowed-hosts") {
		t.Error("sans hôte en plus, l'option est absente")
	}
	cfg.AllowedHosts = []string{"a", "b"}
	args := ArgsForJarvisApp(cfg)
	found := false
	for i, a := range args {
		if a == "--allowed-hosts" && i+1 < len(args) && args[i+1] == "a,b" {
			found = true
		}
	}
	if !found {
		t.Errorf("--allowed-hosts a,b attendu : %v", args)
	}
}

func TestSaveThenLoadConfig_KeepsAllowedHosts(t *testing.T) {
	path := filepath.Join(t.TempDir(), "launcher.json")
	want := testConfig()
	want.AllowedHosts = []string{"monpc", "jarvis.tail1234.ts.net"}
	if err := SaveConfig(path, want); err != nil {
		t.Fatal(err)
	}
	got, err := LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(got.AllowedHosts, ",") != "monpc,jarvis.tail1234.ts.net" {
		t.Errorf("AllowedHosts = %v", got.AllowedHosts)
	}
}
