package claudecode

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// Ticket « Sécu sandbox-claude-project-settings-copie » : le code d'un
// ticket a l'écriture sur sa copie de travail. Des réglages de projet de
// Claude Code qu'il y déposerait (.claude/settings.json : env vers un autre
// serveur, apiKeyHelper — une commande shell avec le réseau —, permissions
// élargies ; .mcp.json ; CLAUDE.local.md) seraient chargés par la session
// suivante, lancée dans ce dossier. Trois défenses : --setting-sources user
// (args), le refus de la copie ci-dessous, et <copie>/.claude en lecture
// seule dans le bac à sable.

// ErrProjectSettings : le dossier de la session porte des réglages de
// projet de Claude Code ; la session n'est pas lancée.
var ErrProjectSettings = errors.New("réglages de Claude Code dans le dossier de la session (.claude/, .mcp.json, CLAUDE.local.md) : session refusée — ticket « Sécu sandbox-claude-project-settings-copie »")

// projectSettingFiles : fichiers de réglages hors du dossier .claude.
var projectSettingFiles = []string{".mcp.json", "CLAUDE.local.md"}

// refuseProjectSettings : nil si dir ne porte aucun réglage de projet de
// Claude Code. Un .claude vide (créé par ensureProtectedDir) est admis ; un
// .claude qui n'est pas un vrai dossier (fichier, lien) ne l'est pas.
func refuseProjectSettings(dir string) error {
	for _, rel := range projectSettingFiles {
		if _, err := os.Lstat(filepath.Join(dir, rel)); err == nil {
			return fmt.Errorf("%w : %s", ErrProjectSettings, rel)
		} else if !os.IsNotExist(err) {
			return fmt.Errorf("%w : %s illisible : %v", ErrProjectSettings, rel, err)
		}
	}
	p := filepath.Join(dir, ".claude")
	fi, err := os.Lstat(p)
	switch {
	case os.IsNotExist(err):
		return nil
	case err != nil:
		return fmt.Errorf("%w : .claude illisible : %v", ErrProjectSettings, err)
	case !fi.IsDir():
		return fmt.Errorf("%w : .claude n'est pas un dossier", ErrProjectSettings)
	}
	entries, err := os.ReadDir(p)
	if err != nil {
		return fmt.Errorf("%w : .claude illisible : %v", ErrProjectSettings, err)
	}
	if len(entries) > 0 {
		return fmt.Errorf("%w : %s", ErrProjectSettings, filepath.ToSlash(filepath.Join(".claude", entries[0].Name())))
	}
	return nil
}

// ensureProtectedDir : <dir>/.claude, créé vide s'il manque, pour être
// monté en lecture seule (Protect). Un lien ou un fichier est refusé : le
// montage ne doit jamais suivre un lien vers un dossier de l'hôte.
func ensureProtectedDir(dir string) (string, error) {
	p := filepath.Join(dir, ".claude")
	fi, err := os.Lstat(p)
	switch {
	case os.IsNotExist(err):
		if err := os.Mkdir(p, 0o755); err != nil {
			return "", fmt.Errorf("création de %s : %w", p, err)
		}
		return p, nil
	case err != nil:
		return "", err
	case !fi.IsDir():
		return "", fmt.Errorf("%w : .claude n'est pas un dossier", ErrProjectSettings)
	}
	return p, nil
}
