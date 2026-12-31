package secaudit

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// State : ce que l'agent sécurité garde d'un passage à l'autre (fichier
// local 0600) — un redémarrage ne relance pas un audit déjà fait.
type State struct {
	// LastCommit : le commit de main audité en dernier (avec succès).
	LastCommit string    `json:"last_commit,omitempty"`
	LastAudit  time.Time `json:"last_audit,omitempty"` // dernier audit réussi
	LastFull   time.Time `json:"last_full,omitempty"`  // dernier audit complet réussi
	LastTry    time.Time `json:"last_try,omitempty"`
	LastError  string    `json:"last_error,omitempty"`
	Summary    string    `json:"summary,omitempty"`
	Findings   []Finding `json:"findings,omitempty"`
	Created    []string  `json:"created,omitempty"` // tickets créés au dernier audit
	CostUSD    float64   `json:"cost_usd,omitempty"`
}

// LoadState lit l'état ; absent : état vide. Illisible : mis de côté en
// « .bad » (l'historique repart de zéro) et l'erreur est rendue.
func LoadState(path string) (State, error) {
	var s State
	if path == "" {
		return s, nil
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return s, fmt.Errorf("secaudit: état : %w", err)
	}
	if err := json.Unmarshal(data, &s); err != nil {
		os.Rename(path, path+".bad")
		return State{}, fmt.Errorf("secaudit: état illisible (mis de côté en .bad) : %w", err)
	}
	return s, nil
}

// SaveState écrit l'état (0600, fichier temporaire puis renommage) ;
// chemin vide : rien.
func SaveState(path string, s State) error {
	if path == "" {
		return nil
	}
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return fmt.Errorf("secaudit: état : %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("secaudit: état : %w", err)
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".security-audit-*")
	if err != nil {
		return fmt.Errorf("secaudit: état : %w", err)
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return fmt.Errorf("secaudit: état : %w", err)
	}
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return fmt.Errorf("secaudit: état : %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("secaudit: état : %w", err)
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return fmt.Errorf("secaudit: état : %w", err)
	}
	return nil
}
