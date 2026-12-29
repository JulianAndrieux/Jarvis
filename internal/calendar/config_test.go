package calendar

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/JulianAndrieux/Jarvis/internal/secretbox"
)

const secretURL = "https://calendar.google.com/calendar/ical/jean%40gmail.com/private-0123456789abcdef0123456789abcdef/basic.ics"

func testKey(t *testing.T) secretbox.Key {
	t.Helper()
	k, err := secretbox.LoadOrCreateKey(filepath.Join(t.TempDir(), "secret.key"))
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func TestValidateURL_RefusesNonHTTPS(t *testing.T) {
	for _, u := range []string{"", "http://calendar.google.com/x.ics", "webcal://calendar.google.com/x.ics",
		"file:///etc/passwd", "ftp://example.org/a.ics", "https://", "https:///chemin", "calendar.google.com/x.ics", " "} {
		if err := ValidateURL(u); err == nil {
			t.Errorf("%q accepté", u)
		}
	}
}

func TestValidateURL_AcceptsHTTPS(t *testing.T) {
	for _, u := range []string{secretURL, "https://example.org/agenda.ics", "HTTPS://Example.org/a"} {
		if err := ValidateURL(u); err != nil {
			t.Errorf("%q refusé : %v", u, err)
		}
	}
}

func TestSaveConfigKey_FileDoesNotContainURL(t *testing.T) {
	key := testKey(t)
	path := filepath.Join(t.TempDir(), "sub", "calendar.json")
	c := Config{Sources: []Source{{Name: "Perso", URL: secretURL}, {Name: "Travail", URL: "https://example.org/travail.ics"}}}
	if err := SaveConfigKey(path, c, key); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{secretURL, "private-0123456789abcdef", "example.org/travail.ics", "https://"} {
		if strings.Contains(string(data), secret) {
			t.Errorf("le fichier contient %q en clair :\n%s", secret, data)
		}
	}
	if !strings.Contains(string(data), "Perso") {
		t.Errorf("le nom n'est pas gardé :\n%s", data)
	}
	info, _ := os.Stat(path)
	if info.Mode().Perm() != 0o600 {
		t.Errorf("mode = %v", info.Mode().Perm())
	}
	got, ok, err := LoadConfigKey(path, key)
	if err != nil || !ok {
		t.Fatalf("relecture : %v, %v", ok, err)
	}
	if len(got.Sources) != 2 || got.Sources[0].URL != secretURL || got.Sources[1].Name != "Travail" {
		t.Errorf("relu = %+v", got)
	}
}

func TestLoadConfigKey_WrongKeyFails(t *testing.T) {
	path := filepath.Join(t.TempDir(), "calendar.json")
	if err := SaveConfigKey(path, Config{Sources: []Source{{Name: "Perso", URL: secretURL}}}, testKey(t)); err != nil {
		t.Fatal(err)
	}
	if _, _, err := LoadConfigKey(path, testKey(t)); err == nil {
		t.Error("une autre clé a ouvert l'adresse")
	}
	if _, _, err := LoadConfigKey(path, secretbox.Key{}); err == nil {
		t.Error("la clé nulle a ouvert l'adresse")
	}
}

func TestSaveConfigKey_RefusesWithoutKey(t *testing.T) {
	path := filepath.Join(t.TempDir(), "calendar.json")
	if err := SaveConfigKey(path, Config{Sources: []Source{{Name: "Perso", URL: secretURL}}}, secretbox.Key{}); err == nil {
		t.Fatal("écriture sans clé acceptée")
	}
	if _, err := os.Stat(path); err == nil {
		t.Error("un fichier a été écrit")
	}
}

func TestSaveConfigKey_RefusesNonHTTPS(t *testing.T) {
	path := filepath.Join(t.TempDir(), "calendar.json")
	if err := SaveConfigKey(path, Config{Sources: []Source{{Name: "Perso", URL: "http://example.org/a.ics"}}}, testKey(t)); err == nil {
		t.Fatal("adresse http acceptée")
	}
	if _, err := os.Stat(path); err == nil {
		t.Error("un fichier a été écrit")
	}
}

func TestLoadConfig_Missing(t *testing.T) {
	c, ok, err := LoadConfigKey(filepath.Join(t.TempDir(), "absent.json"), testKey(t))
	if err != nil || ok || len(c.Sources) != 0 {
		t.Fatalf("absent : %+v, %v, %v", c, ok, err)
	}
}

func TestMaskURL(t *testing.T) {
	got := MaskURL(secretURL)
	if got != "https://calendar.google.com/…" {
		t.Errorf("MaskURL = %q", got)
	}
	for _, in := range []string{"pas une adresse", "https://user:motdepasse@example.org/x?token=abc"} {
		m := MaskURL(in)
		if strings.Contains(m, "motdepasse") || strings.Contains(m, "token") || strings.Contains(m, "une adresse") {
			t.Errorf("MaskURL(%q) = %q", in, m)
		}
	}
}
