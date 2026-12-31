package main

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/JulianAndrieux/Jarvis/internal/sandbox/sandboxtest"
)

// SEC-17 : une instance de contrôle tourne déjà dans le bac à sable de
// l'instance en service ; elle ne sonde pas bwrap à son tour (une sonde
// imbriquée peut échouer et, en mode on, l'empêcherait de démarrer).
func TestCheckIsolation_SandboxOff(t *testing.T) {
	current := []string{"--sandbox", "on", "--bwrap", "/usr/bin/bwrap"}
	for name, got := range map[string][]string{
		"visual": visualArgs(current, "127.0.0.1:9999", "jobs", "tickets"),
		"smoke":  smokeArgs(current, "127.0.0.1:9999", "jobs", "tickets"),
	} {
		joined := strings.Join(got, " ")
		if !strings.Contains(joined, "--sandbox=off") || strings.Contains(joined, "--sandbox on") {
			t.Errorf("%s : bac à sable non coupé : %s", name, joined)
		}
	}
}

func TestSetupSandbox_Off(t *testing.T) {
	s, err := setupSandbox(context.Background(), sandboxFlags{Mode: "off"}, t.TempDir())
	if err != nil || s.SB != nil || !strings.Contains(s.Message, "désactivé") {
		t.Fatalf("off : %+v %v", s, err)
	}
}

func TestSetupSandbox_OnWithoutBwrapFails(t *testing.T) {
	if _, err := setupSandbox(context.Background(), sandboxFlags{Mode: "on", Bwrap: "/nulle/part/bwrap"}, t.TempDir()); err == nil {
		t.Fatal("on sans bwrap : accepté")
	}
}

func TestSetupSandbox_AutoWithoutBwrapWarns(t *testing.T) {
	s, err := setupSandbox(context.Background(), sandboxFlags{Mode: "auto", Bwrap: "/nulle/part/bwrap"}, t.TempDir())
	if err != nil || s.SB != nil || !strings.HasPrefix(s.Message, "ATTENTION") || s.GoCache != "" {
		t.Fatalf("auto sans bwrap : %+v %v", s, err)
	}
}

func TestSetupSandbox_WithBwrapCreatesCacheAndHides(t *testing.T) {
	fake := sandboxtest.New(t)
	home := t.TempDir()
	s, err := setupSandbox(context.Background(), sandboxFlags{
		Mode: "auto", Bwrap: fake.Sandbox.Bwrap, Hide: " /srv/secret , ,relatif,/opt/cles ",
	}, home)
	if err != nil || s.SB == nil {
		t.Fatalf("avec bwrap : %+v %v", s, err)
	}
	if !slices.Equal(s.SB.Hide, []string{"/srv/secret", "/opt/cles"}) {
		t.Errorf("masques = %q (les chemins relatifs sont écartés)", s.SB.Hide)
	}
	want := filepath.Join(home, ".cache", "jarvis-sandbox", "go-build")
	if s.GoCache != want {
		t.Errorf("cache Go = %q, attendu %q", s.GoCache, want)
	}
	if fi, err := os.Stat(want); err != nil || fi.Mode().Perm() != 0o700 {
		t.Errorf("cache Go non créé en 0700 : %v", err)
	}
	if !strings.Contains(s.Message, "relatif") {
		t.Errorf("chemin refusé non signalé : %q", s.Message)
	}
}

// La relecture visuelle lance la version du ticket dans le bac à sable.
func TestIsolatedCommand_Sandboxed(t *testing.T) {
	fake := sandboxtest.New(t)
	bin := filepath.Join(t.TempDir(), "jarvisapp")
	os.WriteFile(bin, []byte("#!/bin/sh\n"), 0o755)
	cache := t.TempDir()
	cmd, err := isolatedCommand(sandboxSetup{SB: fake.Sandbox, GoCache: cache}, bin, []string{"--addr=x"})
	if err != nil {
		t.Fatal(err)
	}
	if cmd.Path != fake.Sandbox.Bwrap {
		t.Fatalf("Path = %q", cmd.Path)
	}
	if !sandboxtest.Has(cmd.Args, "--ro-bind", filepath.Dir(bin), filepath.Dir(bin)) || !sandboxtest.Has(cmd.Args, "--bind", cache, cache) {
		t.Fatalf("politique = %q", cmd.Args)
	}
	if !slices.Contains(cmd.Env, "GOCACHE="+cache) {
		t.Errorf("cache Go dédié absent de l'environnement")
	}
	plain, err := isolatedCommand(sandboxSetup{}, bin, []string{"--addr=x"})
	if err != nil || plain.Path != bin {
		t.Fatalf("sans bac à sable : %q %v", plain.Path, err)
	}
}
