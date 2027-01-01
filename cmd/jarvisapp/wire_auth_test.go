package main

import (
	"flag"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/JulianAndrieux/Jarvis/internal/tickets"
)

func authTestFlags(t *testing.T) *appFlags {
	t.Helper()
	f := registerFlags(flag.NewFlagSet("x", flag.ContinueOnError))
	f.HTTP.AuthConfig = filepath.Join(t.TempDir(), "absent-oauth.json")
	return f
}

func TestWireAuth_Disabled(t *testing.T) {
	srv := &Server{}
	hasAuth, hosts, err := wireAuth(authTestFlags(t), "", srv)
	if err != nil {
		t.Fatal(err)
	}
	if hasAuth || srv.Accounts != nil || srv.LocalLogin != nil {
		t.Error("authentification câblée sans configuration")
	}
	if !hosts.Allowed("localhost:8090") || hosts.Allowed("evil.example") {
		t.Error("hôtes acceptés mal réglés")
	}
}

func TestWireAuth_PublicURLWithoutAuthRefused(t *testing.T) {
	f := authTestFlags(t)
	f.HTTP.PublicURL = "https://jarvis.example.ts.net"
	if _, _, err := wireAuth(f, "", &Server{}); err == nil {
		t.Fatal("adresse publique acceptée sans authentification")
	}
}

func TestApplyDeployHold(t *testing.T) {
	home := t.TempDir()
	m := &tickets.Manager{}
	lines := applyDeployHold(m, false, home, true, true)
	if m.DeployHold == "" || len(lines) != 1 {
		t.Errorf("sans authentification : %q %q", m.DeployHold, lines)
	}

	if err := os.MkdirAll(filepath.Join(home, ".jarvis"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".jarvis", deployWithoutAuthFile), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	m = &tickets.Manager{}
	lines = applyDeployHold(m, false, home, false, false)
	if m.DeployHold != "" || !reflect.DeepEqual(lines, []string{deployWaivedLine}) {
		t.Errorf("retenue levée : %q %q", m.DeployHold, lines)
	}

	m = &tickets.Manager{}
	applyDeployHold(m, true, home, true, false)
	if m.DeployHold != "" {
		t.Errorf("avec authentification : %q", m.DeployHold)
	}
	m = &tickets.Manager{}
	applyDeployHold(m, false, "", false, false)
	if m.DeployHold == "" {
		t.Error("dossier personnel inconnu : retenue levée")
	}
}
