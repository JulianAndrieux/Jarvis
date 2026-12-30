package sysmon

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestParseNvidiaSMI(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("testdata", "nvidia-smi.csv"))
	if err != nil {
		t.Fatal(err)
	}
	gpus, err := ParseNvidiaSMI(string(raw))
	if err != nil {
		t.Fatal(err)
	}
	want := []GPU{
		{Name: "NVIDIA GeForce RTX 4070", Util: 35, MemUsedMiB: 2048, MemTotalMiB: 12282, TempC: 52},
		{Name: "Tesla T4", Util: -1, MemUsedMiB: 100, MemTotalMiB: 15360, TempC: -1},
	}
	if len(gpus) != len(want) {
		t.Fatalf("gpus = %+v", gpus)
	}
	for i := range want {
		if gpus[i] != want[i] {
			t.Errorf("gpu %d = %+v, veut %+v", i, gpus[i], want[i])
		}
	}
}

func TestParseNvidiaSMI_EmptyAndMalformed(t *testing.T) {
	gpus, err := ParseNvidiaSMI("  \n")
	if err != nil || len(gpus) != 0 {
		t.Errorf("sortie vide : %v, %v", gpus, err)
	}
	for _, in := range []string{"RTX, 1, 2\n", "RTX, x, 2, 3, 4\n"} {
		if _, err := ParseNvidiaSMI(in); err == nil {
			t.Errorf("%q : erreur attendue", in)
		}
	}
}

func TestFindNvidiaSMI(t *testing.T) {
	inPath := func(string) (string, error) { return "/usr/bin/nvidia-smi", nil }
	notInPath := func(string) (string, error) { return "", errors.New("absent") }
	exists := func(string) error { return nil }
	missing := func(string) error { return os.ErrNotExist }
	if got := FindNvidiaSMI(inPath, missing); got != "/usr/bin/nvidia-smi" {
		t.Errorf("PATH : %q", got)
	}
	if got := FindNvidiaSMI(notInPath, exists); got != WSLNvidiaSMI {
		t.Errorf("WSL : %q", got)
	}
	if got := FindNvidiaSMI(notInPath, missing); got != "" {
		t.Errorf("absent : %q", got)
	}
}

// fakeBin écrit un script shell qui joue nvidia-smi.
func fakeBin(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "nvidia-smi")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestNvidiaSMI_Read(t *testing.T) {
	bin := fakeBin(t, `echo "RTX, 10, 1, 2, 30"`)
	gpus, err := NvidiaSMI{Bin: bin}.Read(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(gpus) != 1 || gpus[0].Name != "RTX" || gpus[0].Util != 10 {
		t.Errorf("gpus = %+v", gpus)
	}
}

func TestNvidiaSMI_Timeout(t *testing.T) {
	bin := fakeBin(t, "exec sleep 5")
	start := time.Now()
	_, err := NvidiaSMI{Bin: bin, Timeout: 100 * time.Millisecond}.Read(context.Background())
	if err == nil {
		t.Fatal("délai dépassé : erreur attendue")
	}
	if time.Since(start) > 3*time.Second {
		t.Errorf("le délai n'a pas coupé (%s)", time.Since(start))
	}
}

func TestNvidiaSMI_Failure(t *testing.T) {
	bin := fakeBin(t, "echo 'NVIDIA-SMI has failed' >&2; exit 9")
	if _, err := (NvidiaSMI{Bin: bin}).Read(context.Background()); err == nil {
		t.Fatal("erreur attendue")
	}
}
