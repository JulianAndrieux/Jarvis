package models

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Processus auxiliaire : quand MODELS_FAKE_SERVER_PORT est défini, le
// binaire de test joue un llama-server (répond /health).
func TestMain(m *testing.M) {
	if f := os.Getenv("MODELS_FAKE_ENV_FILE"); f != "" {
		os.WriteFile(f, []byte(strings.Join(os.Environ(), "\n")), 0o600)
	}
	if port := os.Getenv("MODELS_FAKE_SERVER_PORT"); port != "" {
		http.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, `{"status":"ok"}`) })
		http.ListenAndServe("127.0.0.1:"+port, nil)
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func freePort(t *testing.T) int {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

// Vrai processus : démarré, prêt, arrêté par son port.
func TestProcessRunner_StartHealthyStop(t *testing.T) {
	port := freePort(t)
	r := ProcessRunner{Binary: os.Args[0], LogDir: t.TempDir(),
		ExtraEnv: []string{"MODELS_FAKE_SERVER_PORT=" + strconv.Itoa(port)}}
	ctx := context.Background()
	if r.Healthy(ctx, port) {
		t.Fatal("healthy before start")
	}
	if err := r.Start(Server{Name: "faux", Port: port, Args: []string{"-test.run=^$"}}); err != nil {
		t.Fatal(err)
	}
	// Marge large : sous la charge de go test ./..., le sous-processus
	// peut mettre plus de 10 s à écouter (vu en vérification de ticket).
	deadline := time.Now().Add(45 * time.Second)
	for !r.Healthy(ctx, port) {
		if time.Now().After(deadline) {
			t.Fatal("never healthy")
		}
		time.Sleep(50 * time.Millisecond)
	}
	if err := r.Stop(port); err != nil {
		t.Fatal(err)
	}
	if r.Healthy(ctx, port) {
		t.Error("still healthy after stop")
	}
	if _, err := os.Stat(r.LogDir + "/faux.log"); err != nil {
		t.Errorf("no log file: %v", err)
	}
	// Rien n'écoute : pas d'erreur.
	if err := r.Stop(port); err != nil {
		t.Errorf("stop on a free port: %v", err)
	}
}

// SEC-10 : le serveur reçoit un environnement sur liste blanche (plus
// ExtraEnv), jamais les URI MongoDB de jarvisapp.
func TestProcessRunner_EnvIsAllowlisted(t *testing.T) {
	t.Setenv("MONGO_URI", "mongodb://secret")
	t.Setenv("GGML_METAL_X", "1")
	envFile := filepath.Join(t.TempDir(), "env")
	r := ProcessRunner{Binary: os.Args[0], LogDir: t.TempDir(),
		ExtraEnv: []string{"MODELS_FAKE_ENV_FILE=" + envFile}}
	if err := r.Start(Server{Name: "env", Args: []string{"-test.run=^$"}}); err != nil {
		t.Fatal(err)
	}
	var env string
	deadline := time.Now().Add(45 * time.Second)
	for {
		if data, err := os.ReadFile(envFile); err == nil && len(data) > 0 {
			env = "\n" + string(data) + "\n"
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("le serveur n'a jamais écrit son environnement")
		}
		time.Sleep(50 * time.Millisecond)
	}
	if strings.Contains(env, "MONGO_URI") {
		t.Error("MONGO_URI transmis au serveur")
	}
	if !strings.Contains(env, "\nGGML_METAL_X=1\n") {
		t.Error("GGML_METAL_X retiré")
	}
}
