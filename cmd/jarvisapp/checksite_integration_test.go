package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Sécu relecture-visuelle-env-hote-code-non-rel : l'essai à blanc réel —
// binaire compilé, base jetable, écoute par socket et relais — répond sur
// toutes ses pages sans MONGO_URI dans l'environnement. S'il échouait,
// plus aucun ticket ne pourrait être déployé.
func TestSmokeTest_Integration(t *testing.T) {
	if testing.Short() {
		t.Skip("compilation et mongod réels : pas en -short")
	}
	if _, err := exec.LookPath("mongod"); err != nil {
		t.Skip("mongod absent")
	}
	// Des bases injoignables : si l'instance les prenait, elle échouerait.
	t.Setenv("MONGO_URI", "mongodb://127.0.0.1:2/?serverSelectionTimeoutMS=100")
	t.Setenv("MONGO_LOCAL_URI", "mongodb://127.0.0.1:2/?serverSelectionTimeoutMS=100")
	bin := filepath.Join(t.TempDir(), "jarvisapp")
	build := exec.Command("go", "build", "-o", bin, ".")
	build.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("go build : %v\n%s", err, out)
	}
	old := os.Args
	os.Args = []string{bin, "--module-dir", testModuleRoot(t),
		"--vlm-url", "http://127.0.0.1:1", "--vlm-model", "v", "--llm-url", "http://127.0.0.1:1", "--llm-model", "l"}
	t.Cleanup(func() { os.Args = old })
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	out, err := smokeTest("jobs", "tickets", sandboxSetup{})(ctx, bin)
	if err != nil {
		t.Fatalf("essai à blanc : %v\n%s", err, out)
	}
	if strings.Contains(out, "127.0.0.1:2") || !strings.Contains(out, "jobs_deploycheck") {
		t.Errorf("la vraie URI a servi :\n%s", out)
	}
}

// testModuleRoot : la racine du module (go.mod), pour --module-dir.
func testModuleRoot(t *testing.T) string {
	t.Helper()
	dir, err := filepath.Abs(".")
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("go.mod introuvable")
		}
		dir = parent
	}
}
