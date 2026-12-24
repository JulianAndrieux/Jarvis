package backup

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const secretURI = "mongodb://jarvis:s3cr3t@127.0.0.1:27017/?replicaSet=rs0"

func TestMongodumpDumper_Args(t *testing.T) {
	t.Setenv("MONGO_URI", "mongodb+srv://atlas-secret")
	t.Setenv("MONGO_LOCAL_URI", secretURI)
	out := filepath.Join(t.TempDir(), "jarvis.archive.gz")
	var cmd *exec.Cmd
	var configPath, configContent string
	var configMode os.FileMode
	d := MongodumpDumper{
		Bin: "/usr/bin/mongodump", URI: secretURI, Database: "jarvis",
		Exclude: func(context.Context) ([]string, error) { return []string{"jobs_deploycheck", "emails_check"}, nil },
		Run: func(c *exec.Cmd) error {
			cmd = c
			for _, a := range c.Args {
				if p, ok := strings.CutPrefix(a, "--config="); ok {
					configPath = p
					b, _ := os.ReadFile(p)
					configContent = string(b)
					info, _ := os.Stat(p)
					configMode = info.Mode().Perm()
				}
			}
			return os.WriteFile(out, []byte{0x1f, 0x8b}, 0o600)
		},
	}
	if err := d.Dump(context.Background(), out); err != nil {
		t.Fatalf("Dump: %v", err)
	}
	if cmd.Path != "/usr/bin/mongodump" {
		t.Errorf("binaire = %s", cmd.Path)
	}
	args := strings.Join(cmd.Args[1:], " ")
	for _, want := range []string{"--db=jarvis", "--archive=" + out, "--gzip", "--excludeCollection=_jarvis_sync", "--excludeCollection=jobs_deploycheck", "--excludeCollection=emails_check"} {
		if !strings.Contains(args, want) {
			t.Errorf("arguments sans %q : %s", want, args)
		}
	}
	if strings.Contains(args, "s3cr3t") || strings.Contains(args, "mongodb://") {
		t.Errorf("l'URI apparaît dans les arguments : %s", args)
	}
	if !strings.Contains(configContent, `uri: "`+secretURI+`"`) {
		t.Errorf("config = %q", configContent)
	}
	if configMode != 0o600 {
		t.Errorf("mode du fichier de config = %v", configMode)
	}
	if _, err := os.Stat(configPath); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("fichier de config laissé : %v", err)
	}
	for _, e := range cmd.Env {
		if strings.HasPrefix(e, "MONGO_URI=") || strings.HasPrefix(e, "MONGO_LOCAL_URI=") {
			t.Errorf("environnement de la commande : %s", e)
		}
	}
}

func TestMongodumpDumper_ErrorIncludesStderrAndRemovesPartialFile(t *testing.T) {
	out := filepath.Join(t.TempDir(), "jarvis.archive.gz")
	var configPath string
	d := MongodumpDumper{
		Bin: "mongodump", URI: secretURI, Database: "jarvis",
		Run: func(c *exec.Cmd) error {
			for _, a := range c.Args {
				if p, ok := strings.CutPrefix(a, "--config="); ok {
					configPath = p
				}
			}
			os.WriteFile(out, []byte("partiel"), 0o600)
			c.Stderr.Write([]byte(strings.Repeat("x", 5000) + "Failed: connection refused"))
			return errors.New("exit status 1")
		},
	}
	err := d.Dump(context.Background(), out)
	if err == nil || !strings.Contains(err.Error(), "connection refused") {
		t.Fatalf("err = %v", err)
	}
	if len(err.Error()) > 2300 {
		t.Errorf("erreur non bornée : %d caractères", len(err.Error()))
	}
	if strings.Contains(err.Error(), "s3cr3t") {
		t.Error("l'URI apparaît dans l'erreur")
	}
	if _, err := os.Stat(out); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("fichier partiel laissé : %v", err)
	}
	if _, err := os.Stat(configPath); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("fichier de config laissé après un échec : %v", err)
	}
}

func TestMongodumpDumper_ExcludeError(t *testing.T) {
	d := MongodumpDumper{Bin: "mongodump", URI: secretURI, Database: "jarvis",
		Exclude: func(context.Context) ([]string, error) { return nil, errors.New("base injoignable") },
		Run:     func(*exec.Cmd) error { t.Fatal("lancé malgré l'erreur"); return nil },
	}
	if err := d.Dump(context.Background(), filepath.Join(t.TempDir(), "x")); err == nil || !strings.Contains(err.Error(), "base injoignable") {
		t.Errorf("err = %v", err)
	}
}
