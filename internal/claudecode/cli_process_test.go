package claudecode

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/JulianAndrieux/Jarvis/internal/tickets"
	"github.com/JulianAndrieux/Jarvis/internal/usagelimit"
)

// SEC-10 : processus lancés par une session de Claude Code.

func shScript(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "claude")
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"+body), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

func pidFrom(t *testing.T, file string) int {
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

func processAlive(pid int) bool {
	if syscall.Kill(pid, 0) != nil {
		return false
	}
	if data, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat"); err == nil {
		if i := strings.LastIndexByte(string(data), ')'); i >= 0 && i+2 < len(data) && data[i+2] == 'Z' {
			return false
		}
	}
	return true
}

func mustDie(t *testing.T, pid int) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for processAlive(pid) {
		if time.Now().After(deadline) {
			syscall.Kill(pid, syscall.SIGKILL)
			t.Fatalf("le processus %d a survécu à la session", pid)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func noStep(tickets.AgentStep) {}

func TestCLI_TimeoutKillsChildProcesses(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "pid")
	bin := shScript(t, "cat >/dev/null\nsleep 60 &\necho $! > "+pidFile+"\nsleep 60\n")
	start := time.Now()
	_, err := CLI{Binary: bin, Timeout: 300 * time.Millisecond}.Run(context.Background(), Request{Dir: t.TempDir(), Prompt: "x"}, noStep)
	// Le sleep enfant tient la sortie : sans arrêt du groupe, Run attendrait sa fin.
	if d := time.Since(start); d > 15*time.Second {
		t.Errorf("Run a duré %v", d)
	}
	if err == nil || !strings.Contains(err.Error(), "session arrêtée après") {
		t.Fatalf("err = %v", err)
	}
	mustDie(t, pidFrom(t, pidFile))
}

func TestCLI_LeftoverBackgroundProcessKilledAfterSession(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "pid")
	bin := shScript(t, "cat >/dev/null\nsleep 60 >/dev/null 2>&1 &\necho $! > "+pidFile+"\n"+
		`echo '{"type":"result","subtype":"success","is_error":false,"result":"ok"}'`+"\n")
	res, err := CLI{Binary: bin, Timeout: time.Minute}.Run(context.Background(), Request{Dir: t.TempDir(), Prompt: "x"}, noStep)
	if err != nil {
		t.Fatal(err)
	}
	if res.Text != "ok" {
		t.Errorf("Text = %q", res.Text)
	}
	mustDie(t, pidFrom(t, pidFile))
}

// stderr borné : la fin (là où est l'erreur) est gardée et montrée.
func TestCLI_StderrIsBoundedAndShowsTheEnd(t *testing.T) {
	bin := shScript(t, "cat >/dev/null\nhead -c 1048576 /dev/zero | tr '\\0' x >&2\necho >&2\necho 'vraie erreur finale' >&2\nexit 1\n")
	_, err := CLI{Binary: bin, Timeout: time.Minute}.Run(context.Background(), Request{Dir: t.TempDir(), Prompt: "x"}, noStep)
	if err == nil {
		t.Fatal("pas d'erreur")
	}
	if !strings.Contains(err.Error(), "vraie erreur finale") {
		t.Errorf("fin de stderr absente : %.200s…", err.Error())
	}
	if n := len([]rune(err.Error())); n > 3000 {
		t.Errorf("erreur de %d caractères", n)
	}
}

func TestCLI_UsageLimitAtEndOfLongStderrStillRecognized(t *testing.T) {
	bin := shScript(t, "cat >/dev/null\nhead -c 1048576 /dev/zero | tr '\\0' x >&2\necho >&2\necho \"You've hit your 5-hour limit · resets 6:40pm (Europe/Luxembourg)\" >&2\nexit 1\n")
	_, err := CLI{Binary: bin, Timeout: time.Minute}.Run(context.Background(), Request{Dir: t.TempDir(), Prompt: "x"}, noStep)
	if _, ok := usagelimit.As(err); !ok {
		t.Fatalf("limite non reconnue : %.200s", err)
	}
}
