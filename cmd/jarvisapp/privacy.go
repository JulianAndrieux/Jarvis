package main

import (
	"path/filepath"

	"github.com/JulianAndrieux/Jarvis/internal/privfs"
)

// tightenJarvisDir ramène ~/.jarvis à des droits privés au démarrage
// (SEC-11) : le lien de secours du propriétaire est écrit dans le journal,
// qui ne doit être lisible par aucun autre compte. Jamais fatal.
func tightenJarvisDir(home string, logf func(string, ...any)) {
	if home == "" {
		return
	}
	changed, err := privfs.Tighten(filepath.Join(home, ".jarvis"))
	if len(changed) > 0 {
		logf("jarvisapp: droits de ~/.jarvis resserrés (%d chemin(s), SEC-11)", len(changed))
	}
	if err != nil {
		logf("jarvisapp: avertissement — droits de ~/.jarvis : %v", err)
	}
}
