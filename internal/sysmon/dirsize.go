package sysmon

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"
)

// DirSize : la taille d'un dossier (fichiers ordinaires, liens jamais
// suivis).
type DirSize struct {
	Path, Label string
	Bytes       int64
	Files       int64
	// Partial : une partie n'a pas pu être lue (droits, délai dépassé) :
	// la taille est un minimum.
	Partial  bool
	Err      string
	Children []DirSize
}

// MeasureDir mesure root et, jusqu'à depth niveaux, ses sous-dossiers
// (triés par taille décroissante).
func MeasureDir(ctx context.Context, root string, depth int) DirSize {
	d := DirSize{Path: root, Label: filepath.Base(root)}
	info, err := os.Lstat(root)
	if err != nil {
		d.Err = err.Error()
		return d
	}
	if !info.IsDir() {
		d.Err = "pas un dossier"
		return d
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		d.Partial = true
		d.Err = err.Error()
		return d
	}
	for _, e := range entries {
		if ctx.Err() != nil {
			d.Partial = true
			break
		}
		path := filepath.Join(root, e.Name())
		switch {
		case e.Type()&fs.ModeSymlink != 0:
			continue
		case e.IsDir():
			var child DirSize
			if depth > 0 {
				child = MeasureDir(ctx, path, depth-1)
			} else {
				child = walkTotal(ctx, path)
			}
			child.Label = e.Name()
			d.Bytes += child.Bytes
			d.Files += child.Files
			d.Partial = d.Partial || child.Partial || child.Err != ""
			if depth > 0 {
				d.Children = append(d.Children, child)
			}
		case e.Type().IsRegular():
			if fi, err := e.Info(); err == nil {
				d.Bytes += fi.Size()
				d.Files++
			} else {
				d.Partial = true
			}
		}
	}
	sort.SliceStable(d.Children, func(i, j int) bool { return d.Children[i].Bytes > d.Children[j].Bytes })
	return d
}

// walkTotal : taille totale d'un sous-arbre, sans détail.
func walkTotal(ctx context.Context, root string) DirSize {
	d := DirSize{Path: root, Label: filepath.Base(root)}
	err := filepath.WalkDir(root, func(path string, e fs.DirEntry, err error) error {
		if ctxErr := ctx.Err(); ctxErr != nil {
			d.Partial = true
			return ctxErr
		}
		if err != nil {
			d.Partial = true
			if e != nil && e.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if e.Type().IsRegular() {
			if fi, err := e.Info(); err == nil {
				d.Bytes += fi.Size()
				d.Files++
			} else {
				d.Partial = true
			}
		}
		return nil
	})
	if err != nil && !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) {
		d.Partial = true
	}
	return d
}

// DirRoot : un dossier à mesurer.
type DirRoot struct {
	Label, Path string
	Depth       int
}

// DirSizer mesure ses racines en arrière-plan (toutes les 10 min par
// défaut, chaque passage borné par Timeout, 2 min par défaut) : parcourir
// des dizaines de milliers de fichiers ne se fait pas pendant une requête.
type DirSizer struct {
	Roots    []DirRoot
	Interval time.Duration
	Timeout  time.Duration
	Now      func() time.Time

	mu    sync.Mutex
	sizes []DirSize
	at    time.Time
}

// Measure fait un passage.
func (s *DirSizer) Measure(ctx context.Context) {
	timeout := s.Timeout
	if timeout <= 0 {
		timeout = 2 * time.Minute
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	out := make([]DirSize, 0, len(s.Roots))
	for _, r := range s.Roots {
		d := MeasureDir(ctx, r.Path, r.Depth)
		if r.Label != "" {
			d.Label = r.Label
		}
		out = append(out, d)
	}
	now := time.Now
	if s.Now != nil {
		now = s.Now
	}
	s.mu.Lock()
	s.sizes, s.at = out, now()
	s.mu.Unlock()
}

// Run mesure tout de suite, puis à chaque intervalle.
func (s *DirSizer) Run(ctx context.Context) {
	interval := s.Interval
	if interval <= 0 {
		interval = 10 * time.Minute
	}
	s.Measure(ctx)
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.Measure(ctx)
		}
	}
}

// Sizes : le dernier passage et son heure (zéro : pas encore mesuré).
func (s *DirSizer) Sizes() ([]DirSize, time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]DirSize(nil), s.sizes...), s.at
}
