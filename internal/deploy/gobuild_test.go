package deploy

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// last : la valeur retenue par os/exec (la dernière l'emporte) ; ok=false
// si la clé est absente.
func last(env []string, key string) (string, bool) {
	v, ok := "", false
	for _, kv := range env {
		if k, val, _ := strings.Cut(kv, "="); k == key {
			v, ok = val, true
		}
	}
	return v, ok
}

// Ticket « Sécu deploy-toctou » : la compilation de production ne change
// pas de chaîne Go, ne télécharge rien et ne reçoit aucun secret.
func TestBuildEnv_PinsToolchainModulesAndDropsSecrets(t *testing.T) {
	env := buildEnv([]string{"PATH=/bin", "HOME=/h", "MONGO_URI=mongodb://x", "ANTHROPIC_API_KEY=k",
		"GOFLAGS=-mod=mod", "GOTOOLCHAIN=auto", "GOPROXY=https://proxy.golang.org", "GOMODCACHE=/m"})
	for _, k := range []string{"MONGO_URI", "ANTHROPIC_API_KEY"} {
		if _, ok := last(env, k); ok {
			t.Errorf("%s passed to go build", k)
		}
	}
	want := map[string]string{"GOTOOLCHAIN": "local", "GOPROXY": "off", "GOMODCACHE": "/m", "PATH": "/bin", "HOME": "/h"}
	for k, w := range want {
		if v, _ := last(env, k); v != w {
			t.Errorf("%s = %q, want %q", k, v, w)
		}
	}
	if v, _ := last(env, "GOFLAGS"); !strings.Contains(v, "-mod=readonly") || strings.Contains(v, "-mod=mod") {
		t.Errorf("GOFLAGS = %q, want -mod=readonly", v)
	}
	for _, kv := range env {
		if kv == "GOFLAGS=-mod=mod" || kv == "GOTOOLCHAIN=auto" || strings.HasPrefix(kv, "GOPROXY=https") {
			t.Errorf("host value kept: %s", kv)
		}
	}
}

// Un go.mod qui réclame une chaîne plus récente fait échouer la
// compilation au lieu d'en télécharger une.
func TestGoBuild_NeverSwitchesToolchain(t *testing.T) {
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("go absent")
	}
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module x\n\ngo 1.99\n"), 0o644)
	os.MkdirAll(filepath.Join(dir, "cmd", "jarvisapp"), 0o755)
	os.WriteFile(filepath.Join(dir, "cmd", "jarvisapp", "main.go"), []byte("package main\n\nfunc main() {}\n"), 0o644)
	out := filepath.Join(t.TempDir(), "bin")
	report, err := GoBuild(context.Background(), dir, out)
	if err == nil {
		t.Fatalf("GoBuild() = nil, want a refusal of go 1.99\n%s", report)
	}
	if !strings.Contains(report, "GOTOOLCHAIN=local") {
		t.Errorf("report = %q, want the toolchain refusal", report)
	}
	if _, err := os.Stat(out); err == nil {
		t.Error("binary produced")
	}
}
