package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/JulianAndrieux/Jarvis/internal/projectinfo"
)

// testInstance : la machine où une fonctionnalité est essayée avant la
// prod. Écrit par scripts/test_deploy.sh sur la machine de prod ; absent
// ailleurs (et sur la machine de test elle-même).
type testInstance struct {
	Name       string    `json:"name"`
	Addr       string    `json:"addr"` // hôte:port sondé
	Commit     string    `json:"commit"`
	DeployedAt time.Time `json:"deployed_at"`
}

func readTestInstance(path string) (testInstance, bool) {
	var ti testInstance
	b, err := os.ReadFile(path)
	if err != nil || json.Unmarshal(b, &ti) != nil || ti.Name == "" {
		return testInstance{}, false
	}
	return ti, true
}

// checkTestInstance relit le fichier (la version change à chaque envoi) et
// sonde la machine.
func checkTestInstance(path string) projectinfo.Check {
	return projectinfo.FuncCheck(func(ctx context.Context) (string, error) {
		ti, ok := readTestInstance(path)
		if !ok {
			return "", fmt.Errorf("plus configurée")
		}
		version := "version " + ti.Commit + " du " + ti.DeployedAt.Local().Format("02/01 15:04")
		conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", ti.Addr)
		if err != nil {
			return "", fmt.Errorf("injoignable · %s", version)
		}
		conn.Close()
		return "joignable · " + version, nil
	})
}

// releaseNodes : le chemin d'une nouveauté — main, essai sur la machine de
// test (si cette instance en a une), puis allumage ici.
func (s *Server) releaseNodes(testFile string) ([]projectinfo.Node, []projectinfo.Edge) {
	feat := projectinfo.Node{ID: "features", Title: "Fonctionnalités", Role: "nouveautés, éteintes par défaut", Col: 4, Row: 3,
		Check: projectinfo.FuncCheck(s.featuresDetail)}
	ti, ok := readTestInstance(testFile)
	if !ok {
		feat.Row = 2
		return []projectinfo.Node{feat}, []projectinfo.Edge{{From: "git", To: "features", Label: "main"}}
	}
	test := projectinfo.Node{ID: "test", Title: "Test : " + ti.Name, Role: "même main, données fictives", Col: 4, Row: 2, Check: checkTestInstance(testFile)}
	return []projectinfo.Node{test, feat}, []projectinfo.Edge{
		{From: "git", To: "test", Label: "main"}, {From: "test", To: "features", Label: "si le test est bon"}}
}

func (s *Server) featuresDetail(context.Context) (string, error) {
	list := s.Features.List()
	var on []string
	for _, f := range list {
		if f.On {
			on = append(on, f.Name)
		}
	}
	d := fmt.Sprintf("%d allumée(s) sur %d", len(on), len(list))
	if len(on) > 0 {
		d += " : " + strings.Join(on, ", ")
	}
	return d, nil
}

// starterNode : ce qui démarre l'application sur ce système.
func starterNode(goos string) projectinfo.Node {
	n := projectinfo.Node{ID: "launcher", Title: "systemd", Role: "démarre la base, les modèles et l'application", Col: 2, Row: 0}
	if goos == "darwin" {
		n.Title, n.Role = "Lanceur (Jarvis.app)", "démarre VLM, LLM et l'application"
	}
	return n
}

// mongoOnThisMachine : l'URI désigne la machine elle-même.
func mongoOnThisMachine(uri string) bool {
	u, err := url.Parse(uri)
	if err != nil {
		return false
	}
	ip := net.ParseIP(u.Hostname())
	return u.Hostname() == "localhost" || (ip != nil && ip.IsLoopback())
}
