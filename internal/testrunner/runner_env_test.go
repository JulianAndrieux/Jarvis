package testrunner

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// SEC-10 : `go test` de l'onglet Tests, environnement sur liste blanche et
// groupe tué à l'annulation.

func fixtureModule(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	mustWrite(t, filepath.Join(dir, "go.mod"), "module example.com/fixture\n\ngo 1.25\n")
	for name, src := range files {
		mustWrite(t, filepath.Join(dir, "pkg", name), src)
	}
	return dir
}

func onlyStatus(t *testing.T, results []PackageResult, want Status) {
	t.Helper()
	if len(results) != 1 || results[0].Status != want {
		t.Fatalf("results = %+v, want %s", results, want)
	}
}

func TestRun_EnvExcludesSecrets(t *testing.T) {
	t.Setenv("MONGO_URI", "mongodb://secret")
	t.Setenv("JARVIS_SECRET", "s")
	dir := fixtureModule(t, map[string]string{"x_test.go": `package pkg

import (
	"os"
	"testing"
)

func TestNoLeak(t *testing.T) {
	if os.Getenv("MONGO_URI") != "" || os.Getenv("JARVIS_SECRET") != "" {
		t.Fatal("fuite")
	}
}
`})
	results, err := Run(context.Background(), Options{Dir: dir, Patterns: []string{"./..."}})
	if err != nil {
		t.Fatal(err)
	}
	onlyStatus(t, results, StatusPass)
}

func TestRun_IntegrationKeepsMongoURI(t *testing.T) {
	t.Setenv("MONGO_URI", "mongodb://x")
	t.Setenv("JARVIS_SECRET", "s")
	dir := fixtureModule(t, map[string]string{"x_test.go": `//go:build integration

package pkg

import (
	"os"
	"testing"
)

func TestMongo(t *testing.T) {
	if os.Getenv("MONGO_URI") != "mongodb://x" {
		t.Fatal("MONGO_URI absent")
	}
	if os.Getenv("JARVIS_SECRET") != "" {
		t.Fatal("fuite")
	}
}
`})
	results, err := Run(context.Background(), Options{Dir: dir, Patterns: []string{"./..."}, Integration: true})
	if err != nil {
		t.Fatal(err)
	}
	onlyStatus(t, results, StatusPass)
}

func TestRun_CancelKillsTestBinary(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "pid")
	dir := fixtureModule(t, map[string]string{"x_test.go": `package pkg

import (
	"os"
	"strconv"
	"testing"
	"time"
)

func TestSleep(t *testing.T) {
	os.WriteFile(` + strconv.Quote(pidFile) + `, []byte(strconv.Itoa(os.Getpid())), 0o644)
	time.Sleep(time.Minute)
}
`})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() {
		Run(ctx, Options{Dir: dir, Patterns: []string{"./..."}})
		close(done)
	}()
	var pid int
	deadline := time.Now().Add(60 * time.Second)
	for pid == 0 {
		if data, err := os.ReadFile(pidFile); err == nil {
			pid, _ = strconv.Atoi(strings.TrimSpace(string(data)))
		}
		if time.Now().After(deadline) {
			t.Fatal("le binaire de test n'a jamais démarré")
		}
		time.Sleep(50 * time.Millisecond)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(15 * time.Second):
		t.Fatal("Run n'est pas revenu après l'annulation")
	}
	deadline = time.Now().Add(3 * time.Second)
	for syscall.Kill(pid, 0) == nil && !zombie(pid) {
		if time.Now().After(deadline) {
			syscall.Kill(pid, syscall.SIGKILL)
			t.Fatalf("le binaire de test %d a survécu", pid)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func zombie(pid int) bool {
	data, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return false
	}
	i := strings.LastIndexByte(string(data), ')')
	return i >= 0 && i+2 < len(data) && data[i+2] == 'Z'
}
