// Package privfs : droits privés des fichiers de Jarvis sous ~/.jarvis
// (SEC-11). Les journaux contiennent le lien de secours du propriétaire :
// ni eux ni leurs dossiers ne doivent être lisibles par un autre compte de
// la machine. os.MkdirAll et os.OpenFile ne corrigent jamais les droits
// de ce qui existe déjà, d'où les Chmod explicites et Tighten au démarrage.
package privfs

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

const (
	// DirMode : dossiers de ~/.jarvis.
	DirMode fs.FileMode = 0o700
	// FileMode : journaux et fichiers de configuration.
	FileMode fs.FileMode = 0o600
)

// MkdirAll crée dir (et ses parents) et le ramène en 0700, même s'il
// existait déjà ou si le masque du processus est permissif.
func MkdirAll(dir string) error {
	if err := os.MkdirAll(dir, DirMode); err != nil {
		return err
	}
	return os.Chmod(dir, DirMode)
}

// OpenLog ouvre path en ajout (créé au besoin, dossier parent en 0700) et
// le ramène en 0600.
func OpenLog(path string) (*os.File, error) {
	if err := MkdirAll(filepath.Dir(path)); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, FileMode)
	if err != nil {
		return nil, err
	}
	if err := f.Chmod(FileMode); err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

// WriteFile écrit data dans path (dossier parent en 0700), fichier en 0600.
func WriteFile(path string, data []byte) error {
	if err := MkdirAll(filepath.Dir(path)); err != nil {
		return err
	}
	if err := os.WriteFile(path, data, FileMode); err != nil {
		return err
	}
	return os.Chmod(path, FileMode)
}

// Tighten resserre les droits de root (~/.jarvis) : la racine et ses
// sous-dossiers directs en 0700, ses fichiers et ceux de root/logs en
// 0600. Rien n'est élargi (un fichier déjà plus strict reste tel quel),
// les liens symboliques ne sont jamais suivis, et l'on ne descend pas
// dans les copies de travail (un dossier parent en 0700 suffit à en
// interdire la traversée). Rend les chemins modifiés ; racine absente :
// rien à faire. Les erreurs par entrée sont réunies sans interrompre la
// passe.
func Tighten(root string) ([]string, error) {
	if root == "" {
		return nil, errors.New("privfs: racine vide")
	}
	fi, err := os.Lstat(root)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !fi.IsDir() {
		return nil, fmt.Errorf("privfs: %s n'est pas un dossier", root)
	}
	var changed []string
	var errs []error
	fix := func(path string, mode fs.FileMode, info fs.FileInfo) {
		if info.Mode().Perm()&0o077 == 0 {
			return
		}
		if err := os.Chmod(path, mode); err != nil {
			errs = append(errs, err)
			return
		}
		changed = append(changed, path)
	}
	fix(root, DirMode, fi)

	pass := func(dir string) {
		entries, err := os.ReadDir(dir)
		if err != nil {
			errs = append(errs, err)
			return
		}
		for _, e := range entries {
			path := filepath.Join(dir, e.Name())
			info, err := os.Lstat(path)
			if err != nil {
				errs = append(errs, err)
				continue
			}
			switch {
			case info.Mode()&fs.ModeSymlink != 0:
				// jamais suivi
			case info.IsDir():
				fix(path, DirMode, info)
			case info.Mode().IsRegular():
				fix(path, FileMode, info)
			}
		}
	}
	pass(root)
	if info, err := os.Lstat(filepath.Join(root, "logs")); err == nil && info.IsDir() {
		pass(filepath.Join(root, "logs"))
	}
	return changed, errors.Join(errs...)
}
