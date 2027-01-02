// Package features porte les options d'activation des nouvelles
// fonctionnalités (règle forte de CLAUDE.md) : une seule branche, `main` ;
// le code neuf y arrive éteint, est allumé sur l'instance de test, puis en
// production si le test est bon.
//
// Une fonctionnalité n'a volontairement aucun champ « défaut » : elle est
// éteinte tant que quelqu'un ne l'a pas allumée sur cette instance.
// L'état vit dans un fichier local, propre à la machine : test et prod
// font tourner le même code avec des réglages différents.
package features

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"sync"
	"time"

	"github.com/JulianAndrieux/Jarvis/internal/privfs"
)

// Feature : une fonctionnalité déclarée dans le code.
type Feature struct {
	ID          string // stable, en minuscules et tirets
	Name        string
	Description string // ce qui change quand elle est allumée
	Since       string // JJ/MM/AAAA
}

// declared : les fonctionnalités derrière une option. En ajouter une :
//  1. une constante d'identifiant et une entrée ici ;
//  2. dans le code, `if s.Features.Enabled(features.MaFonction)` ;
//  3. un test éteinte (comportement d'avant) et un test allumée.
//
// Une fois allumée en prod et stable, retirer l'entrée et la condition.
var declared = []Feature{
	{ID: Network, Name: "Onglet Réseau", Since: "02/01/2027",
		Description: "Surveille ton réseau Tailscale en lecture seule : appareils, points à corriger, et une notification quand un appareil arrive ou qu'une protection tombe."},
	{ID: NetworkBlock, Name: "Connexions et blocage d'appareils", Since: "02/01/2027",
		Description: "Avec l'onglet Réseau : une notification à chaque connexion d'un appareil, avec son nom, et un bouton pour le bloquer. Le bouton demande la connexion Google et une clé Tailscale à part."},
	{ID: AppMap, Name: "Carte de l'application", Since: "02/01/2027",
		Description: "Une carte de Jarvis dans l'Admin : écrans, paquets, données, options et flux sortants, lus dans le code et la documentation, sans modèle ni envoi."},
	{ID: FolderDragDrop, Name: "Glisser-déposer dans Documents", Since: "02/01/2027",
		Description: "Dans Documents, attrape un dossier ou un document à la souris et lâche-le sur un dossier (arbre, sous-dossiers, fil d'Ariane) pour l'y ranger, comme dans l'Explorateur Windows."},
}

// FolderDragDrop : glisser-déposer des dossiers et documents (page Documents).
const FolderDragDrop = "glisser-deposer"

// Network : surveillance du réseau Tailscale (internal/netwatch).
const Network = "reseau"

// NetworkBlock : connexions signalées et blocage d'un appareil (netwatch).
const NetworkBlock = "reseau-blocage"

// AppMap : la carte de l'application dans l'Admin (internal/appmap).
const AppMap = "carte"

// Declared rend les fonctionnalités connues de cette version.
func Declared() []Feature { return append([]Feature(nil), declared...) }

// State : une fonctionnalité et son état sur cette instance.
type State struct {
	Feature
	On        bool
	ChangedAt time.Time // zéro : jamais changée
}

type entry struct {
	On        bool      `json:"on"`
	ChangedAt time.Time `json:"changed_at"`
}

// Service dit si une fonctionnalité est allumée. Un *Service nil les
// laisse toutes éteintes.
type Service struct {
	path string
	list []Feature

	mu      sync.RWMutex
	entries map[string]entry
}

// Open lit l'état dans path (absent : tout est éteint ; vide : en mémoire
// seulement). Avec un fichier illisible, le service rendu est utilisable,
// tout éteint, et l'erreur est à journaliser.
func Open(path string, list []Feature) (*Service, error) {
	s := &Service{path: path, list: list, entries: map[string]entry{}}
	if path == "" {
		return s, nil
	}
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return s, fmt.Errorf("fonctionnalités : %w", err)
	}
	var m map[string]entry
	if err := json.Unmarshal(b, &m); err != nil {
		return s, fmt.Errorf("fonctionnalités : %s illisible : %w", path, err)
	}
	if m != nil {
		s.entries = m
	}
	return s, nil
}

// Enabled : la fonctionnalité est déclarée et allumée sur cette instance.
func (s *Service) Enabled(id string) bool {
	if s == nil || !s.known(id) {
		return false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.entries[id].On
}

// List rend les fonctionnalités déclarées et leur état.
func (s *Service) List() []State {
	if s == nil {
		return nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]State, 0, len(s.list))
	for _, f := range s.list {
		e := s.entries[f.ID]
		out = append(out, State{Feature: f, On: e.On, ChangedAt: e.ChangedAt})
	}
	return out
}

// ErrUnknown : la fonctionnalité n'est pas déclarée dans cette version.
var ErrUnknown = errors.New("fonctionnalité inconnue")

// Set allume ou éteint une fonctionnalité, avec effet immédiat. L'état des
// fonctionnalités que cette version ne connaît pas est gardé (retour à une
// version antérieure). Si l'écriture échoue, rien ne change.
func (s *Service) Set(id string, on bool) error {
	if s == nil || !s.known(id) {
		return fmt.Errorf("%w : %q", ErrUnknown, id)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	next := maps.Clone(s.entries)
	next[id] = entry{On: on, ChangedAt: time.Now().UTC()}
	if err := s.write(next); err != nil {
		return fmt.Errorf("fonctionnalités : %w", err)
	}
	s.entries = next
	return nil
}

func (s *Service) known(id string) bool {
	for _, f := range s.list {
		if f.ID == id {
			return true
		}
	}
	return false
}

// write passe par un fichier voisin puis un renommage : une coupure ne
// laisse jamais un fichier à moitié écrit.
func (s *Service) write(m map[string]entry) error {
	if s.path == "" {
		return nil
	}
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	tmp := s.path + ".tmp"
	if err := privfs.WriteFile(tmp, append(b, '\n')); err != nil {
		return err
	}
	return os.Rename(tmp, s.path)
}
