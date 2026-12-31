// Package safecmd lance un sous-processus de façon sûre (SEC-10) :
// environnement sur liste blanche (ni URI MongoDB ni autre secret de
// jarvisapp), son propre groupe de processus tué au délai et après la fin
// (un petit-enfant laissé derrière ne survit pas), sortie bornée.
// Unix seulement (macOS, Linux).
package safecmd

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"
)

// BaseKeys : variables toujours gardées.
var BaseKeys = []string{
	"PATH", "HOME", "USER", "LOGNAME", "SHELL", "TERM", "LANG", "TZ", "TMPDIR",
	"HTTP_PROXY", "HTTPS_PROXY", "NO_PROXY", "http_proxy", "https_proxy", "no_proxy",
	"SSL_CERT_FILE", "SSL_CERT_DIR",
}

// BasePrefixes : familles toujours gardées (locale, dossiers XDG).
var BasePrefixes = []string{"LC_", "XDG_"}

// Allow : ce qu'un appelant garde en plus de la base.
type Allow struct {
	Keys     []string
	Prefixes []string
}

// Env tire de environ les seules variables de la base et de extra (nil :
// la base seule). Entrées sans « = » ou sans nom retirées ; pour une clé
// répétée, la première valeur l'emporte.
func Env(environ []string, extra *Allow) []string {
	keys := map[string]bool{}
	for _, k := range BaseKeys {
		keys[k] = true
	}
	prefixes := append([]string(nil), BasePrefixes...)
	if extra != nil {
		for _, k := range extra.Keys {
			keys[k] = true
		}
		prefixes = append(prefixes, extra.Prefixes...)
	}
	var env []string
	seen := map[string]bool{}
	for _, kv := range environ {
		k, _, ok := strings.Cut(kv, "=")
		if !ok || k == "" || seen[k] {
			continue
		}
		keep := keys[k]
		for _, p := range prefixes {
			if strings.HasPrefix(k, p) {
				keep = true
			}
		}
		if keep {
			seen[k] = true
			env = append(env, kv)
		}
	}
	return env
}

// DefaultWaitDelay : après l'arrêt, attente maximale des pipes encore
// tenus par un descendant.
const DefaultWaitDelay = 5 * time.Second

// Command : exec.CommandContext préparé (Prepare) avec l'environnement de
// base. Un appelant qui a besoin d'autres variables remplace cmd.Env par
// Env(os.Environ(), &Allow{…}).
func Command(ctx context.Context, name string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, name, args...)
	Prepare(cmd)
	cmd.Env = Env(os.Environ(), nil)
	return cmd
}

// Prepare met la commande dans son propre groupe et fait tuer tout le
// groupe à l'annulation du contexte (et non le seul processus lancé).
func Prepare(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.Setpgid = true
	cmd.Cancel = func() error { return KillGroup(cmd) }
	if cmd.WaitDelay == 0 {
		cmd.WaitDelay = DefaultWaitDelay
	}
}

// KillGroup tue (SIGKILL) le groupe de la commande. Jamais démarrée ou
// groupe déjà vide : pas une erreur.
func KillGroup(cmd *exec.Cmd) error {
	if cmd.Process == nil || cmd.Process.Pid <= 0 {
		return nil
	}
	err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	if err == nil || errors.Is(err, syscall.ESRCH) {
		return nil
	}
	return err
}

// Reap, après Wait, tue ce que la commande a laissé dans son groupe (un
// processus en arrière-plan). Sûr : tant qu'un groupe a des membres, son
// identifiant n'est pas réattribué.
func Reap(cmd *exec.Cmd) { _ = KillGroup(cmd) }

// DefaultMax : borne par défaut d'un TailBuffer (64 Kio).
const DefaultMax = 64 << 10

// TailBuffer garde les Max derniers octets écrits (les erreurs sont à la
// fin d'une sortie). Max 0 : DefaultMax. Non sûr en concurrence, comme
// bytes.Buffer (exec copie stdout et stderr dans un seul goroutine quand
// c'est le même Writer).
type TailBuffer struct {
	Max       int
	buf       []byte
	truncated bool
}

func (b *TailBuffer) max() int {
	if b.Max > 0 {
		return b.Max
	}
	return DefaultMax
}

// Write n'échoue jamais (sinon exec arrêterait la copie).
func (b *TailBuffer) Write(p []byte) (int, error) {
	n := len(p)
	b.buf = append(b.buf, p...)
	if over := len(b.buf) - b.max(); over > 0 {
		b.buf = append(b.buf[:0], b.buf[over:]...)
		b.truncated = true
	}
	return n, nil
}

// String : le contenu gardé, sans caractère UTF-8 coupé au début.
func (b *TailBuffer) String() string {
	s := b.buf
	if b.truncated {
		for i := 0; i < len(s) && i < utf8.UTFMax; i++ {
			if utf8.RuneStart(s[i]) {
				s = s[i:]
				break
			}
		}
	}
	return string(s)
}

// Truncated : du début a été perdu.
func (b *TailBuffer) Truncated() bool { return b.truncated }
