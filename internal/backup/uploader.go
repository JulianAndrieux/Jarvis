package backup

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Uploader envoie une sauvegarde vers le service cloud de l'utilisateur.
type Uploader interface {
	Upload(ctx context.Context, path string) error
}

// DefaultUploadTimeout : durée maximale d'un envoi.
const DefaultUploadTimeout = 30 * time.Minute

// ParseCommand découpe une commande d'envoi en arguments (guillemets
// simples et doubles, sans shell). {file} (le chemin de l'archive) est
// obligatoire ; {name} (son nom) facultatif. Vide : nil, nil (envoi
// désactivé).
func ParseCommand(s string) ([]string, error) {
	var args []string
	var cur strings.Builder
	inArg := false
	var quote rune
	for _, r := range s {
		switch {
		case quote != 0:
			if r == quote {
				quote = 0
			} else {
				cur.WriteRune(r)
			}
		case r == '"' || r == '\'':
			quote, inArg = r, true
		case r == ' ' || r == '\t' || r == '\n':
			if inArg {
				args = append(args, cur.String())
				cur.Reset()
				inArg = false
			}
		default:
			cur.WriteRune(r)
			inArg = true
		}
	}
	if quote != 0 {
		return nil, fmt.Errorf("backup: commande d'envoi : guillemet %c non fermé", quote)
	}
	if inArg {
		args = append(args, cur.String())
	}
	if len(args) == 0 {
		return nil, nil
	}
	hasFile := false
	for _, a := range args[1:] {
		if strings.Contains(a, "{file}") {
			hasFile = true
		}
	}
	if !hasFile {
		return nil, errors.New("backup: commande d'envoi sans {file} (le chemin de l'archive)")
	}
	return args, nil
}

// CommandUploader lance la commande configurée, sans shell : le nom du
// fichier n'est jamais interprété. Tout le groupe de processus est tué au
// délai.
type CommandUploader struct {
	Args    []string
	Timeout time.Duration
}

func (u CommandUploader) Upload(ctx context.Context, path string) error {
	if len(u.Args) == 0 {
		return errors.New("backup: aucune commande d'envoi")
	}
	timeout := u.Timeout
	if timeout <= 0 {
		timeout = DefaultUploadTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	args := make([]string, len(u.Args))
	for i, a := range u.Args {
		a = strings.ReplaceAll(a, "{file}", path)
		args[i] = strings.ReplaceAll(a, "{name}", filepath.Base(path))
	}
	cmd := exec.CommandContext(ctx, args[0], args[1:]...)
	cmd.Env = cleanEnv(cmd.Environ())
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = 5 * time.Second
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Run(); err != nil {
		if ctx.Err() == context.DeadlineExceeded {
			return fmt.Errorf("backup: envoi interrompu au bout de %s : %s", timeout, tail(out.String(), stderrMax))
		}
		return fmt.Errorf("backup: envoi (%s) : %v : %s", filepath.Base(args[0]), err, tail(out.String(), stderrMax))
	}
	return nil
}

// FakeUploader note les envois.
type FakeUploader struct {
	mu    sync.Mutex
	Paths []string
	Err   error
}

func (f *FakeUploader) Upload(_ context.Context, path string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.Err != nil {
		return f.Err
	}
	f.Paths = append(f.Paths, path)
	return nil
}
