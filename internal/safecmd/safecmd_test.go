package safecmd

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestEnv_Allowlist(t *testing.T) {
	environ := []string{
		"PATH=/bin", "HOME=/h", "LANG=fr_FR.UTF-8", "LC_ALL=C", "XDG_CONFIG_HOME=/x",
		"HTTPS_PROXY=http://p", "X=1", "SAL_USE_VCLPLUGIN=svp",
		"MONGO_URI=mongodb://secret", "MONGO_LOCAL_URI=mongodb://l", "GOOGLE_CLIENT_SECRET=g",
		"ANTHROPIC_API_KEY=k", "SANS_EGAL", "=vide", "", "PATH=/autre",
	}
	got := Env(environ, &Allow{Keys: []string{"X"}, Prefixes: []string{"SAL_"}})
	want := []string{"PATH=/bin", "HOME=/h", "LANG=fr_FR.UTF-8", "LC_ALL=C", "XDG_CONFIG_HOME=/x",
		"HTTPS_PROXY=http://p", "X=1", "SAL_USE_VCLPLUGIN=svp"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Env = %q, want %q", got, want)
	}
}

func TestEnv_NilAllowIsBaseOnly(t *testing.T) {
	got := Env([]string{"PATH=/bin", "X=1", "SAL_A=1", "TZ=UTC"}, nil)
	if !reflect.DeepEqual(got, []string{"PATH=/bin", "TZ=UTC"}) {
		t.Fatalf("Env = %q", got)
	}
}

func TestCommand_SetsGroupAndEnv(t *testing.T) {
	t.Setenv("MONGO_URI", "mongodb://secret")
	cmd := Command(context.Background(), "x", "a")
	if cmd.SysProcAttr == nil || !cmd.SysProcAttr.Setpgid {
		t.Error("Setpgid absent")
	}
	if cmd.Cancel == nil {
		t.Error("Cancel absent")
	}
	if cmd.WaitDelay != DefaultWaitDelay {
		t.Errorf("WaitDelay = %v", cmd.WaitDelay)
	}
	for _, kv := range cmd.Env {
		if strings.HasPrefix(kv, "MONGO_") {
			t.Errorf("fuite : %s", kv)
		}
	}
	if !reflect.DeepEqual(cmd.Env, Env(os.Environ(), nil)) {
		t.Error("Env différent de la base")
	}
}

// Le test demandé par l'audit : un enfant qui dort est tué avec son parent.
func TestCommand_TimeoutKillsSleepingChild(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "pid")
	bin := script(t, "sleep 60 &\necho $! > "+pidFile+"\nsleep 60\n")
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	cmd := Command(ctx, bin)
	start := time.Now()
	err := cmd.Run()
	Reap(cmd)
	if err == nil {
		t.Fatal("Run sans erreur malgré le délai")
	}
	if d := time.Since(start); d > 10*time.Second {
		t.Fatalf("Run a duré %v", d)
	}
	waitDead(t, readPID(t, pidFile))
}

func TestReap_KillsLeftoverAfterNormalExit(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "pid")
	bin := script(t, "sleep 60 >/dev/null 2>&1 &\necho $! > "+pidFile+"\nexit 0\n")
	cmd := Command(context.Background(), bin)
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
	Reap(cmd)
	waitDead(t, readPID(t, pidFile))
}

func TestReap_NoGroupIsNotAnError(t *testing.T) {
	cmd := Command(context.Background(), script(t, "exit 0\n"))
	if err := KillGroup(cmd); err != nil {
		t.Errorf("jamais démarrée : %v", err)
	}
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
	if err := KillGroup(cmd); err != nil {
		t.Errorf("groupe vide : %v", err)
	}
	Reap(cmd)
}

func TestTailBuffer(t *testing.T) {
	b := &TailBuffer{Max: 10}
	if n, err := b.Write([]byte("abcdef")); n != 6 || err != nil {
		t.Fatalf("Write = %d, %v", n, err)
	}
	if b.Truncated() || b.String() != "abcdef" {
		t.Fatalf("avant borne : %q %v", b.String(), b.Truncated())
	}
	if n, err := b.Write([]byte("ghijklmnop")); n != 10 || err != nil {
		t.Fatalf("Write = %d, %v", n, err)
	}
	if b.String() != "ghijklmnop" || !b.Truncated() {
		t.Fatalf("après borne : %q %v", b.String(), b.Truncated())
	}
	big := &TailBuffer{}
	big.Write(make([]byte, DefaultMax+100))
	if len(big.String()) != DefaultMax || !big.Truncated() {
		t.Fatalf("défaut : %d", len(big.String()))
	}
}

func TestTailBuffer_NoSplitRune(t *testing.T) {
	b := &TailBuffer{Max: 5}
	b.Write([]byte("éééé")) // 8 octets : en garder 5 couperait un « é »
	s := b.String()
	if !strings.HasPrefix(s, "é") || len(s) > 5 {
		t.Fatalf("String = %q", s)
	}
}
