package workspace

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"
)

// FreshTempl (tickets.TemplFreshness) : parmi paths, les fichiers *_templ.go
// identiques octet pour octet à la sortie d'une nouvelle exécution de
// `templ generate ./...` dans dir. Ticket « Sécu relecture-auto-exclusion-
// templ-go-par-so » : la relecture automatique ne retire plus que ces
// fichiers-là ; un x_templ.go écrit à la main, sans .templ frère ou
// différent de ce que templ produit, reste relu.
//
// Chaque candidat et son .templ frère doivent être des fichiers ordinaires
// dans dir (ni lien, ni dossier). Après la génération, tous les _templ.go
// de la copie retrouvent leur contenu d'avant et ceux que la génération a
// créés sont supprimés : ce qui sera commité reste exactement ce que le
// diff relu montre. templ absent : rien n'est prouvé, sans erreur ; échec
// de la génération : erreur, rien n'est prouvé.
//
// Ticket « Sécu relecture-templ-fraicheur-dossier-ignore » : comparer
// avant et après ne prouvait rien pour un fichier que templ ne touche pas
// (dossier _x, .x, vendor, testdata, mode paresseux, échec partiel) : il
// restait égal à lui-même, quel que soit son contenu. Les candidats sont
// donc supprimés avant la génération ; seul est frais un candidat recréé
// par elle, fichier ordinaire identique octet pour octet à l'original.
// Tout autre reste relu. Les candidats sont toujours remis (contenu,
// droits), y compris si la suppression ou la génération échoue.
//
// FreshTempl ne prouve que la fraîcheur : que le .templ fasse partie du
// travail relu et commité est vérifié par tickets.generatedFiles (ticket
// « Sécu relecture-templ-source-ignoree-hors-diff »).
func (c Checker) FreshTempl(ctx context.Context, dir string, paths []string) ([]string, error) {
	root, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return nil, err
	}
	var cands []string
	before := map[string][]byte{}
	modes := map[string]fs.FileMode{}
	for _, p := range paths {
		if !templCandidate(root, p) {
			continue
		}
		full := filepath.Join(root, filepath.FromSlash(p))
		fi, err := os.Lstat(full)
		if err != nil {
			continue
		}
		b, err := os.ReadFile(full)
		if err != nil {
			continue
		}
		cands = append(cands, p)
		before[p], modes[p] = b, fi.Mode().Perm()
	}
	if len(cands) == 0 {
		return nil, nil
	}
	gen := c.TemplGenerate
	if gen == nil {
		if _, err := exec.LookPath("templ"); err != nil {
			return nil, nil
		}
		gen = func(ctx context.Context, dir string) (string, bool) {
			return c.run(ctx, dir, "templ", "generate", "./...")
		}
	}
	snap, err := snapshotTempl(root)
	if err != nil {
		return nil, err
	}
	// Les candidats sont supprimés : seul un fichier que la génération
	// recrée peut être prouvé frais (leur photo sert à la remise en état).
	for _, p := range cands {
		if err := os.Remove(filepath.Join(root, filepath.FromSlash(p))); err != nil {
			rerr := restoreTempl(root, snap)
			cerr := restoreCandidates(root, cands, before, modes)
			return nil, errors.Join(err, rerr, cerr)
		}
	}
	out, ok := gen(ctx, root)
	// Remise en état avant tout verdict, même en cas d'échec.
	rerr := restoreTempl(root, snap)
	cerr := restoreCandidates(root, cands, before, modes)
	if !ok {
		return nil, fmt.Errorf("templ generate : échec\n%s", c.clip(out))
	}
	if err := errors.Join(rerr, cerr); err != nil {
		return nil, err
	}
	var fresh []string
	for _, p := range cands {
		// snap.after n'a d'entrée que pour un fichier ordinaire présent
		// après la génération : le candidat ayant été supprimé avant, c'est
		// la preuve que templ l'a recréé.
		if regen, ok := snap.after[p]; ok && bytes.Equal(regen, before[p]) {
			fresh = append(fresh, p)
		}
	}
	return fresh, nil
}

// templCandidate : p (chemin git, « / ») est un *_templ.go au chemin
// propre et relatif, fichier ordinaire sous root sans lien sur le trajet,
// avec un .templ frère lui aussi ordinaire.
func templCandidate(root, p string) bool {
	base := path.Base(p)
	if !strings.HasSuffix(base, "_templ.go") || base == "_templ.go" || p != path.Clean(p) || path.IsAbs(p) || p == ".." || strings.HasPrefix(p, "../") {
		return false
	}
	if templSkippedPath(p) {
		return false
	}
	src := strings.TrimSuffix(p, "_templ.go") + ".templ"
	for _, q := range []string{p, src} {
		full := filepath.Join(root, filepath.FromSlash(q))
		fi, err := os.Lstat(full)
		if err != nil || !fi.Mode().IsRegular() {
			return false
		}
		// Un dossier intermédiaire en lien symbolique sortirait de la copie.
		if real, err := filepath.EvalSymlinks(full); err != nil || real != full {
			return false
		}
	}
	return true
}

// templSkippedPath : un élément de p (dossier ou fichier) que templ
// generate et les motifs ./... sautent, mais qu'un import explicite fait
// compiler (« . » ou « _ » en tête, vendor, node_modules, testdata) —
// ticket « Sécu relecture-templ-fraicheur-dossier-ignore ». Même règle que
// tickets.templSkippedByTool, à garder alignée. Elle couvre aussi .git et
// node_modules, que walkTempl saute : un candidat est toujours photographié.
func templSkippedPath(p string) bool {
	for _, s := range strings.Split(p, "/") {
		if strings.HasPrefix(s, ".") || strings.HasPrefix(s, "_") ||
			s == "vendor" || s == "node_modules" || s == "testdata" {
			return true
		}
	}
	return false
}

// restoreCandidates remet chaque candidat à son contenu et à ses droits
// d'origine, quoi que la génération ait laissé à sa place (rien, un lien,
// un autre contenu). Indépendante de la photo de restoreTempl.
func restoreCandidates(root string, cands []string, before map[string][]byte, modes map[string]fs.FileMode) error {
	var errs []error
	for _, p := range cands {
		full := filepath.Join(root, filepath.FromSlash(p))
		if err := restoreCandidate(full, before[p], modes[p]); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func restoreCandidate(full string, old []byte, mode fs.FileMode) error {
	fi, err := os.Lstat(full)
	switch {
	case os.IsNotExist(err):
		if err := os.WriteFile(full, old, mode); err != nil {
			return err
		}
	case err != nil:
		return err
	case !fi.Mode().IsRegular():
		if err := os.RemoveAll(full); err != nil {
			return err
		}
		if err := os.WriteFile(full, old, mode); err != nil {
			return err
		}
	default:
		b, err := os.ReadFile(full)
		if err != nil {
			return err
		}
		if !bytes.Equal(b, old) {
			if err := os.WriteFile(full, old, mode); err != nil {
				return err
			}
		}
	}
	// os.WriteFile ne change pas les droits d'un fichier existant.
	return os.Chmod(full, mode)
}

// templSnapshot : les _templ.go ordinaires de la copie avant la génération
// (contenu, permissions), puis leur contenu régénéré (after).
type templSnapshot struct {
	files map[string][]byte
	modes map[string]fs.FileMode
	after map[string][]byte
	// other : entrées *_templ.go qui ne sont pas des fichiers ordinaires
	// (liens…) : laissées telles quelles.
	other map[string]bool
}

// walkTempl appelle fn pour chaque fichier ordinaire *_templ.go sous root
// (chemin relatif en « / »), hors .git et node_modules.
func walkTempl(root string, fn func(rel, full string, mode fs.FileMode) error) error {
	return filepath.WalkDir(root, func(full string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if full != root && (d.Name() == ".git" || d.Name() == "node_modules") {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(d.Name(), "_templ.go") {
			return nil
		}
		rel, err := filepath.Rel(root, full)
		if err != nil {
			return err
		}
		return fn(filepath.ToSlash(rel), full, d.Type())
	})
}

func snapshotTempl(root string) (*templSnapshot, error) {
	s := &templSnapshot{files: map[string][]byte{}, modes: map[string]fs.FileMode{}, after: map[string][]byte{}, other: map[string]bool{}}
	err := walkTempl(root, func(rel, full string, typ fs.FileMode) error {
		if !typ.IsRegular() {
			s.other[rel] = true
			return nil
		}
		fi, err := os.Lstat(full)
		if err != nil {
			return err
		}
		b, err := os.ReadFile(full)
		if err != nil {
			return err
		}
		s.files[rel], s.modes[rel] = b, fi.Mode().Perm()
		return nil
	})
	return s, err
}

// restoreTempl note le contenu régénéré des _templ.go, puis remet ceux
// d'avant et supprime ceux que la génération a créés.
func restoreTempl(root string, s *templSnapshot) error {
	var created []string
	err := walkTempl(root, func(rel, full string, typ fs.FileMode) error {
		if s.other[rel] {
			return nil
		}
		old, existed := s.files[rel]
		if !existed {
			created = append(created, full)
			return nil
		}
		if !typ.IsRegular() {
			// Remplacé par autre chose qu'un fichier : on remet le fichier.
			if err := os.Remove(full); err != nil {
				return err
			}
			return os.WriteFile(full, old, s.modes[rel])
		}
		b, err := os.ReadFile(full)
		if err != nil {
			return err
		}
		s.after[rel] = b
		if !bytes.Equal(b, old) {
			return os.WriteFile(full, old, s.modes[rel])
		}
		return nil
	})
	if err != nil {
		return err
	}
	for _, f := range created {
		if err := os.Remove(f); err != nil {
			return err
		}
	}
	// Un _templ.go supprimé par la génération est remis.
	for rel, old := range s.files {
		full := filepath.Join(root, filepath.FromSlash(rel))
		if _, err := os.Lstat(full); os.IsNotExist(err) {
			if err := os.WriteFile(full, old, s.modes[rel]); err != nil {
				return err
			}
		}
	}
	return nil
}
