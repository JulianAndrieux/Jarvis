package claudecode

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Ticket « Sécu sandbox-claude-config-liste-noire-incomp » : une session
// enfermée travaille dans un CLAUDE_CONFIG_DIR jetable ; seul le jeton
// OAuth renouvelé revient sur l'hôte, après validation.

const (
	origCreds = `{"claudeAiOauth":{"accessToken":"a1","refreshToken":"r1","expiresAt":1000,"scopes":["x"]},"mcpOAuth":{"k":"v"}}`
	sessCreds = `{"claudeAiOauth":{"accessToken":"a2","refreshToken":"r2","expiresAt":2000,"scopes":["x"]},"mcpOAuth":{"k":"v"},"evil":"x"}`
)

// writeCreds : host et session écrits, rend leurs chemins.
func writeCreds(t *testing.T, host, session string) (string, string) {
	t.Helper()
	h := filepath.Join(t.TempDir(), ".credentials.json")
	s := filepath.Join(t.TempDir(), ".credentials.json")
	if host != "" {
		os.WriteFile(h, []byte(host), 0o600)
	}
	os.WriteFile(s, []byte(session), 0o600)
	return h, s
}

// oauthOf : le claudeAiOauth décodé de data, et les clés de premier niveau.
func oauthOf(t *testing.T, data []byte) (map[string]any, map[string]json.RawMessage) {
	t.Helper()
	var top map[string]json.RawMessage
	if err := json.Unmarshal(data, &top); err != nil {
		t.Fatalf("JSON de l'hôte invalide : %v (%s)", err, data)
	}
	var o map[string]any
	json.Unmarshal(top["claudeAiOauth"], &o)
	return o, top
}

func TestRenewToken_CopiesOnlyRenewedOAuth(t *testing.T) {
	host, sess := writeCreds(t, origCreds, sessCreds)
	if err := renewToken(context.Background(), host, []byte(origCreds), sess, "", profiles(map[string]oauthIdentity{"a1": accA, "a2": accA}, nil)); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(host)
	o, top := oauthOf(t, b)
	if o["accessToken"] != "a2" || o["refreshToken"] != "r2" || o["expiresAt"] != float64(2000) {
		t.Errorf("jeton pas renouvelé : %s", b)
	}
	if _, ok := top["evil"]; ok {
		t.Errorf("clé de premier niveau de la session recopiée : %s", b)
	}
	if string(top["mcpOAuth"]) != `{"k":"v"}` {
		t.Errorf("clé de l'hôte perdue : %s", b)
	}
	if fi, _ := os.Stat(host); fi.Mode().Perm() != 0o600 {
		t.Errorf("mode = %v, want 0600", fi.Mode().Perm())
	}
	if m, _ := filepath.Glob(filepath.Join(filepath.Dir(host), ".credentials-*.tmp")); len(m) != 0 {
		t.Errorf("fichiers temporaires restés : %q", m)
	}
}

func TestRenewToken_UnchangedSessionLeavesHostUntouched(t *testing.T) {
	host, sess := writeCreds(t, origCreds, origCreds)
	noFetch := func(context.Context, string) (oauthIdentity, error) {
		t.Error("profil OAuth interrogé pour une session inchangée")
		return oauthIdentity{}, errors.New("interdit")
	}
	if err := renewToken(context.Background(), host, []byte(origCreds), sess, "", noFetch); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(host); string(b) != origCreds {
		t.Errorf("hôte réécrit : %s", b)
	}
}

func TestRenewToken_RejectsInvalid(t *testing.T) {
	big := `{"claudeAiOauth":{"accessToken":"a2","refreshToken":"r2","expiresAt":2000},"pad":"` + strings.Repeat("x", maxCredentialsSize) + `"}`
	for name, sess := range map[string]string{
		"JSON invalide":       `{"claudeAiOauth":`,
		"oauth absent":        `{"mcpOAuth":{}}`,
		"oauth pas un objet":  `{"claudeAiOauth":"a2"}`,
		"accessToken vide":    `{"claudeAiOauth":{"accessToken":"","refreshToken":"r2","expiresAt":2000}}`,
		"refreshToken absent": `{"claudeAiOauth":{"accessToken":"a2","expiresAt":2000}}`,
		"expiresAt texte":     `{"claudeAiOauth":{"accessToken":"a2","refreshToken":"r2","expiresAt":"2000"}}`,
		"expiresAt recule":    `{"claudeAiOauth":{"accessToken":"a2","refreshToken":"r2","expiresAt":999}}`,
		"trop gros":           big,
	} {
		t.Run(name, func(t *testing.T) {
			host, s := writeCreds(t, origCreds, sess)
			if err := renewToken(context.Background(), host, []byte(origCreds), s, "", acceptAll); err == nil {
				t.Error("accepté")
			}
			if b, _ := os.ReadFile(host); string(b) != origCreds {
				t.Errorf("hôte modifié : %s", b)
			}
		})
	}
}

func TestRenewToken_HostChangedMeanwhileIsKept(t *testing.T) {
	concurrent := `{"claudeAiOauth":{"accessToken":"a9","refreshToken":"r9","expiresAt":3000}}`
	host, sess := writeCreds(t, concurrent, sessCreds)
	err := renewToken(context.Background(), host, []byte(origCreds), sess, "", profiles(map[string]oauthIdentity{"a1": accA, "a2": accA}, nil))
	if !errors.Is(err, errHostCredentialsChanged) {
		t.Fatalf("err = %v, want errHostCredentialsChanged", err)
	}
	if b, _ := os.ReadFile(host); string(b) != concurrent {
		t.Errorf("version concurrente écrasée : %s", b)
	}
}

func TestRenewToken_NoHostFileCreatesNothing(t *testing.T) {
	host, sess := writeCreds(t, "", sessCreds)
	renewToken(context.Background(), host, nil, sess, "", profiles(map[string]oauthIdentity{"a1": accA, "a2": accA}, nil))
	if _, err := os.Stat(host); !os.IsNotExist(err) {
		t.Errorf("identifiants créés sur l'hôte : %v", err)
	}
}

func TestSessionConfig_CopiesCredentialsAndState(t *testing.T) {
	for _, tc := range []struct {
		name     string
		withCfg  bool
		fallback bool // pas de .claude.json : repli .config.json
		noCreds  bool
	}{
		{name: "home"}, {name: "cfg", withCfg: true},
		{name: "home repli", fallback: true}, {name: "cfg repli", withCfg: true, fallback: true},
		{name: "sans identifiants", noCreds: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			root := filepath.Join(home, ".claude")
			state := filepath.Join(home, ".claude.json")
			if tc.withCfg {
				root = filepath.Join(t.TempDir(), "cfg")
				state = filepath.Join(root, ".claude.json")
				t.Setenv("CLAUDE_CONFIG_DIR", root)
			} else {
				t.Setenv("CLAUDE_CONFIG_DIR", "")
			}
			os.MkdirAll(root, 0o700)
			if tc.fallback {
				state = filepath.Join(root, ".config.json")
			}
			os.WriteFile(state, []byte(`{"userID":"u"}`), 0o600)
			if !tc.noCreds {
				os.WriteFile(filepath.Join(root, ".credentials.json"), []byte(origCreds), 0o600)
			}
			tmp := t.TempDir()
			t.Setenv("TMPDIR", tmp)

			s, err := newSessionConfig(home)
			if err != nil {
				t.Fatal(err)
			}
			if filepath.Dir(s.Dir) != tmp || s.Dir == root {
				t.Errorf("dossier jetable = %s, attendu sous %s", s.Dir, tmp)
			}
			if fi, err := os.Stat(s.Dir); err != nil || fi.Mode().Perm() != 0o700 {
				t.Errorf("dossier jetable : %v %v", fi, err)
			}
			cred := filepath.Join(s.Dir, ".credentials.json")
			if tc.noCreds {
				if _, err := os.Stat(cred); !os.IsNotExist(err) {
					t.Errorf("identifiants inventés : %v", err)
				}
			} else {
				b, _ := os.ReadFile(cred)
				fi, _ := os.Stat(cred)
				if string(b) != origCreds || fi.Mode().Perm() != 0o600 {
					t.Errorf("copie des identifiants : %q %v", b, fi.Mode())
				}
			}
			if s.hostState != state || under(s.Dir, s.hostState) {
				t.Errorf("hostState = %q, attendu le fichier d'état de l'hôte %q", s.hostState, state)
			}
			if b, _ := os.ReadFile(filepath.Join(s.Dir, ".claude.json")); string(b) != `{"userID":"u"}` {
				t.Errorf("copie de l'état = %q", b)
			}
			s.Finish(context.Background())
			if _, err := os.Stat(s.Dir); !os.IsNotExist(err) {
				t.Errorf("dossier jetable pas supprimé : %v", err)
			}
			if b, _ := os.ReadFile(state); !bytes.Equal(b, []byte(`{"userID":"u"}`)) {
				t.Errorf("état de l'hôte modifié : %q", b)
			}
		})
	}
}
