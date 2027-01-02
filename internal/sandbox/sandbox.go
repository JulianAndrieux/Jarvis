// Package sandbox enferme un sous-processus non fiable dans un bac à sable
// bubblewrap (bwrap, sans root ; audit SEC-17, SEC-13) : nouvel espace de
// PID avec un /proc neuf (l'environnement de jarvisapp n'y est plus
// lisible), racine en lecture seule, /tmp neuf, chemins sensibles masqués
// (~/.jarvis, ~/.ssh…), seuls les dossiers de travail en écriture et, au
// choix, pas de réseau. Linux seulement : sur macOS, ou sans bwrap,
// Detect le dit et l'appelant garde le comportement d'avant (mode auto)
// ou refuse de démarrer (mode on).
package sandbox

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"
)

// Network : ce que le processus enfermé voit du réseau.
type Network int

const (
	// Shared : le réseau de l'hôte (MongoDB, API d'Anthropic, port local).
	Shared Network = iota
	// None : un espace réseau vide (seule l'interface de bouclage, à lui).
	None
)

// Policy : ce que voit un processus enfermé. Tous les chemins sont
// absolus.
type Policy struct {
	// Hide : masqués (un dossier vide en mémoire à la place d'un dossier,
	// /dev/null à la place d'un fichier ; absent : ignoré).
	Hide []string
	// HideFiles : masqués par /dev/null (Wrap y range les fichiers de Hide).
	HideFiles []string
	// ReadOnly : remontés en lecture (un dossier sous /tmp, que le /tmp neuf
	// cacherait ; un dossier sous un masque). Doivent exister.
	ReadOnly []string
	// Writable : remontés en écriture. Doivent exister.
	Writable []string
	// Replace : Src remonté en écriture à la place de Dst, après Writable
	// (une copie jetable d'un fichier d'état). Src et Dst doivent exister.
	Replace []Bind
	// Protect : remontés en lecture après Writable et Replace — un fichier
	// ou un dossier qui s'exécutera hors du bac à sable, à l'intérieur d'un
	// dossier en écriture (réglages et extensions de Claude). Doivent
	// exister.
	Protect []string
	Network Network
	// Chdir : le dossier courant ("" : cmd.Dir, s'il est donné).
	Chdir string
}

// Bind : un montage de Src à la place de Dst.
type Bind struct{ Src, Dst string }

// resolvConf : la configuration DNS (remplacée dans les tests).
var resolvConf = "/etc/resolv.conf"

// Sandbox : un bwrap utilisable. nil : pas de bac à sable (toutes les
// méthodes sont sûres sur nil).
type Sandbox struct {
	Bwrap string // chemin absolu de bwrap
	// Hide : chemins masqués en plus dans chaque politique (secrets rangés
	// ailleurs que DefaultHidden, --sandbox-hide).
	Hide []string
}

// Enabled : un bac à sable est en place.
func (s *Sandbox) Enabled() bool { return s != nil && s.Bwrap != "" }

// Describe : « bubblewrap » ou « aucun ».
func (s *Sandbox) Describe() string {
	if s.Enabled() {
		return "bubblewrap"
	}
	return "aucun"
}

// DefaultHidden : les chemins masqués par défaut — secrets de Jarvis,
// clés et identifiants des outils courants, historiques, disques Windows
// (WSL) et dossiers d'exécution de l'utilisateur. Liste par exclusion :
// un secret rangé ailleurs reste lisible (l'appelant la complète).
func DefaultHidden(home string) []string {
	var out []string
	if home != "" && filepath.IsAbs(home) {
		for _, rel := range []string{
			".jarvis", ".ssh", ".gnupg", ".aws", ".azure", ".config/gcloud", ".config/gh",
			".docker", ".kube", ".netrc", ".git-credentials", ".claude", ".claude.json",
			".mongodb", ".dbshell", ".bash_history", ".zsh_history", ".local/share/keyrings",
		} {
			out = append(out, filepath.Join(home, rel))
		}
	}
	return append(out, "/mnt", "/run/user")
}

// Without : paths sans les chemins de drop.
func Without(paths []string, drop ...string) []string {
	var out []string
	for _, p := range paths {
		if !slices.Contains(drop, p) {
			out = append(out, p)
		}
	}
	return out
}

// Args : les arguments de bwrap pour lancer argv sous p (fonction pure :
// Hide est traité en dossiers, HideFiles en fichiers).
func (s *Sandbox) Args(p Policy, argv []string) []string {
	a := []string{"--die-with-parent", "--new-session", "--unshare-pid", "--unshare-ipc", "--unshare-uts", "--unshare-cgroup-try"}
	if p.Network == None {
		a = append(a, "--unshare-net")
	}
	a = append(a, "--ro-bind", "/", "/", "--dev", "/dev", "--proc", "/proc", "--tmpfs", "/tmp")
	for _, h := range p.Hide {
		a = append(a, "--tmpfs", h)
	}
	for _, h := range p.HideFiles {
		a = append(a, "--ro-bind", "/dev/null", h)
	}
	// Après les masques : un dossier de travail sous ~/.jarvis réapparaît.
	for _, r := range p.ReadOnly {
		a = append(a, "--ro-bind", r, r)
	}
	for _, w := range p.Writable {
		a = append(a, "--bind", w, w)
	}
	// Après Writable : pour bwrap, le dernier montage l'emporte. Protect en
	// dernier, pour l'emporter sur tout le reste.
	for _, b := range p.Replace {
		a = append(a, "--bind", b.Src, b.Dst)
	}
	for _, r := range p.Protect {
		a = append(a, "--ro-bind", r, r)
	}
	if p.Chdir != "" {
		a = append(a, "--chdir", p.Chdir)
	}
	a = append(a, "--")
	return append(a, argv...)
}

// Wrap fait lancer cmd (pas encore démarrée) par bwrap sous p. Ni Env, ni
// Dir, ni SysProcAttr ne changent (le groupe de safecmd reste celui de
// bwrap ; --die-with-parent emporte le processus enfermé avec lui). nil :
// rien ne change.
func (s *Sandbox) Wrap(cmd *exec.Cmd, p Policy) error {
	if !s.Enabled() {
		return nil
	}
	if cmd.Err != nil {
		return fmt.Errorf("sandbox: %w", cmd.Err)
	}
	target := cmd.Path
	if !filepath.IsAbs(target) {
		lp, err := exec.LookPath(target)
		if err != nil {
			return fmt.Errorf("sandbox: %w", err)
		}
		if target, err = filepath.Abs(lp); err != nil {
			return fmt.Errorf("sandbox: %w", err)
		}
	}
	r := Policy{Network: p.Network, Chdir: p.Chdir}
	if r.Chdir == "" && cmd.Dir != "" {
		abs, err := filepath.Abs(cmd.Dir)
		if err != nil {
			return fmt.Errorf("sandbox: %w", err)
		}
		r.Chdir = abs
	}
	hidden := append(append(slices.Clone(p.Hide), p.HideFiles...), s.Hide...)
	seen := map[string]bool{}
	for _, h := range hidden {
		if !filepath.IsAbs(h) {
			return fmt.Errorf("sandbox: chemin masqué relatif : %q", h)
		}
		if seen[h] {
			continue
		}
		seen[h] = true
		fi, err := os.Stat(h)
		if err != nil {
			continue // absent : rien à masquer
		}
		if fi.IsDir() {
			r.Hide = append(r.Hide, h)
		} else {
			r.HideFiles = append(r.HideFiles, h)
		}
	}
	for _, set := range []struct {
		in  []string
		out *[]string
	}{{p.ReadOnly, &r.ReadOnly}, {p.Writable, &r.Writable}, {p.Protect, &r.Protect}} {
		for _, d := range set.in {
			if !filepath.IsAbs(d) {
				return fmt.Errorf("sandbox: chemin relatif : %q", d)
			}
			if _, err := os.Stat(d); err != nil {
				return fmt.Errorf("sandbox: %w", err)
			}
			*set.out = append(*set.out, d)
		}
	}
	for _, b := range p.Replace {
		for _, f := range []string{b.Src, b.Dst} {
			if !filepath.IsAbs(f) {
				return fmt.Errorf("sandbox: chemin relatif : %q", f)
			}
			if _, err := os.Stat(f); err != nil {
				return fmt.Errorf("sandbox: %w", err)
			}
		}
		r.Replace = append(r.Replace, b)
	}
	if p.Network != None {
		if f := hiddenResolvConf(r.Hide); f != "" {
			r.ReadOnly = append(r.ReadOnly, f)
		}
	}
	argv := append([]string{target}, cmd.Args[1:]...)
	cmd.Path = s.Bwrap
	cmd.Args = append([]string{s.Bwrap}, s.Args(r, argv)...)
	return nil
}

// hiddenResolvConf : le fichier DNS réel s'il est sous un dossier masqué
// (WSL : /etc/resolv.conf mène à /mnt/wsl/resolv.conf). Le fichier seul est
// remonté : sans lui, le réseau partagé ne résout aucun nom.
func hiddenResolvConf(hidden []string) string {
	f, err := filepath.EvalSymlinks(resolvConf)
	if err != nil {
		return ""
	}
	for _, h := range hidden {
		if rel, err := filepath.Rel(h, f); err == nil && rel != ".." && !strings.HasPrefix(rel, "../") {
			return f
		}
	}
	return ""
}

// WrapTool enferme un outil qui lit le fichier input (pdftotext,
// pdftoppm) : sans réseau, secrets masqués (DefaultHidden du HOME courant),
// le dossier d'input en lecture, writable en écriture. nil : rien.
func (s *Sandbox) WrapTool(cmd *exec.Cmd, input string, writable ...string) error {
	if !s.Enabled() {
		return nil
	}
	dir, err := filepath.Abs(filepath.Dir(input))
	if err != nil {
		return fmt.Errorf("sandbox: %w", err)
	}
	home, _ := os.UserHomeDir()
	return s.Wrap(cmd, Policy{
		Hide:     DefaultHidden(home),
		ReadOnly: []string{dir},
		Writable: writable,
		Network:  None,
	})
}

// probeArgs : la sonde de Detect — les espaces de noms dont le bac à sable
// a besoin.
var probeArgs = []string{"--ro-bind", "/", "/", "--unshare-net", "--unshare-pid", "--proc", "/proc", "--dev", "/dev", "--", "true"}

// Detect choisit le bac à sable d'après mode : « off » (aucun), « auto »
// (bwrap s'il fonctionne, sinon aucun et un message « ATTENTION — … »),
// « on » (bwrap ou une erreur). Le message est à journaliser dans tous les
// cas.
func Detect(ctx context.Context, mode, bwrap string) (*Sandbox, string, error) {
	switch mode {
	case "off":
		return nil, "bac à sable désactivé (--sandbox=off) : le code des tickets et les conversions tournent avec les droits de l'utilisateur", nil
	case "auto", "on", "":
	default:
		return nil, "", fmt.Errorf("sandbox: mode inconnu %q (auto, on, off)", mode)
	}
	unavailable := func(reason string) (*Sandbox, string, error) {
		if mode == "on" {
			return nil, "", fmt.Errorf("sandbox: --sandbox=on mais bac à sable indisponible : %s", reason)
		}
		return nil, "ATTENTION — bac à sable indisponible : " + reason +
			". Le code des tickets et les conversions tournent avec les droits de l'utilisateur (installer bubblewrap, ou --sandbox=on pour l'exiger).", nil
	}
	if runtime.GOOS != "linux" {
		return unavailable("bubblewrap n'existe que sous Linux (" + runtime.GOOS + ")")
	}
	if bwrap == "" {
		bwrap = "bwrap"
	}
	path, err := exec.LookPath(bwrap)
	if err != nil {
		return unavailable(fmt.Sprintf("%s introuvable", bwrap))
	}
	if path, err = filepath.Abs(path); err != nil {
		return unavailable(err.Error())
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, path, probeArgs...).CombinedOutput()
	if err != nil {
		msg := strings.TrimSpace(string(out))
		if msg == "" {
			msg = err.Error()
		}
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			msg = "la sonde ne répond pas"
		}
		return unavailable("bwrap refuse de créer les espaces de noms (" + msg + ")")
	}
	return &Sandbox{Bwrap: path}, "bac à sable : bubblewrap (" + path + ")", nil
}
