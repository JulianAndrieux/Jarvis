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
		"visual": visualArgs(current, testTarget, "jobs", "tickets"),
		"smoke":  smokeArgs(current, testTarget, "jobs", "tickets"),
	} {
		joined := strings.Join(got, " ")
		if !strings.Contains(joined, "--sandbox=off") || strings.Contains(joined, "--sandbox on") {
			t.Errorf("%s : bac à sable non coupé : %s", name, joined)
		}
	}
}

func TestSetupSandbox_Off(t *testing.T) {
	s, err := setupSandbox(context.Background(), sandboxFlags{Mode: "off", Mongod: "/opt/m/mongod"}, t.TempDir())
	if err != nil || s.SB != nil || !strings.Contains(s.Message, "désactivé") || s.Mongod != "/opt/m/mongod" {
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
		Mode: "auto", Bwrap: fake.Sandbox.Bwrap, Hide: " /srv/secret , ,relatif,/opt/cles ", Mongod: "/opt/m/mongod",
	}, home)
	if err != nil || s.SB == nil || s.Mongod != "/opt/m/mongod" {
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
	cmd, err := isolatedCommand(sandboxSetup{SB: fake.Sandbox, GoCache: cache}, bin, []string{"--addr=x"}, "")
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
	plain, err := isolatedCommand(sandboxSetup{}, bin, []string{"--addr=x"}, "")
	if err != nil || plain.Path != bin {
		t.Fatalf("sans bac à sable : %q %v", plain.Path, err)
	}
}

// testTarget : un site de contrôle factice pour les tests des options.
var testTarget = checkTarget{Addr: "127.0.0.1:9999", Socket: "/tmp/jchk-test/app.sock", MongoURI: "mongodb://%2Ftmp%2Fjchk-test%2Fmongodb-1.sock"}

// Sécu relecture-visuelle-env-hote-code-non-rel : une instance de contrôle
// lance du code non relu par un humain ; elle ne reçoit ni les URI MongoDB
// (Atlas avec son mot de passe, base locale) ni aucun autre secret de
// l'environnement du processus en service — une liste blanche.
func TestCheckEnv_NoSecrets(t *testing.T) {
	t.Setenv("MONGO_URI", "mongodb+srv://u:s3cr3t@atlas.example/")
	t.Setenv("MONGO_LOCAL_URI", "mongodb://127.0.0.1:27017/?replicaSet=rs0")
	t.Setenv("JARVIS_TOKEN", "s3cr3t")
	t.Setenv("GOPATH", "/g")
	t.Setenv("GOCACHE", "/h")
	noSecret := func(name string, env []string) {
		t.Helper()
		for _, kv := range env {
			if strings.HasPrefix(kv, "MONGO_") || strings.Contains(kv, "s3cr3t") {
				t.Errorf("%s : secret transmis : %q", name, kv)
			}
		}
		for _, want := range []string{"PATH=", "HOME="} {
			if !slices.ContainsFunc(env, func(kv string) bool { return strings.HasPrefix(kv, want) }) {
				t.Errorf("%s : %s absent", name, want)
			}
		}
		if !slices.Contains(env, "GOPATH=/g") {
			t.Errorf("%s : GOPATH absent", name)
		}
	}
	gocaches := func(env []string) (out []string) {
		for _, kv := range env {
			if strings.HasPrefix(kv, "GOCACHE=") {
				out = append(out, kv)
			}
		}
		return out
	}
	boxed := sandboxSetup{GoCache: "/c"}.checkEnv()
	noSecret("bac à sable", boxed)
	if g := gocaches(boxed); !slices.Equal(g, []string{"GOCACHE=/c"}) {
		t.Errorf("bac à sable : GOCACHE = %q, attendu le seul cache dédié", g)
	}
	plain := sandboxSetup{}.checkEnv()
	noSecret("sans bac à sable", plain)
	if g := gocaches(plain); !slices.Equal(g, []string{"GOCACHE=/h"}) {
		t.Errorf("sans bac à sable : GOCACHE = %q, attendu celui de l'hôte", g)
	}
}

// Test de garde demandé : l'environnement de la commande de la relecture
// visuelle ne contient aucune variable MONGO_*, avec ou sans bac à sable.
func TestIsolatedCommand_EnvWithoutMongo(t *testing.T) {
	t.Setenv("MONGO_URI", "mongodb+srv://u:s3cr3t@atlas.example/")
	t.Setenv("MONGO_LOCAL_URI", "mongodb://127.0.0.1:27017/")
	fake := sandboxtest.New(t)
	bin := filepath.Join(t.TempDir(), "jarvisapp")
	os.WriteFile(bin, []byte("#!/bin/sh\n"), 0o755)
	for name, sb := range map[string]sandboxSetup{"bac à sable": {SB: fake.Sandbox, GoCache: t.TempDir()}, "sans": {}} {
		cmd, err := isolatedCommand(sb, bin, nil, "")
		if err != nil {
			t.Fatal(err)
		}
		if cmd.Env == nil {
			t.Fatalf("%s : environnement hérité (nil)", name)
		}
		for _, kv := range cmd.Env {
			if strings.HasPrefix(kv, "MONGO_") {
				t.Errorf("%s : %q transmis", name, kv)
			}
		}
	}
}

// L'instance de contrôle est enfermée sans réseau ; seul le dossier du
// site de contrôle (ses sockets) lui est ouvert en écriture.
func TestIsolatedCommand_NoNetworkAndSiteWritable(t *testing.T) {
	fake := sandboxtest.New(t)
	bin := filepath.Join(t.TempDir(), "jarvisapp")
	os.WriteFile(bin, []byte("#!/bin/sh\n"), 0o755)
	site := t.TempDir()
	cmd, err := isolatedCommand(sandboxSetup{SB: fake.Sandbox}, bin, nil, site)
	if err != nil {
		t.Fatal(err)
	}
	if !sandboxtest.Has(cmd.Args, "--unshare-net") || !sandboxtest.Has(cmd.Args, "--bind", site, site) {
		t.Errorf("politique = %q", cmd.Args)
	}
}

// Test de garde demandé pour l'essai à blanc : ni MONGO_* dans
// l'environnement, l'adresse sondée est celle du site, son dossier est
// ouvert en écriture avec le cache Go.
func TestNewSmoke_NoMongoEnvAndNoNetwork(t *testing.T) {
	t.Setenv("MONGO_URI", "mongodb+srv://u:s3cr3t@atlas.example/")
	t.Setenv("MONGO_LOCAL_URI", "mongodb://127.0.0.1:27017/")
	fake := sandboxtest.New(t)
	cache := t.TempDir()
	site := &checkSite{Dir: "/tmp/jchk-x", Socket: "/tmp/jchk-x/app.sock", Addr: "127.0.0.1:4242", MongoURI: "mongodb://%2Ftmp%2Fjchk-x%2Fmongodb-1.sock"}
	s := newSmoke(sandboxSetup{SB: fake.Sandbox, GoCache: cache}, site, "jobs", "tickets")
	for _, kv := range s.Env {
		if strings.HasPrefix(kv, "MONGO_") || strings.Contains(kv, "s3cr3t") {
			t.Errorf("essai à blanc : %q transmis", kv)
		}
	}
	if s.Env == nil || s.Addr != site.Addr || !slices.Contains(s.Writable, site.Dir) || !slices.Contains(s.Writable, cache) {
		t.Errorf("essai = %+v", s)
	}
	joined := strings.Join(s.Args, " ")
	if !strings.Contains(joined, "--mongo-uri="+site.MongoURI) || !strings.Contains(joined, "--listen-socket="+site.Socket) {
		t.Errorf("options = %s", joined)
	}
}
