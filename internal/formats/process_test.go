package formats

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

// SEC-10 : soffice, sips et heif-convert lancés par safecmd.

func writeScript(t *testing.T, name, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"+body), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

// envSoffice : un faux soffice qui écrit son environnement dans envFile
// puis produit le fichier attendu (comme fakeSoffice).
func envSoffice(t *testing.T, envFile string) string {
	return writeScript(t, "soffice", `env > "`+envFile+`"
to=""; out=""; src=""
while [ $# -gt 0 ]; do
  case "$1" in
    --convert-to) to="$2"; shift ;;
    --outdir) out="$2"; shift ;;
    -*) ;;
    *) src="$1" ;;
  esac
  shift
done
ext="${to%%:*}"
base=$(basename "$src"); base="${base%.*}"
cp "$src" "$out/$base.$ext"
`)
}

func TestSoffice_EnvIsAllowlisted(t *testing.T) {
	t.Setenv("MONGO_URI", "mongodb://secret")
	t.Setenv("SAL_X", "1")
	envFile := filepath.Join(t.TempDir(), "env")
	c := &LocalConverter{Soffice: envSoffice(t, envFile), ProfileDir: t.TempDir()}
	if _, err := c.Export(context.Background(), []byte("x"), "a.fods", "xlsx", ""); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(envFile)
	if err != nil {
		t.Fatal(err)
	}
	env := string(data)
	if strings.Contains(env, "MONGO_URI") {
		t.Error("MONGO_URI transmis à soffice")
	}
	if !strings.Contains(env, "SAL_X=1") {
		t.Error("SAL_X retiré")
	}
}

func childPID(t *testing.T, file string) int {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		if data, err := os.ReadFile(file); err == nil {
			if pid, err := strconv.Atoi(strings.TrimSpace(string(data))); err == nil && pid > 0 {
				return pid
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("aucun PID dans %s", file)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func requireDead(t *testing.T, pid int) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		dead := syscall.Kill(pid, 0) != nil
		if data, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat"); err == nil {
			if i := strings.LastIndexByte(string(data), ')'); i >= 0 && i+2 < len(data) && data[i+2] == 'Z' {
				dead = true
			}
		}
		if dead {
			return
		}
		if time.Now().After(deadline) {
			syscall.Kill(pid, syscall.SIGKILL)
			t.Fatalf("le processus %d a survécu", pid)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestSoffice_TimeoutKillsChild(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "pid")
	bin := writeScript(t, "soffice", "sleep 60 &\necho $! > "+pidFile+"\nsleep 60\n")
	c := &LocalConverter{Soffice: bin, ProfileDir: t.TempDir(), Timeout: 300 * time.Millisecond}
	start := time.Now()
	_, err := c.Export(context.Background(), []byte("x"), "a.fods", "xlsx", "")
	if err == nil || !strings.Contains(err.Error(), "timeout") {
		t.Fatalf("err = %v", err)
	}
	if d := time.Since(start); d > 15*time.Second {
		t.Errorf("Export a duré %v", d)
	}
	requireDead(t, childPID(t, pidFile))
}

func TestSoffice_OutputBounded(t *testing.T) {
	bin := writeScript(t, "soffice", "head -c 1048576 /dev/zero | tr '\\0' x\necho\necho 'Error: source file could not be loaded'\n")
	c := &LocalConverter{Soffice: bin, ProfileDir: t.TempDir()}
	_, err := c.Export(context.Background(), []byte("x"), "a.fods", "xlsx", "")
	if err == nil || !strings.HasSuffix(err.Error(), "Error: source file could not be loaded") {
		t.Fatalf("err = %.300v", err)
	}
	if n := len(err.Error()); n > 3000 {
		t.Errorf("erreur de %d octets", n)
	}
}

func TestRun_EnvIsAllowlistedAndGroupKilled(t *testing.T) {
	t.Setenv("MONGO_URI", "mongodb://secret")
	dir := t.TempDir()
	envFile, pidFile := filepath.Join(dir, "env"), filepath.Join(dir, "pid")
	bin := writeScript(t, "sips", "env > "+envFile+"\nsleep 60 >/dev/null 2>&1 &\necho $! > "+pidFile+"\n")
	if err := (&LocalConverter{}).run(context.Background(), dir, "", bin); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(envFile)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "MONGO_URI") {
		t.Error("MONGO_URI transmis")
	}
	requireDead(t, childPID(t, pidFile))
}
