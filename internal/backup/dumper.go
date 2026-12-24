package backup

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync"
)

// Dumper écrit une sauvegarde complète de la base dans path.
type Dumper interface {
	Dump(ctx context.Context, path string) error
}

// stderrMax : sortie d'erreur gardée dans un message (la fin : la cause y
// est).
const stderrMax = 2000

// MongodumpDumper : `mongodump --archive --gzip`, restaurable par
// `mongorestore --archive=<fichier> --gzip`. L'URI (mot de passe compris)
// passe par un fichier --config 0600, jamais en argument : un argument se
// lit dans ps.
type MongodumpDumper struct {
	Bin      string
	URI      string
	Database string
	// Exclude : les collections à laisser hors de la sauvegarde (instances
	// de contrôle), calculées juste avant ; l'état du réplicateur
	// (_jarvis_sync) l'est toujours.
	Exclude func(ctx context.Context) ([]string, error)
	// Run lance la commande (nil : cmd.Run) — remplacé dans les tests.
	Run func(cmd *exec.Cmd) error
}

func (d MongodumpDumper) Dump(ctx context.Context, path string) error {
	exclude := []string{"_jarvis_sync"}
	if d.Exclude != nil {
		more, err := d.Exclude(ctx)
		if err != nil {
			return fmt.Errorf("backup: collections à exclure : %w", err)
		}
		exclude = append(exclude, more...)
	}
	cfg, err := os.CreateTemp("", "jarvis-mongodump-*.yaml")
	if err != nil {
		return fmt.Errorf("backup: fichier de configuration : %w", err)
	}
	defer os.Remove(cfg.Name())
	uri, _ := json.Marshal(d.URI) // une chaîne JSON est une chaîne YAML valide
	if err := cfg.Chmod(0o600); err != nil {
		cfg.Close()
		return err
	}
	if _, err := fmt.Fprintf(cfg, "uri: %s\n", uri); err != nil {
		cfg.Close()
		return err
	}
	if err := cfg.Close(); err != nil {
		return err
	}

	args := []string{"--config=" + cfg.Name(), "--db=" + d.Database, "--archive=" + path, "--gzip"}
	for _, c := range exclude {
		args = append(args, "--excludeCollection="+c)
	}
	cmd := exec.CommandContext(ctx, d.Bin, args...)
	cmd.Env = cleanEnv(os.Environ())
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	cmd.Stdout = &stderr
	run := d.Run
	if run == nil {
		run = (*exec.Cmd).Run
	}
	if err := run(cmd); err != nil {
		os.Remove(path)
		return fmt.Errorf("backup: mongodump : %v : %s", err, tail(stderr.String(), stderrMax))
	}
	return nil
}

// cleanEnv : l'environnement sans les URI de base (qui contiennent un mot
// de passe) — mongodump n'en a pas besoin, il lit son fichier de config.
func cleanEnv(env []string) []string {
	out := make([]string, 0, len(env))
	for _, e := range env {
		if strings.HasPrefix(e, "MONGO_URI=") || strings.HasPrefix(e, "MONGO_LOCAL_URI=") {
			continue
		}
		out = append(out, e)
	}
	return out
}

// tail : la fin de s, bornée à max caractères.
func tail(s string, max int) string {
	s = strings.TrimSpace(s)
	if r := []rune(s); len(r) > max {
		return "…" + string(r[len(r)-max:])
	}
	return s
}

// FakeDumper : écrit une petite archive factice et note les chemins.
type FakeDumper struct {
	mu    sync.Mutex
	Paths []string
	Err   error
	// Hook : appelé pendant la sauvegarde (tests de concurrence).
	Hook func()
}

func (f *FakeDumper) Dump(_ context.Context, path string) error {
	if f.Hook != nil {
		f.Hook()
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.Err != nil {
		return f.Err
	}
	f.Paths = append(f.Paths, path)
	return os.WriteFile(path, []byte{0x1f, 0x8b, 0, 0}, 0o600)
}

// Count : le nombre de sauvegardes réussies.
func (f *FakeDumper) Count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.Paths)
}
