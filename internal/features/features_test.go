package features

import (
	"os"
	"path/filepath"
	"regexp"
	"testing"
)

var sample = []Feature{
	{ID: "essai-a", Name: "Essai A", Description: "Première.", Since: "02/01/2027"},
	{ID: "essai-b", Name: "Essai B", Description: "Seconde.", Since: "02/01/2027"},
}

func open(t *testing.T, path string) *Service {
	t.Helper()
	s, err := Open(path, sample)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// La règle forte : sans geste explicite, rien n'est allumé.
func TestEverythingIsOffByDefault(t *testing.T) {
	s := open(t, filepath.Join(t.TempDir(), "features.json"))
	for _, st := range s.List() {
		if st.On || s.Enabled(st.ID) {
			t.Errorf("%s allumée sans geste", st.ID)
		}
	}
	if len(s.List()) != len(sample) {
		t.Errorf("liste = %d, attendu %d", len(s.List()), len(sample))
	}
}

func TestSet_TakesEffectAndSurvivesRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sous", "features.json")
	s := open(t, path)
	if err := s.Set("essai-a", true); err != nil {
		t.Fatal(err)
	}
	for name, sv := range map[string]*Service{"en place": s, "relue": open(t, path)} {
		if !sv.Enabled("essai-a") || sv.Enabled("essai-b") {
			t.Errorf("%s : état inattendu %+v", name, sv.List())
		}
		if sv.List()[0].ChangedAt.IsZero() {
			t.Errorf("%s : date du changement perdue", name)
		}
	}
	if fi, err := os.Stat(path); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("droits du fichier : %v %v", fi, err)
	}
	if err := s.Set("essai-a", false); err != nil {
		t.Fatal(err)
	}
	if s.Enabled("essai-a") || open(t, path).Enabled("essai-a") {
		t.Error("extinction sans effet")
	}
}

func TestUndeclaredFeature_IsOffAndCannotBeSet(t *testing.T) {
	s := open(t, filepath.Join(t.TempDir(), "features.json"))
	if err := s.Set("inconnue", true); err == nil {
		t.Error("une fonctionnalité non déclarée a été acceptée")
	}
	if s.Enabled("inconnue") {
		t.Error("une fonctionnalité non déclarée est allumée")
	}
}

// Un retour à une version plus ancienne ne doit pas faire perdre l'état
// d'une fonctionnalité qu'elle ne connaît pas.
func TestUnknownStateIsKept(t *testing.T) {
	path := filepath.Join(t.TempDir(), "features.json")
	if err := open(t, path).Set("essai-b", true); err != nil {
		t.Fatal(err)
	}
	old, err := Open(path, sample[:1])
	if err != nil {
		t.Fatal(err)
	}
	if err := old.Set("essai-a", true); err != nil {
		t.Fatal(err)
	}
	if !open(t, path).Enabled("essai-b") {
		t.Error("état d'une fonctionnalité inconnue perdu")
	}
}

// Fichier illisible : tout est éteint, l'erreur est rendue pour le journal
// et le service reste utilisable.
func TestCorruptFile_EverythingOff(t *testing.T) {
	path := filepath.Join(t.TempDir(), "features.json")
	if err := os.WriteFile(path, []byte("{pas du json"), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := Open(path, sample)
	if err == nil {
		t.Error("erreur attendue")
	}
	if s == nil || s.Enabled("essai-a") {
		t.Fatal("service utilisable et éteint attendu")
	}
}

// Si l'écriture échoue, l'état en mémoire ne change pas : la page ne doit
// pas annoncer un réglage qui disparaîtra au redémarrage.
func TestSet_WriteFailureChangesNothing(t *testing.T) {
	dir := t.TempDir()
	blocker := filepath.Join(dir, "fichier")
	if err := os.WriteFile(blocker, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	s, _ := Open(filepath.Join(blocker, "features.json"), sample)
	if err := s.Set("essai-a", true); err == nil {
		t.Fatal("erreur attendue")
	}
	if s.Enabled("essai-a") {
		t.Error("allumée malgré l'échec d'écriture")
	}
}

// Sans chemin (instance de contrôle) : en mémoire seulement.
func TestEmptyPath_MemoryOnly(t *testing.T) {
	s := open(t, "")
	if err := s.Set("essai-a", true); err != nil || !s.Enabled("essai-a") {
		t.Errorf("mémoire : %v", err)
	}
}

func TestNilService_IsOff(t *testing.T) {
	var s *Service
	if s.Enabled("essai-a") || s.List() != nil {
		t.Error("un service absent doit tout laisser éteint")
	}
}

// Norme : chaque fonctionnalité déclarée est identifiable et expliquée.
func TestDeclared_AreWellFormed(t *testing.T) {
	id, date := regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`), regexp.MustCompile(`^\d{2}/\d{2}/\d{4}$`)
	seen := map[string]bool{}
	for _, f := range Declared() {
		if !id.MatchString(f.ID) || seen[f.ID] {
			t.Errorf("identifiant invalide ou en double : %q", f.ID)
		}
		seen[f.ID] = true
		if f.Name == "" || f.Description == "" || !date.MatchString(f.Since) {
			t.Errorf("%s : nom, description et date (JJ/MM/AAAA) sont requis", f.ID)
		}
	}
}
