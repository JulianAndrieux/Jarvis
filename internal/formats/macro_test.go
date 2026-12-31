package formats

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func readXCU(t *testing.T, profile string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(profile, "user", "registrymodifications.xcu"))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func assertMacrosLocked(t *testing.T, xcu string) {
	t.Helper()
	for _, want := range []string{
		`<prop oor:name="MacroSecurityLevel" oor:op="fuse"><value>3</value></prop>`,
		`<prop oor:name="DisableMacrosExecution" oor:op="fuse"><value>true</value></prop>`,
	} {
		if n := strings.Count(xcu, want); n != 1 {
			t.Errorf("%s présent %d fois :\n%s", want, n, xcu)
		}
	}
	if !strings.Contains(xcu, `oor:path="/org.openoffice.Office.Common/Security/Scripting"`) {
		t.Errorf("chemin Security/Scripting absent :\n%s", xcu)
	}
	if !strings.HasSuffix(strings.TrimSpace(xcu), "</oor:items>") {
		t.Errorf("fichier mal fermé :\n%s", xcu)
	}
}

func TestEnsureMacroSecurity_WritesNewProfile(t *testing.T) {
	profile := filepath.Join(t.TempDir(), "profil")
	if err := ensureMacroSecurity(profile); err != nil {
		t.Fatal(err)
	}
	xcu := readXCU(t, profile)
	if !strings.HasPrefix(xcu, `<?xml version="1.0" encoding="UTF-8"?>`) || !strings.Contains(xcu, `xmlns:oor="http://openoffice.org/2001/registry"`) {
		t.Fatalf("en-tête incomplet :\n%s", xcu)
	}
	assertMacrosLocked(t, xcu)
	fi, _ := os.Stat(filepath.Join(profile, "user", "registrymodifications.xcu"))
	if fi.Mode().Perm() != 0o600 {
		t.Errorf("droits = %v", fi.Mode().Perm())
	}
	di, _ := os.Stat(filepath.Join(profile, "user"))
	if di.Mode().Perm() != 0o700 {
		t.Errorf("droits du dossier = %v", di.Mode().Perm())
	}
}

func TestEnsureMacroSecurity_ReplacesLowLevelKeepsOtherItems(t *testing.T) {
	profile := t.TempDir()
	os.MkdirAll(filepath.Join(profile, "user"), 0o700)
	existing := `<?xml version="1.0" encoding="UTF-8"?>
<oor:items xmlns:oor="http://openoffice.org/2001/registry" xmlns:xs="http://www.w3.org/2001/XMLSchema" xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance">
<item oor:path="/org.openoffice.Office.Common/Misc"><prop oor:name="FirstRun" oor:op="fuse"><value>false</value></prop></item>
<item oor:path="/org.openoffice.Office.Common/Security/Scripting"><prop oor:name="MacroSecurityLevel" oor:op="fuse"><value>0</value></prop></item>
<item oor:path="/org.openoffice.Office.Common/Security/Scripting"><prop oor:name="DisableMacrosExecution" oor:op="fuse"><value>false</value></prop></item>
</oor:items>
`
	os.WriteFile(filepath.Join(profile, "user", "registrymodifications.xcu"), []byte(existing), 0o644)
	if err := ensureMacroSecurity(profile); err != nil {
		t.Fatal(err)
	}
	xcu := readXCU(t, profile)
	assertMacrosLocked(t, xcu)
	if strings.Contains(xcu, "<value>0</value>") || strings.Contains(xcu, `"DisableMacrosExecution" oor:op="fuse"><value>false`) {
		t.Fatalf("ancien réglage gardé :\n%s", xcu)
	}
	if !strings.Contains(xcu, `<prop oor:name="FirstRun" oor:op="fuse"><value>false</value></prop>`) {
		t.Fatalf("autre réglage perdu :\n%s", xcu)
	}
}

func TestEnsureMacroSecurity_Idempotent(t *testing.T) {
	profile := t.TempDir()
	for i := 0; i < 3; i++ {
		if err := ensureMacroSecurity(profile); err != nil {
			t.Fatal(err)
		}
	}
	assertMacrosLocked(t, readXCU(t, profile))
}

func TestEnsureMacroSecurity_CorruptFileRewritten(t *testing.T) {
	profile := t.TempDir()
	os.MkdirAll(filepath.Join(profile, "user"), 0o700)
	os.WriteFile(filepath.Join(profile, "user", "registrymodifications.xcu"), []byte("<oor:items><item"), 0o600)
	if err := ensureMacroSecurity(profile); err != nil {
		t.Fatal(err)
	}
	xcu := readXCU(t, profile)
	assertMacrosLocked(t, xcu)
	if strings.Contains(xcu, "<item\n") || strings.HasPrefix(xcu, "<oor:items><item") {
		t.Fatalf("fichier corrompu gardé :\n%s", xcu)
	}
}
