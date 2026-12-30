package calendar

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/JulianAndrieux/Jarvis/internal/secretbox"
)

// Source : un agenda à lire. L'adresse (l'« adresse secrète au format
// iCal » de Google, par exemple) suffit à lire l'agenda : c'est un secret.
// Elle n'est jamais sérialisée en clair — SealedURL est écrit à sa place,
// chiffré avec la clé de la machine (internal/secretbox).
type Source struct {
	Name      string `json:"name"`
	URL       string `json:"-"`
	SealedURL string `json:"sealed_url,omitempty"`
}

// Config : les agendas configurés (~/.jarvis/calendar.json, 0600).
type Config struct {
	Sources []Source `json:"sources"`
}

// ValidateURL : seules les adresses https sont acceptées (une adresse http
// ferait passer le secret en clair sur le réseau ; webcal://, file://…
// n'ont rien à faire ici).
func ValidateURL(raw string) error {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return errors.New("adresse manquante")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return errors.New("adresse illisible")
	}
	if !strings.EqualFold(u.Scheme, "https") {
		return errors.New("seules les adresses https:// sont acceptées")
	}
	if u.Hostname() == "" {
		return errors.New("adresse sans serveur")
	}
	return nil
}

// MaskURL : l'adresse réduite à son schéma et son serveur, pour l'affichage
// et les journaux — jamais le chemin, qui porte le secret.
func MaskURL(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme == "" || u.Hostname() == "" {
		return "(adresse masquée)"
	}
	return strings.ToLower(u.Scheme) + "://" + u.Hostname() + "/…"
}

// LoadConfigKey lit la configuration et déchiffre les adresses ; ok=false
// si elle n'existe pas encore.
func LoadConfigKey(path string, key secretbox.Key) (Config, bool, error) {
	var c Config
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return c, false, nil
	}
	if err != nil {
		return c, false, fmt.Errorf("calendar: %w", err)
	}
	if err := json.Unmarshal(data, &c); err != nil {
		return Config{}, false, fmt.Errorf("calendar: %s illisible : %w", path, err)
	}
	for i := range c.Sources {
		if c.Sources[i].SealedURL == "" {
			continue
		}
		if key == (secretbox.Key{}) {
			return Config{}, true, fmt.Errorf("calendar: %s : adresses chiffrées, mais aucune clé fournie", path)
		}
		clear, err := secretbox.Open(key, c.Sources[i].SealedURL)
		if err != nil {
			return Config{}, true, fmt.Errorf("calendar: %s : %w", path, err)
		}
		c.Sources[i].URL = string(clear)
	}
	return c, true, nil
}

// SaveConfigKey écrit la configuration, adresses chiffrées par key, en
// 0600 et de façon atomique. Sans clé, ou avec une adresse non https,
// rien n'est écrit.
func SaveConfigKey(path string, c Config, key secretbox.Key) error {
	out := Config{Sources: make([]Source, 0, len(c.Sources))}
	for _, s := range c.Sources {
		if err := ValidateURL(s.URL); err != nil {
			return fmt.Errorf("calendar: %s : %w", s.Name, err)
		}
		if key == (secretbox.Key{}) {
			return errors.New("calendar: aucune clé de chiffrement : refus d'écrire une adresse en clair")
		}
		sealed, err := secretbox.Seal(key, []byte(strings.TrimSpace(s.URL)))
		if err != nil {
			return err
		}
		out.Sources = append(out.Sources, Source{Name: s.Name, SealedURL: sealed})
	}
	data, err := json.MarshalIndent(out, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	if err := os.Chmod(tmp, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
