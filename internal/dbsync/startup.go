package dbsync

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// Inputs : ce que le démarrage sait des deux bases.
type Inputs struct {
	// LocalConfigured : une URI de base locale est donnée. Sans elle,
	// comportement d'avant : Atlas seul.
	LocalConfigured bool
	LocalOK         bool
	LocalErr        error
	AtlasOK         bool
	AtlasErr        error
	// Marker : un repli sur Atlas a eu lieu (FallbackMarker présent).
	Marker bool
	// State : l'état de la réplication dans la base locale (nil : jamais
	// initialisée).
	State *State
	// Sync : la réplication est activée (--db-sync). Désactivée (instances
	// de contrôle), la base locale est seulement utilisée si elle répond.
	Sync bool
}

// Plan : ce que le démarrage doit faire avant de servir.
type Plan struct {
	// UseLocal : les stores reçoivent l'URI locale (sinon celle d'Atlas).
	UseLocal bool
	// SeedFromAtlas : convergence complète Atlas → local avant de servir.
	SeedFromAtlas bool
	// BackupBeforeSeed : sauvegarder la base locale avant ce seed (des
	// écritures locales jamais répliquées seraient sinon perdues).
	BackupBeforeSeed bool
	// StartReplication : lancer le réplicateur local → Atlas.
	StartReplication bool
	// WriteFallbackMarker : repli sur Atlas, à noter pour le démarrage
	// suivant.
	WriteFallbackMarker bool
	// RemoveFallbackMarker : le repli est réglé (une fois le seed fait).
	RemoveFallbackMarker bool
}

// Decide : le plan de démarrage. Fonction pure.
//
// Le repli ne se décide qu'au démarrage : basculer à chaud entre deux bases
// sans coordination ferait diverger les données.
func Decide(in Inputs) (Plan, error) {
	if !in.LocalConfigured {
		if !in.AtlasOK {
			return Plan{}, fmt.Errorf("dbsync: Atlas injoignable : %v", in.AtlasErr)
		}
		return Plan{}, nil
	}
	if !in.LocalOK {
		if !in.AtlasOK {
			return Plan{}, fmt.Errorf("dbsync: aucune base joignable — locale : %v ; Atlas : %v", in.LocalErr, in.AtlasErr)
		}
		// Repli : Atlas sert, il fera foi au retour de la base locale.
		return Plan{WriteFallbackMarker: in.Sync}, nil
	}
	if !in.Sync {
		return Plan{UseLocal: true}, nil
	}
	if !in.AtlasOK {
		// Pas de seed possible. Déjà initialisée et sans repli en suspens :
		// la réplication rattrapera Atlas quand il reviendra.
		if in.State != nil && !in.Marker {
			return Plan{UseLocal: true, StartReplication: true}, nil
		}
		return Plan{UseLocal: true}, nil
	}
	if in.Marker {
		return Plan{UseLocal: true, BackupBeforeSeed: true, SeedFromAtlas: true, RemoveFallbackMarker: true, StartReplication: true}, nil
	}
	if in.State == nil {
		return Plan{UseLocal: true, SeedFromAtlas: true, StartReplication: true}, nil
	}
	return Plan{UseLocal: true, StartReplication: true}, nil
}

// FallbackMarker : le fichier qui note un repli sur Atlas
// (~/.jarvis/db-fallback.json).
type FallbackMarker struct {
	Path string
}

// FallbackInfo : le contenu du marqueur.
type FallbackInfo struct {
	Since  time.Time `json:"since"`
	Reason string    `json:"reason"`
}

// Exists : le marqueur est présent.
func (m FallbackMarker) Exists() bool {
	_, err := os.Stat(m.Path)
	return err == nil
}

// Read : le contenu du marqueur.
func (m FallbackMarker) Read() (FallbackInfo, error) {
	var info FallbackInfo
	b, err := os.ReadFile(m.Path)
	if err != nil {
		return info, err
	}
	return info, json.Unmarshal(b, &info)
}

// Write écrit le marqueur (0600, écriture atomique). Un marqueur déjà
// présent garde sa date d'origine : le repli a commencé à ce moment-là.
func (m FallbackMarker) Write(since time.Time, reason string) error {
	if prev, err := m.Read(); err == nil && !prev.Since.IsZero() {
		since = prev.Since
	}
	b, err := json.MarshalIndent(FallbackInfo{Since: since, Reason: reason}, "", "  ")
	if err != nil {
		return err
	}
	dir := filepath.Dir(m.Path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".db-fallback-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), m.Path)
}

// Remove retire le marqueur (sans erreur s'il n'existe pas).
func (m FallbackMarker) Remove() error {
	err := os.Remove(m.Path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}
