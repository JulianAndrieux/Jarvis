package claudecode

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/JulianAndrieux/Jarvis/internal/tickets"
)

// envMap : chaque clé et toutes ses valeurs (pour repérer les doublons).
func envMap(env []string) map[string][]string {
	m := map[string][]string{}
	for _, kv := range env {
		k, v, _ := strings.Cut(kv, "=")
		m[k] = append(m[k], v)
	}
	return m
}

func noDuplicates(t *testing.T, m map[string][]string) {
	t.Helper()
	for k, v := range m {
		if len(v) > 1 {
			t.Errorf("%s apparaît %d fois : %q", k, len(v), v)
		}
	}
}

func noMongo(t *testing.T, m map[string][]string) {
	t.Helper()
	for k := range m {
		if strings.HasPrefix(k, "MONGO_") {
			t.Errorf("variable %s transmise au CLI", k)
		}
	}
}

// SEC-03 : seules les variables utiles au CLI passent.
func TestSessionEnv_Allowlist(t *testing.T) {
	environ := []string{
		"PATH=/bin", "HOME=/h", "USER=j", "LANG=fr_FR.UTF-8", "LC_ALL=C", "TMPDIR=/t",
		"ANTHROPIC_MODEL=claude-opus-5-5", "ANTHROPIC_API_KEY=k", "CLAUDE_CONFIG_DIR=/c",
		"XDG_CONFIG_HOME=/x", "HTTPS_PROXY=http://p",
		"MONGO_URI=mongodb+srv://u:p@h", "MONGO_LOCAL_URI=mongodb://l",
		"SECRET_TOKEN=s", "GOOGLE_CLIENT_SECRET=g",
		"GOPROXY=direct", "GOPATH=/gp", "SANS_EGAL", "", "=vide",
	}
	m := envMap(sessionEnv(environ, false))
	want := map[string]string{
		"PATH": "/bin", "HOME": "/h", "USER": "j", "LANG": "fr_FR.UTF-8", "LC_ALL": "C",
		"TMPDIR": "/t", "ANTHROPIC_MODEL": "claude-opus-5-5", "ANTHROPIC_API_KEY": "k",
		"CLAUDE_CONFIG_DIR": "/c", "XDG_CONFIG_HOME": "/x", "HTTPS_PROXY": "http://p",
	}
	for k, v := range want {
		if got := m[k]; len(got) != 1 || got[0] != v {
			t.Errorf("%s = %q, attendu %q", k, got, v)
		}
	}
	noMongo(t, m)
	for _, k := range []string{"SECRET_TOKEN", "GOOGLE_CLIENT_SECRET", "GOPROXY", "GOPATH", "SANS_EGAL", ""} {
		if _, ok := m[k]; ok {
			t.Errorf("%q ne devrait pas passer", k)
		}
	}
	noDuplicates(t, m)
}

// Une session de développement : Go hors ligne, valeurs d'origine écartées.
func TestSessionEnv_DevelopmentForcesOfflineGo(t *testing.T) {
	environ := []string{
		"PATH=/bin", "GOPROXY=direct", "GOFLAGS=-mod=mod", "GOTOOLCHAIN=auto",
		"GOPATH=/gp", "GOCACHE=/gc", "GOMODCACHE=/gm", "MONGO_URI=mongodb://u:p@h",
	}
	m := envMap(sessionEnv(environ, true))
	for k, v := range map[string]string{
		"GOPROXY": "off", "GOFLAGS": "-mod=readonly", "GOTOOLCHAIN": "local",
		"GOPATH": "/gp", "GOCACHE": "/gc", "GOMODCACHE": "/gm",
	} {
		if got := m[k]; len(got) != 1 || got[0] != v {
			t.Errorf("%s = %q, attendu %q", k, got, v)
		}
	}
	noMongo(t, m)
	noDuplicates(t, m)
}

// Critère d'acceptation : un faux `claude` écrit son environnement ; aucun
// MONGO_*, l'authentification (ANTHROPIC_*, CLAUDE_*, HOME) passe toujours.
func TestCLI_Run_ChildEnvironmentHasNoSecrets(t *testing.T) {
	tmp := t.TempDir()
	cfg := filepath.Join(tmp, "claude-config")
	t.Setenv("MONGO_URI", "mongodb+srv://user:pass@cluster")
	t.Setenv("MONGO_LOCAL_URI", "mongodb://local")
	t.Setenv("ANTHROPIC_MODEL", "claude-opus-5-5")
	t.Setenv("CLAUDE_CONFIG_DIR", cfg)
	t.Setenv("JARVIS_SECRET", "x")
	t.Setenv("GOPROXY", "direct")
	out := filepath.Join(tmp, "env.txt")
	bin := filepath.Join(tmp, "claude")
	script := "#!/bin/sh\ncat > /dev/null\nenv > '" + out + "'\n" +
		`printf '{"type":"result","subtype":"success","is_error":false,"result":"ok"}\n'` + "\n"
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, edit := range []bool{false, true} {
		if _, err := (CLI{Binary: bin}).Run(context.Background(),
			Request{Dir: t.TempDir(), Prompt: "x", Edit: edit}, func(tickets.AgentStep) {}); err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(out)
		if err != nil {
			t.Fatal(err)
		}
		m := envMap(strings.Split(strings.TrimSpace(string(data)), "\n"))
		noMongo(t, m)
		if _, ok := m["JARVIS_SECRET"]; ok {
			t.Errorf("edit=%v : JARVIS_SECRET transmis", edit)
		}
		if got := m["ANTHROPIC_MODEL"]; len(got) != 1 || got[0] != "claude-opus-5-5" {
			t.Errorf("edit=%v : ANTHROPIC_MODEL = %q", edit, got)
		}
		if got := m["CLAUDE_CONFIG_DIR"]; len(got) != 1 || got[0] != cfg {
			t.Errorf("edit=%v : CLAUDE_CONFIG_DIR = %q", edit, got)
		}
		for _, k := range []string{"HOME", "PATH"} {
			if _, ok := m[k]; !ok && os.Getenv(k) != "" {
				t.Errorf("edit=%v : %s absent", edit, k)
			}
		}
		gp := m["GOPROXY"]
		if edit {
			if len(gp) != 1 || gp[0] != "off" {
				t.Errorf("développement : GOPROXY = %q, attendu off", gp)
			}
			if got := m["GOFLAGS"]; len(got) != 1 || got[0] != "-mod=readonly" {
				t.Errorf("développement : GOFLAGS = %q", got)
			}
		} else if len(gp) != 0 {
			t.Errorf("lecture : GOPROXY = %q, attendu absent", gp)
		}
	}
}

// La session enfermée reçoit son CLAUDE_CONFIG_DIR jetable, à la place de
// celui de l'hôte (ticket « Sécu sandbox-claude-config-liste-noire-incomp »).
func TestSetEnv_ReplacesExisting(t *testing.T) {
	got := setEnv([]string{"A=1", "CLAUDE_CONFIG_DIR=/h", "B=2", "CLAUDE_CONFIG_DIR=/h2"}, "CLAUDE_CONFIG_DIR", "/t")
	want := []string{"A=1", "B=2", "CLAUDE_CONFIG_DIR=/t"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("setEnv = %q, want %q", got, want)
	}
}
