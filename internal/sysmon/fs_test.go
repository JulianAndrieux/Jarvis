package sysmon

import (
	"path/filepath"
	"testing"
)

func TestUsage(t *testing.T) {
	u := Usage(Volume{Name: "tmp", Path: t.TempDir()})
	if u.Err != "" {
		t.Fatal(u.Err)
	}
	if u.Total == 0 || u.Free == 0 || u.Free > u.Total || u.Used != u.Total-u.Free {
		t.Errorf("usage = %+v", u)
	}
	u = Usage(Volume{Name: "absent", Path: filepath.Join(t.TempDir(), "nope")})
	if u.Err == "" {
		t.Error("chemin inexistant : erreur attendue")
	}
}

func TestIsWSL(t *testing.T) {
	if !IsWSL("6.18.58.1-microsoft-standard-WSL2\n") {
		t.Error("WSL2 non reconnu")
	}
	if !IsWSL("4.4.0-19041-Microsoft") {
		t.Error("WSL1 non reconnu")
	}
	if IsWSL("6.8.0-generic") {
		t.Error("Linux ordinaire pris pour WSL")
	}
}

func TestDefaultVolumes(t *testing.T) {
	all := func(string) bool { return true }
	none := func(string) bool { return false }
	vs := DefaultVolumes("/home/j", "/home/j/dev/Jarvis", "", true, all)
	paths := map[string]bool{}
	for _, v := range vs {
		if paths[v.Path] {
			t.Errorf("doublon %s", v.Path)
		}
		paths[v.Path] = true
	}
	for _, want := range []string{"/home/j/.jarvis", "/home/j/dev/Jarvis", "/mnt/c"} {
		if !paths[want] {
			t.Errorf("%s absent : %+v", want, vs)
		}
	}
	for _, v := range vs {
		if v.Path == "/mnt/c" && v.Note == "" {
			t.Error("/mnt/c sans mention de l'espace réel")
		}
	}
	if vs := DefaultVolumes("/home/j", "/home/j/.jarvis", "/home/j/.jarvis", false, all); len(vs) != 1 {
		t.Errorf("dédoublonnage : %+v", vs)
	}
	for _, v := range DefaultVolumes("/home/j", "", "/tmp/w", true, none) {
		if v.Path == "/mnt/c" {
			t.Error("/mnt/c ajouté alors qu'il n'existe pas")
		}
	}
	for _, v := range DefaultVolumes("/home/j", "", "", false, all) {
		if v.Path == "/mnt/c" {
			t.Error("/mnt/c ajouté hors WSL")
		}
	}
}
