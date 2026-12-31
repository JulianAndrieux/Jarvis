package formats

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// Sécurité des macros du profil LibreOffice de Jarvis (audit SEC-13) :
// niveau « très élevé » (3 : seules les macros de dossiers de confiance,
// et Jarvis n'en déclare aucun) et exécution des macros désactivée. Forcé
// avant chaque lancement : un document importé ne peut ni exécuter de
// macro, ni abaisser le réglage pour la conversion suivante.
const (
	macroItemPath = "/org.openoffice.Office.Common/Security/Scripting"
	xcuHeader     = `<?xml version="1.0" encoding="UTF-8"?>
<oor:items xmlns:oor="http://openoffice.org/2001/registry" xmlns:xs="http://www.w3.org/2001/XMLSchema" xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance">
`
	xcuFooter = "</oor:items>"
)

var macroItems = `<item oor:path="` + macroItemPath + `"><prop oor:name="MacroSecurityLevel" oor:op="fuse"><value>3</value></prop></item>
<item oor:path="` + macroItemPath + `"><prop oor:name="DisableMacrosExecution" oor:op="fuse"><value>true</value></prop></item>
`

// macroLine : une ligne d'item qui règle l'une de ces deux propriétés
// (LibreOffice écrit un item par ligne).
var macroLine = regexp.MustCompile(`(?m)^[ \t]*<item[^>]*oor:path="` + regexp.QuoteMeta(macroItemPath) +
	`"[^>]*>\s*<prop[^>]*oor:name="(MacroSecurityLevel|DisableMacrosExecution)".*\r?\n?`)

// ensureMacroSecurity force le réglage dans <profile>/user/
// registrymodifications.xcu, en gardant les autres réglages.
func ensureMacroSecurity(profile string) error {
	dir := filepath.Join(profile, "user")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("formats: profil libreoffice : %w", err)
	}
	os.Chmod(profile, 0o700)
	os.Chmod(dir, 0o700)
	path := filepath.Join(dir, "registrymodifications.xcu")
	content := xcuHeader + macroItems + xcuFooter + "\n"
	if b, err := os.ReadFile(path); err == nil {
		s := string(b)
		if end := strings.LastIndex(s, xcuFooter); end >= 0 && strings.Contains(s[:end], "<oor:items") {
			head := macroLine.ReplaceAllString(s[:end], "")
			if !strings.HasSuffix(head, "\n") {
				head += "\n"
			}
			content = head + macroItems + xcuFooter + "\n"
		}
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("formats: profil libreoffice : %w", err)
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(content), 0o600); err != nil {
		return fmt.Errorf("formats: profil libreoffice : %w", err)
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		return fmt.Errorf("formats: profil libreoffice : %w", err)
	}
	return os.Chmod(path, 0o600)
}
