package deploy

import (
	"fmt"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/JulianAndrieux/Jarvis/internal/tickets"
)

// checkNoCgo refuse (tickets.ErrCgoRefused) un arbre à compiler qui
// contient un .go important "C" ou un source non Go que le go tool
// compilerait ou lierait (.c, .h, .s, .syso…) — ticket « Sécu
// deploy-cgo-include-hors-commit ». Seuls les dossiers « . » sont sautés :
// ils ne sont pas importables. testdata, vendor et « _x » ne sont ignorés
// par le go tool que pour ./... ; un import explicite les compile. Ce
// contrôle lit l'arbre exporté, pas le diff : un .gitattributes ne peut pas
// le masquer. Un .go qui ne se parse pas est laissé à go build.
func checkNoCgo(src string) error {
	var found []string
	err := filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		name := d.Name()
		if d.IsDir() {
			if p != src && strings.HasPrefix(name, ".") {
				return filepath.SkipDir
			}
			return nil
		}
		rel, err := filepath.Rel(src, p)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if tickets.IsNonGoSourcePath(rel) {
			found = append(found, rel)
			return nil
		}
		if !strings.HasSuffix(name, ".go") {
			return nil
		}
		f, _ := parser.ParseFile(token.NewFileSet(), p, nil, parser.ImportsOnly)
		if f == nil {
			return nil
		}
		for _, imp := range f.Imports {
			if v, err := strconv.Unquote(imp.Path.Value); err == nil && v == "C" {
				found = append(found, rel)
				break
			}
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("contrôle cgo de l'arbre impossible : %w", err)
	}
	if len(found) > 0 {
		return fmt.Errorf("%w : %s", tickets.ErrCgoRefused, strings.Join(found, ", "))
	}
	return nil
}
