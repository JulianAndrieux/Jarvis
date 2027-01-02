// Package appmap dresse la carte de Jarvis : paquets, écrans et routes,
// collections, flux sortants. Lecture statique du code (go/parser, rien
// n'est exécuté) et de la documentation d'architecture, sans modèle ni
// réseau : rien ne sort de la machine.
//
// Rien n'est fatal hormis l'absence de module : une source illisible ou
// une section renommée devient un avertissement (Map.Warnings), jamais un
// silence.
package appmap

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// DocPath : la documentation d'architecture, relative au module.
const DocPath = "docs/architecture-et-fonctionnalites.md"

// Sections de la documentation lues par la carte.
const (
	flowsHeading    = "## Contraintes et flux de données sortants"
	packagesHeading = "## Paquets"
	binariesHeading = "## Binaires"
)

// Map : la carte d'un module.
type Map struct {
	Module      string
	Packages    []Package // triés par chemin
	Routes      []Route   // triées par motif puis méthode
	Collections []Collection
	Flows       []Flow
	Warnings    []string
}

// Package : un paquet Go du module. Path est court (préfixe du module
// retiré) ; Imports et ImportedBy ne citent que des paquets du module.
type Package struct {
	Path, Name, Summary string
	Role, Domain        string // tirés de la documentation
	Binary              bool   // package main
	Files, TestFiles    int
	Lines               int // hors tests et fichiers générés par templ
	Interfaces          []string
	Imports, ImportedBy []string
}

// Route : un motif déclaré dans cmd/jarvisapp. Group : la fonction qui le
// déclare ; File et Line : le handler (ou l'appel pour une fonction
// anonyme) ; Uses : les paquets internes importés par ce fichier.
type Route struct {
	Method, Pattern, Handler, Group, File string
	Line                                  int
	Uses                                  []string
}

// Collection : une collection MongoDB déclarée par une option. Prefix : le
// nom est un préfixe commun à plusieurs collections.
type Collection struct {
	Name, Flag, Description string
	Prefix                  bool
}

// Flow : une ligne du tableau des flux de données sortants.
type Flow struct{ Num, What, To, Cut string }

// Build lit le module dont dir est la racine.
func Build(dir string) (*Map, error) {
	module, err := readModule(filepath.Join(dir, "go.mod"))
	if err != nil {
		return nil, err
	}
	m := &Map{Module: module}
	m.Packages, m.Warnings = parsePackages(dir, module)

	routes, warn := parseRoutes(dir, module)
	m.Routes = routes
	m.Warnings = append(m.Warnings, warn...)
	if len(routes) == 0 {
		m.Warnings = append(m.Warnings, "aucune route trouvée dans cmd/jarvisapp (routes déclarées autrement que r.Get(\"/…\", …) ?)")
	}

	flags := filepath.Join(dir, "cmd", "jarvisapp", "flags.go")
	if m.Collections, err = parseCollections(flags); err != nil {
		m.Warnings = append(m.Warnings, "collections non lues : "+err.Error())
	}

	md, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(DocPath)))
	if err != nil {
		m.Warnings = append(m.Warnings, fmt.Sprintf("%s illisible : rôles des paquets et flux sortants absents (%v)", DocPath, err))
		return m, nil
	}
	roles := PackageRoles(string(md))
	if len(tables(string(md), packagesHeading)) == 0 {
		m.Warnings = append(m.Warnings, fmt.Sprintf("%s : section « %s » absente ou sans tableau — rôles des paquets absents", DocPath, packagesHeading))
	}
	for i := range m.Packages {
		if d, ok := roles[m.Packages[i].Path]; ok {
			m.Packages[i].Role, m.Packages[i].Domain = d.Role, d.Domain
		}
	}
	if m.Flows = FlowsFrom(string(md)); len(m.Flows) == 0 {
		m.Warnings = append(m.Warnings, fmt.Sprintf("%s : section « %s » absente ou sans tableau — flux sortants absents", DocPath, flowsHeading))
	}
	return m, nil
}

// readModule : le chemin déclaré par la directive module de go.mod.
func readModule(path string) (string, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("carte : go.mod illisible (%s n'est pas la racine d'un module Go ?) : %w", filepath.Dir(path), err)
	}
	sc := bufio.NewScanner(bytes.NewReader(b))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if rest, ok := strings.CutPrefix(line, "module"); ok && (rest == "" || rest[0] == ' ' || rest[0] == '\t') {
			if mod := strings.Trim(strings.TrimSpace(rest), `"`); mod != "" {
				return mod, nil
			}
		}
	}
	return "", errors.New("carte : go.mod sans directive module")
}

// Package rend le paquet de chemin court path.
func (m *Map) Package(path string) (Package, bool) {
	if m == nil {
		return Package{}, false
	}
	for _, p := range m.Packages {
		if p.Path == path {
			return p, true
		}
	}
	return Package{}, false
}

// RoutesUsing : les routes dont le fichier importe le paquet path.
func (m *Map) RoutesUsing(path string) []Route {
	if m == nil {
		return nil
	}
	var out []Route
	for _, r := range m.Routes {
		for _, u := range r.Uses {
			if u == path {
				out = append(out, r)
				break
			}
		}
	}
	return out
}
