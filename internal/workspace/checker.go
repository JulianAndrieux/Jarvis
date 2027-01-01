package workspace

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/JulianAndrieux/Jarvis/internal/sandbox"
)

// Checker lance les vérifications et les tests dans une copie de travail.
// Le code testé a été écrit par l'agent et s'exécute avant la revue
// humaine : environnement vidé (aucun secret, MONGO_URI compris),
// téléchargement de modules interdit (GOPROXY=off), délai borné, et tout
// le groupe de processus tué au dépassement. Avec Sandbox (SEC-17), chaque
// commande est en plus enfermée par bubblewrap : sans réseau, ~/.jarvis
// masqué, racine en lecture seule. Sans bwrap, ces garanties manquent (même
// utilisateur, réseau local possible) et le rapport le dit.
type Checker struct {
	// Timeout borne une commande (0 : 10 minutes).
	Timeout time.Duration
	// MaxReport borne le rapport rendu (0 : 6000 caractères, la fin de la
	// sortie : c'est là que sont les échecs).
	MaxReport int
	// Sandbox, si non nil, enferme chaque commande (SEC-17) : sans réseau,
	// ~/.jarvis et les autres secrets masqués, seuls la copie de travail,
	// un dossier temporaire et GoCache en écriture.
	Sandbox *sandbox.Sandbox
	// GoCache : cache de compilation dédié ("" : celui de l'utilisateur) —
	// le code d'un ticket n'écrit pas dans le cache qui compile le binaire
	// de production.
	GoCache string
	// TemplGenerate remplace `templ generate ./...` dans FreshTempl (tests) ;
	// nil en production : la vraie commande, dans le bac à sable.
	TemplGenerate func(ctx context.Context, dir string) (string, bool)
}

var (
	goEnvOnce sync.Once
	goEnv     map[string]string
)

// goPaths : caches et chemins de Go de l'utilisateur, pour que les tests
// réutilisent les modules déjà téléchargés sans réseau.
func goPaths() map[string]string {
	goEnvOnce.Do(func() {
		goEnv = map[string]string{}
		out, err := exec.Command("go", "env", "GOCACHE", "GOMODCACHE", "GOPATH").Output()
		if err != nil {
			return
		}
		lines := strings.Split(strings.TrimSpace(string(out)), "\n")
		for i, k := range []string{"GOCACHE", "GOMODCACHE", "GOPATH"} {
			if i < len(lines) {
				goEnv[k] = lines[i]
			}
		}
	})
	return goEnv
}

// env est l'environnement minimal des commandes : de quoi trouver les
// outils et les caches, rien d'autre. tmp ("" : os.TempDir()) est le
// dossier temporaire de la commande ; GoCache remplace le cache Go de
// l'utilisateur. Dans le bac à sable, -buildvcs=false : le dépôt git
// principal y est en lecture seule.
func (c Checker) env(tmp string) []string {
	if tmp == "" {
		tmp = os.TempDir()
	}
	flags := "-mod=readonly"
	if c.Sandbox.Enabled() {
		flags += " -buildvcs=false"
	}
	env := []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + os.Getenv("HOME"),
		"TMPDIR=" + tmp,
		"GOPROXY=off",
		"GOFLAGS=" + flags,
		// Même compilation que la production, sans cgo (ticket « Sécu
		// deploy-cgo-include-hors-commit ») : sinon un préambule cgo se
		// résoudrait ici autrement qu'en production.
		"CGO_ENABLED=0",
	}
	for k, v := range goPaths() {
		if k == "GOCACHE" && c.GoCache != "" {
			continue
		}
		env = append(env, k+"="+v)
	}
	if c.GoCache != "" {
		env = append(env, "GOCACHE="+c.GoCache)
	}
	return env
}

// policy : la politique du bac à sable d'une commande (SEC-17).
func (c Checker) policy(dir, tmp string) (sandbox.Policy, error) {
	home, _ := os.UserHomeDir()
	if abs, err := filepath.Abs(dir); err == nil {
		dir = abs
	}
	w := []string{dir, tmp}
	if c.GoCache != "" {
		w = append(w, c.GoCache)
	}
	p := sandbox.Policy{Hide: sandbox.DefaultHidden(home), Writable: w, Network: sandbox.None, Chdir: dir}
	// Le .git de la copie en lecture seule : Jarvis lance git dessus hors
	// du bac à sable (ticket « Sécu sandbox-evasion-gitdir-worktree »).
	if g := filepath.Join(dir, ".git"); lexists(g) {
		p.Protect = []string{g}
	}
	// <copie>/.claude aussi : un `go test` n'y dépose aucun réglage de
	// projet que la session Claude suivante, lancée dans ce dossier,
	// chargerait (ticket « Sécu sandbox-claude-project-settings-copie »).
	cd, err := protectClaudeDir(dir)
	if err != nil {
		return sandbox.Policy{}, err
	}
	p.Protect = append(p.Protect, cd)
	return p, nil
}

// protectClaudeDir : <dir>/.claude, créé vide s'il manque, à monter en
// lecture seule. Un lien ou un fichier est refusé : le montage ne suit
// jamais un lien vers un dossier de l'hôte. (Même règle que dans
// claudecode, sans l'importer : sens des dépendances.)
func protectClaudeDir(dir string) (string, error) {
	p := filepath.Join(dir, ".claude")
	fi, err := os.Lstat(p)
	switch {
	case os.IsNotExist(err):
		if err := os.Mkdir(p, 0o755); err != nil {
			return "", fmt.Errorf("création de %s : %w", p, err)
		}
		return p, nil
	case err != nil:
		return "", err
	case !fi.IsDir():
		return "", fmt.Errorf("%s n'est pas un dossier (lien ou fichier) : vérification refusée — ticket « Sécu sandbox-claude-project-settings-copie »", p)
	}
	return p, nil
}

// lexists : p existe (un lien, même cassé, compte).
func lexists(p string) bool {
	_, err := os.Lstat(p)
	return err == nil
}

// sandboxLine : la première ligne du rapport de vérification.
func (c Checker) sandboxLine() string {
	if c.Sandbox.Enabled() {
		return "bac à sable : bubblewrap (sans réseau, ~/.jarvis masqué)\n"
	}
	return "bac à sable : aucun — le code du ticket tourne avec les droits de l'utilisateur\n"
}

func (c Checker) timeout() time.Duration {
	if c.Timeout > 0 {
		return c.Timeout
	}
	return 10 * time.Minute
}

// run exécute une commande dans dir ; ok=false si elle échoue ou dépasse
// le délai.
func (c Checker) run(ctx context.Context, dir, name string, args ...string) (string, bool) {
	ctx, cancel := context.WithTimeout(ctx, c.timeout())
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	tmp := ""
	if c.Sandbox.Enabled() {
		// Un dossier temporaire par commande, sur l'hôte : le /tmp du bac à
		// sable est neuf et disparaît avec lui.
		t, err := os.MkdirTemp("", "jarvis-check-*")
		if err != nil {
			return fmt.Sprintf("bac à sable : dossier temporaire : %v", err), false
		}
		defer os.RemoveAll(t)
		tmp = t
		if c.GoCache != "" {
			if err := os.MkdirAll(c.GoCache, 0o700); err != nil {
				return fmt.Sprintf("bac à sable : cache Go : %v", err), false
			}
		}
	}
	cmd.Env = c.env(tmp)
	// La politique n'est calculée (et <copie>/.claude créé) qu'avec un bac
	// à sable : sans lui, Wrap ne fait rien.
	if c.Sandbox.Enabled() {
		pol, err := c.policy(dir, tmp)
		if err != nil {
			return fmt.Sprintf("bac à sable : %v", err), false
		}
		if err := c.Sandbox.Wrap(cmd, pol); err != nil {
			return fmt.Sprintf("bac à sable : %v", err), false
		}
	}
	// Groupe de processus : au délai, tuer aussi le binaire de test lancé
	// par `go test` (sinon il continue, orphelin).
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = 5 * time.Second
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	err := cmd.Run()
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return fmt.Sprintf("%s\n→ délai dépassé (%s) : commande arrêtée.", out.String(), c.timeout()), false
	}
	return out.String(), err == nil
}

func (c Checker) clip(s string) string {
	max := c.MaxReport
	if max <= 0 {
		max = 6000
	}
	if len(s) <= max {
		return s
	}
	cut := len(s) - max
	for cut < len(s) && (s[cut]&0xC0) == 0x80 {
		cut++
	}
	return "… (début tronqué)\n" + s[cut:]
}

// Tests lance `go test -count=1 pkg` ("./..." : toute la suite unitaire).
func (c Checker) Tests(ctx context.Context, dir, pkg string) (string, bool) {
	if pkg == "" {
		pkg = "./..."
	}
	out, ok := c.run(ctx, dir, "go", "test", "-count=1", pkg)
	return c.clip(out), ok
}

// Checks : génération des gabarits templ (s'il y en a), gofmt, go vet,
// go build. S'arrête au premier échec.
func (c Checker) Checks(ctx context.Context, dir string) (string, bool) {
	var report strings.Builder
	report.WriteString(c.sandboxLine())
	if hasTempl(dir) {
		if _, err := exec.LookPath("templ"); err == nil {
			if out, ok := c.run(ctx, dir, "templ", "generate", "./..."); !ok {
				return c.clip(report.String() + "templ generate : échec\n" + out), false
			}
		}
	}
	out, ok := c.run(ctx, dir, "gofmt", "-l", ".")
	if !ok || strings.TrimSpace(out) != "" {
		return c.clip(report.String() + "gofmt : fichiers à formater\n" + out), false
	}
	report.WriteString("gofmt : ok\n")
	if out, ok := c.run(ctx, dir, "go", "vet", "./..."); !ok {
		return c.clip(report.String() + "go vet : échec\n" + out), false
	}
	report.WriteString("go vet : ok\n")
	if out, ok := c.run(ctx, dir, "go", "build", "./..."); !ok {
		return c.clip(report.String() + "go build : échec\n" + out), false
	}
	report.WriteString("go build : ok\n")
	return report.String(), true
}

func hasTempl(dir string) bool {
	found := false
	filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil || found {
			return filepath.SkipAll
		}
		if d.IsDir() && (d.Name() == ".git" || d.Name() == "node_modules") {
			return filepath.SkipDir
		}
		if strings.HasSuffix(d.Name(), ".templ") {
			found = true
		}
		return nil
	})
	return found
}
