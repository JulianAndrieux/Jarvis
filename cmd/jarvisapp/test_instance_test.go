package main

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/JulianAndrieux/Jarvis/internal/features"
	"github.com/JulianAndrieux/Jarvis/internal/projectinfo"
)

func edgeBetween(d projectinfo.Diagram, from, to string) bool {
	for _, e := range d.Edges {
		if e.From == from && e.To == to {
			return true
		}
	}
	return false
}

func writeTestInstance(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "test-instance.json")
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// Sur la prod, le schéma montre la machine de test, sa version et si elle
// répond ; puis les fonctionnalités, allumées après l'essai.
func TestBuildInfra_ShowsTestInstance(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	p := writeTestInstance(t, `{"name":"portable-test","addr":"`+ln.Addr().String()+`","commit":"abc1234","deployed_at":"2027-01-02T15:00:00Z"}`)
	d := (&Server{}).buildInfra(InfraConfig{TestInstanceFile: p})
	n := nodeByID(d, "test")
	if n == nil || !strings.Contains(n.Title, "portable-test") {
		t.Fatalf("nœud de test = %+v", n)
	}
	if st := n.Check(context.Background()); st.Health != projectinfo.Up || !strings.Contains(st.Detail, "abc1234") {
		t.Errorf("machine qui répond : %+v", st)
	}
	if !edgeBetween(d, "git", "test") || !edgeBetween(d, "test", "features") {
		t.Errorf("flux main → test → fonctionnalités absent : %+v", d.Edges)
	}
	ln.Close()
	if st := n.Check(context.Background()); st.Health != projectinfo.Down || !strings.Contains(st.Detail, "abc1234") {
		t.Errorf("machine éteinte : %+v", st)
	}
}

func TestBuildInfra_WithoutTestInstance(t *testing.T) {
	for name, p := range map[string]string{"sans fichier": filepath.Join(t.TempDir(), "absent.json"), "illisible": writeTestInstance(t, "{")} {
		d := (&Server{}).buildInfra(InfraConfig{TestInstanceFile: p})
		if nodeByID(d, "test") != nil || !edgeBetween(d, "git", "features") {
			t.Errorf("%s : schéma inattendu", name)
		}
	}
}

func TestBuildInfra_CountsFeatures(t *testing.T) {
	fs, err := features.Open("", []features.Feature{{ID: "a", Name: "Alpha"}, {ID: "b", Name: "Beta"}})
	if err != nil {
		t.Fatal(err)
	}
	n := nodeByID((&Server{Features: fs}).buildInfra(InfraConfig{}), "features")
	if n == nil {
		t.Fatal("nœud des fonctionnalités absent")
	}
	if got := n.Check(context.Background()).Detail; got != "0 allumée(s) sur 2" {
		t.Errorf("éteintes : %q", got)
	}
	if err := fs.Set("b", true); err != nil {
		t.Fatal(err)
	}
	if got := n.Check(context.Background()).Detail; got != "1 allumée(s) sur 2 : Beta" {
		t.Errorf("sans reconstruire le schéma : %q", got)
	}
}

// L'application est démarrée par le lanceur sur macOS, par systemd sur le
// serveur Linux.
func TestStarterNode(t *testing.T) {
	if n := starterNode("darwin"); !strings.Contains(n.Title, "Jarvis.app") {
		t.Errorf("macOS : %q", n.Title)
	}
	if n := starterNode("linux"); n.Title != "systemd" || n.ID != "launcher" {
		t.Errorf("Linux : %+v", n)
	}
}

// MONGO_URI peut désigner la machine elle-même (instance de test) : le
// schéma ne doit pas l'appeler Atlas.
func TestMongoTitle_LoopbackIsLocal(t *testing.T) {
	for uri, want := range map[string]bool{
		"mongodb://127.0.0.1:27017/?replicaSet=rs0": true, "mongodb://u:p@localhost/": true, "mongodb://[::1]:27017": true,
		"mongodb+srv://u:p@cluster.example.net/": false, "": false, "mongodb://10.0.0.1": false, "::": false,
	} {
		if got := mongoOnThisMachine(uri); got != want {
			t.Errorf("%q : %v", uri, got)
		}
	}
	d := (&Server{}).buildInfra(InfraConfig{DBOnThisMachine: true})
	if n := nodeByID(d, "mongo"); n.Title != "MongoDB local" {
		t.Errorf("titre : %q", n.Title)
	}
	if nodeByID(d, "atlas") != nil {
		t.Error("réplique Atlas annoncée à tort")
	}
}
