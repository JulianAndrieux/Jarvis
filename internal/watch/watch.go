// Package watch surveille un dossier local et confie chaque nouveau fichier
// trouvé à une fonction de traitement — l'ingestion automatique demandée
// ("un job qui tourne à chaque fois qu'un document est uploadé dans un
// dossier"). Aucune dépendance de notification système (fsnotify...) :
// un simple sondage périodique + déplacement de fichiers suffit et reste
// remplaçable en un jour, cohérent avec "primitives, pas de dépendances
// lourdes".
package watch

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// DefaultInterval est l'intervalle de sondage par défaut.
const DefaultInterval = 5 * time.Second

// Watcher sonde Dir à intervalles réguliers pour de nouveaux fichiers
// (de tout type, cf. isDocument) et les confie à OnFile. Aucun état persistant n'est nécessaire
// pour savoir quels fichiers ont déjà été traités : un fichier trouvé
// est immédiatement déplacé hors de Dir (voir processFile), donc un
// fichier encore présent à un sondage est forcément nouveau.
//
// Les sous-dossiers sont parcourus (ticket « dossiers ») : relDir dit à
// OnFile où se trouvait le fichier (« Factures/2025 », "" à la racine), et
// les dossiers de rangement (processed/, failed/, duplicates/) reprennent
// la même arborescence.
type Watcher struct {
	Dir      string
	Interval time.Duration // 0 -> DefaultInterval
	// OnFile traite un fichier trouvé (dossier relatif, nom, contenu). Une
	// erreur envoie le fichier dans Dir/failed/<relDir>/ plutôt que
	// Dir/processed/<relDir>/ — jamais perdu, jamais retraité en boucle
	// indéfiniment ; une erreur ErrDuplicate (fichier déjà présent) dans
	// Dir/duplicates/<relDir>/.
	OnFile func(ctx context.Context, relDir, filename string, content []byte) error
	// Backlog, s'il est donné, rend le nombre de documents en attente de
	// traitement ; au-delà de MaxBacklog (0 : sans limite), les fichiers
	// restent sur le disque jusqu'au passage suivant. Un import de
	// dizaines de milliers de fichiers ne remplit donc pas la file d'un
	// coup — un redémarrage marquerait en échec tout ce qui y attend.
	Backlog    func(ctx context.Context) (int, error)
	MaxBacklog int
	// Logf, si non-nil, reçoit les messages de progression/erreur.
	Logf func(format string, args ...any)
}

// ErrDuplicate : OnFile signale un fichier déjà présent (même contenu) —
// rangé dans duplicates/, ce n'est pas un échec.
var ErrDuplicate = errors.New("déjà présent")

// reserved : les dossiers de travail du watcher, à la racine de Dir.
var reserved = map[string]bool{".processing": true, "processed": true, "failed": true, "duplicates": true}

// Run sonde Dir jusqu'à ce que ctx soit annulé — un premier passage a
// lieu immédiatement (pas d'attente du premier Interval), pour traiter
// sans délai les fichiers déjà présents au démarrage.
func (w *Watcher) Run(ctx context.Context) error {
	interval := w.Interval
	if interval == 0 {
		interval = DefaultInterval
	}
	for {
		w.tick(ctx)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(interval):
		}
	}
}

func (w *Watcher) tick(ctx context.Context) {
	free := -1 // sans limite
	if w.MaxBacklog > 0 && w.Backlog != nil {
		n, err := w.Backlog(ctx)
		if err != nil {
			w.logf("watch: arriéré illisible, aucun fichier pris : %v", err)
			return
		}
		free = w.MaxBacklog - n
		if free <= 0 {
			return
		}
	}
	// WalkDir parcourt en ordre lexical ; les liens symboliques ne sont
	// jamais suivis (ni fichiers ni dossiers : rien hors de Dir).
	err := filepath.WalkDir(w.Dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			w.logf("watch: %s: %v", path, err)
			if d != nil && d.IsDir() && path != w.Dir {
				return filepath.SkipDir
			}
			return nil
		}
		if path == w.Dir {
			return nil
		}
		rel, rerr := filepath.Rel(w.Dir, path)
		if rerr != nil {
			return nil
		}
		if d.IsDir() {
			if strings.HasPrefix(d.Name(), ".") || (filepath.Dir(rel) == "." && reserved[d.Name()]) {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() || !isDocument(d.Name()) {
			return nil
		}
		if free == 0 {
			return filepath.SkipAll
		}
		relDir := filepath.ToSlash(filepath.Dir(rel))
		if relDir == "." {
			relDir = ""
		}
		if w.processFile(ctx, relDir, d.Name()) && free > 0 {
			free--
		}
		if ctx.Err() != nil {
			return filepath.SkipAll
		}
		return nil
	})
	if err != nil {
		w.logf("watch: parcours de %s: %v", w.Dir, err)
	}
}

// isDocument écarte ce qui n'est pas (encore) un document à ingérer :
// fichiers cachés (.DS_Store, verrous LibreOffice ".~lock..."), verrous
// d'Office ("~$..."), téléchargements ou copies en cours. Tout le reste
// est ingéré, quel que soit son type (jalon 25).
func isDocument(name string) bool {
	if strings.HasPrefix(name, ".") || strings.HasPrefix(name, "~$") {
		return false
	}
	switch strings.ToLower(filepath.Ext(name)) {
	case ".crdownload", ".part", ".download", ".tmp":
		return false
	}
	return true
}

// processFile déplace name hors de Dir avant même de le lire (protège
// contre un double traitement si un fichier est encore en cours
// d'écriture ou si deux sondages se chevauchent), puis le confie à
// OnFile et range le résultat dans processed/ ou failed/.
//
// Rend vrai si le fichier a pris une place dans la file (tout sauf un
// doublon, ou un fichier qu'un autre passage a déjà réclamé).
func (w *Watcher) processFile(ctx context.Context, relDir, name string) bool {
	claimDir := filepath.Join(w.Dir, ".processing", filepath.FromSlash(relDir))
	if err := os.MkdirAll(claimDir, 0o755); err != nil {
		w.logf("watch: create %s: %v", claimDir, err)
		return false
	}
	claimed := filepath.Join(claimDir, name)
	if err := os.Rename(filepath.Join(w.Dir, filepath.FromSlash(relDir), name), claimed); err != nil {
		// Déjà réclamé par un passage précédent (ou disparu) — rien à faire.
		return false
	}

	content, err := os.ReadFile(claimed)
	if err != nil {
		w.logf("watch: read %s: %v", name, err)
		w.moveTo(claimed, relDir, name, "failed")
		return true
	}

	if err := w.OnFile(ctx, relDir, name, content); err != nil {
		if errors.Is(err, ErrDuplicate) {
			w.logf("watch: %s : %v", path.Join(relDir, name), err)
			w.moveTo(claimed, relDir, name, "duplicates")
			return false
		}
		w.logf("watch: process %s: %v", path.Join(relDir, name), err)
		w.moveTo(claimed, relDir, name, "failed")
		return true
	}

	w.moveTo(claimed, relDir, name, "processed")
	return true
}

// moveTo déplace from vers Dir/subdir/relDir/name, sans jamais écraser un
// fichier existant du même nom (suffixe l'horodatage si besoin) — un
// nom de fichier réutilisé (même document redéposé plus tard) ne doit
// jamais effacer silencieusement une trace précédente.
func (w *Watcher) moveTo(from, relDir, name, subdir string) {
	dir := filepath.Join(w.Dir, subdir, filepath.FromSlash(relDir))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		w.logf("watch: create %s: %v", dir, err)
		return
	}

	dest := filepath.Join(dir, name)
	if _, err := os.Stat(dest); err == nil {
		ext := filepath.Ext(name)
		base := strings.TrimSuffix(name, ext)
		dest = filepath.Join(dir, fmt.Sprintf("%s-%s%s", base, strconv.FormatInt(time.Now().UnixNano(), 10), ext))
	}

	if err := os.Rename(from, dest); err != nil {
		w.logf("watch: move %s to %s: %v", from, dest, err)
	}
}

func (w *Watcher) logf(format string, args ...any) {
	if w.Logf != nil {
		w.Logf(format, args...)
	}
}
