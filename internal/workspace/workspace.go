// Package workspace gère les copies de travail isolées où l'agent
// développe un ticket (jalon 28) : une branche git ticket/<id> dans un
// worktree hors du dépôt principal. Toutes les commandes git sont
// lancées par Jarvis, jamais par l'agent — main n'est jamais modifié ici
// (le déploiement est une étape séparée, validée par l'utilisateur).
package workspace

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/JulianAndrieux/Jarvis/internal/safecmd"
)

// Manager crée et nettoie les copies de travail des tickets.
type Manager struct {
	// Repo est le dépôt principal (branche main).
	Repo string
	// Root accueille les copies de travail (ex. ~/.jarvis/worktrees).
	Root string
	// Base est la branche de départ (vide : "main").
	Base string
}

// safeID : un identifiant de ticket sert de nom de branche et de
// dossier — rien qui puisse sortir de Root ou passer pour une option git.
var safeID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]*$`)

func (m Manager) base() string {
	if m.Base == "" {
		return "main"
	}
	return m.Base
}

func branchName(id string) string { return "ticket/" + id }

// Dir est l'emplacement de la copie de travail d'un ticket.
func (m Manager) Dir(id string) string { return filepath.Join(m.Root, "ticket-"+id) }

// Prepare crée (ou retrouve) la copie de travail du ticket id, sur la
// branche ticket/<id> partant de main.
func (m Manager) Prepare(ctx context.Context, id string) (string, error) {
	if !safeID.MatchString(id) {
		return "", fmt.Errorf("workspace: identifiant de ticket refusé : %q", id)
	}
	dir := m.Dir(id)
	// Lstat : un .git devenu lien (même cassé) est vu, pour être refusé
	// plutôt que recréé.
	if _, err := os.Lstat(filepath.Join(dir, ".git")); err == nil {
		// Copie reprise : son .git doit être intact (ErrTampered sinon).
		cmd, err := m.gitCmd(ctx, dir, "status", "--porcelain")
		if err != nil {
			return "", err
		}
		// Si elle n'a aucun travail propre, la ramener au main actuel.
		// Avance rapide seulement — un échec (travail en cours, branche
		// divergente) laisse la copie telle quelle.
		if out, err := m.run(cmd, []string{"status", "--porcelain"}); err == nil && strings.TrimSpace(out) == "" {
			m.git(ctx, dir, "merge", "--ff-only", "-q", m.base())
		}
		return dir, nil
	}
	if err := os.MkdirAll(m.Root, 0o700); err != nil {
		return "", fmt.Errorf("workspace: %w", err)
	}
	args := []string{"worktree", "add", "-b", branchName(id), dir, m.base()}
	if m.branchExists(ctx, branchName(id)) {
		args = []string{"worktree", "add", dir, branchName(id)}
	}
	if _, err := m.git(ctx, m.Repo, args...); err != nil {
		return "", err
	}
	return dir, nil
}

func (m Manager) branchExists(ctx context.Context, branch string) bool {
	out, err := m.git(ctx, m.Repo, "branch", "--list", branch)
	return err == nil && strings.TrimSpace(out) != ""
}

// Diff retourne toutes les modifications de la copie de travail depuis
// son point de départ sur main — commitées ou non, fichiers nouveaux
// compris. Comparer à la base commune, pas à la pointe de main : main
// peut avoir avancé depuis, et ses commits apparaîtraient à l'envers.
//
// Le format est forcé (préfixes a/ b/, sans couleur ni diff externe),
// quelle que soit la configuration git du dépôt ou de l'utilisateur : le
// diff gardé sur le ticket est relu par tickets.ChangedFiles,
// SensitiveFiles et l'écran de revue (ticket « Sécu
// sec04-detection-go-mod-prefixes-git »).
//
// Le contenu est toujours montré en texte, sans textconv : les attributs
// des .gitattributes de la copie (-diff, binary, diff=<pilote> avec
// textconv) sont écrits par le code du ticket et cacheraient ou
// réécriraient le contenu des fichiers pour le relecteur et l'humain
// (ticket « Sécu relecture-diff-masque-par-gitattributes »).
func (m Manager) Diff(ctx context.Context, dir string) (string, error) {
	base, err := m.mergeBase(ctx, dir)
	if err != nil {
		return "", err
	}
	return m.git(ctx, dir, "-c", "diff.noprefix=false", "-c", "diff.mnemonicPrefix=false",
		"diff", "--cached", "--no-color", "--no-ext-diff", "--text", "--no-textconv", "--no-relative",
		"--src-prefix=a/", "--dst-prefix=b/", "--end-of-options", base)
}

// ChangedPaths : les fichiers modifiés depuis la base commune avec main,
// commités ou non, dans un format stable, indépendant de la configuration
// git (préfixes, couleurs, guillemets, renommages) : un chemin par entrée,
// tel quel. C'est la liste que lit le contrôle SEC-04 (go.mod/go.sum) ;
// un renommage compte pour ses deux chemins.
func (m Manager) ChangedPaths(ctx context.Context, dir string) ([]string, error) {
	base, err := m.mergeBase(ctx, dir)
	if err != nil {
		return nil, err
	}
	out, err := m.git(ctx, dir, "-c", "core.quotePath=false",
		"diff", "--cached", "--name-only", "-z", "--no-renames", "--no-relative",
		"--no-ext-diff", "--no-color", "--end-of-options", base)
	if err != nil {
		return nil, err
	}
	var paths []string
	for _, p := range strings.Split(out, "\x00") {
		if p != "" {
			paths = append(paths, p)
		}
	}
	return paths, nil
}

// mergeBase indexe tout le travail de la copie et rend le point de départ
// de la branche sur main.
func (m Manager) mergeBase(ctx context.Context, dir string) (string, error) {
	if _, err := m.git(ctx, dir, "add", "-A"); err != nil {
		return "", err
	}
	base, err := m.git(ctx, dir, "merge-base", "HEAD", m.base())
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(base), nil
}

// Commit enregistre les modifications sur la branche du ticket.
func (m Manager) Commit(ctx context.Context, dir, message string) error {
	if _, err := m.git(ctx, dir, "add", "-A"); err != nil {
		return err
	}
	if out, _ := m.git(ctx, dir, "status", "--porcelain"); strings.TrimSpace(out) == "" {
		return nil // rien de nouveau depuis le dernier commit
	}
	_, err := m.git(ctx, dir, "commit", "-q", "-m", message)
	return err
}

// Discard supprime la copie de travail et la branche d'un ticket
// abandonné.
func (m Manager) Discard(ctx context.Context, id string) error {
	if !safeID.MatchString(id) {
		return fmt.Errorf("workspace: identifiant de ticket refusé : %q", id)
	}
	if _, err := os.Stat(m.Dir(id)); err == nil {
		if _, err := m.git(ctx, m.Repo, "worktree", "remove", "--force", m.Dir(id)); err != nil {
			return err
		}
	}
	if m.branchExists(ctx, branchName(id)) {
		if _, err := m.git(ctx, m.Repo, "branch", "-D", branchName(id)); err != nil {
			return err
		}
	}
	return nil
}

// Snapshot crée une copie de main en lecture, détachée (aucune branche),
// avec les seuls fichiers versionnés — pour qu'un agent explore le code
// sans jamais voir les données locales du dépôt (data/…). release la
// supprime.
func (m Manager) Snapshot(ctx context.Context) (dir string, release func(), err error) {
	dir, err = m.addDetached(ctx, "snapshot-", m.base())
	if err != nil {
		return "", nil, err
	}
	return dir, func() {
		m.git(context.Background(), m.Repo, "worktree", "remove", "--force", dir)
		os.RemoveAll(dir)
	}, nil
}

// addDetached crée sous Root une copie détachée de rev (commande lancée
// dans le dépôt principal, de confiance).
func (m Manager) addDetached(ctx context.Context, prefix, rev string) (string, error) {
	if err := os.MkdirAll(m.Root, 0o700); err != nil {
		return "", fmt.Errorf("workspace: %w", err)
	}
	dir, err := os.MkdirTemp(m.Root, prefix)
	if err != nil {
		return "", fmt.Errorf("workspace: %w", err)
	}
	os.Remove(dir) // git worktree add veut créer le dossier lui-même
	if _, err := m.git(ctx, m.Repo, "worktree", "add", "-q", "--detach", dir, rev); err != nil {
		os.RemoveAll(dir)
		return "", err
	}
	return dir, nil
}

// fullCommitHash : un commit désigné par son empreinte complète (SHA-1 ou
// SHA-256), jamais un nom de branche, une option ni une abréviation.
var fullCommitHash = regexp.MustCompile(`^[0-9a-f]{40}([0-9a-f]{24})?$`)

// Export crée une copie jetable, détachée, des seuls fichiers versionnés
// du commit donné — pour vérifier ou compiler exactement un commit
// contrôlé, jamais une copie que le code d'un ticket a pu réécrire (ticket
// « Sécu deploy-toctou-copie-modifiee-apres-controle »). release la
// supprime sans relancer git dessus : le code testé a pu y écrire.
//
// Export ne rend jamais un arbre qui contient un lien symbolique (ticket
// « Sécu deploy-export-lien-symbolique-hors-commi ») : go build compile un
// lien vers un fichier comme un source ordinaire, et sa cible (cache Go,
// fichier ignoré de la copie…) est hors du commit relu. Le commit est
// refusé d'après git (ls-tree, dépôt principal) avant tout checkout, puis
// l'arbre exporté est contrôlé sur disque.
func (m Manager) Export(ctx context.Context, commit string) (dir string, release func(), err error) {
	if !fullCommitHash.MatchString(commit) {
		return "", nil, fmt.Errorf("workspace: commit refusé : %q", commit)
	}
	links, err := m.commitSymlinks(ctx, commit)
	if err != nil {
		return "", nil, err
	}
	if len(links) > 0 {
		return "", nil, fmt.Errorf("%w : %s", ErrSymlink, strings.Join(links, ", "))
	}
	dir, err = m.addDetached(ctx, "deploy-", commit)
	if err != nil {
		return "", nil, err
	}
	release = m.releaseExport(dir)
	if err := checkNoSymlinks(dir); err != nil {
		release()
		return "", nil, err
	}
	return dir, release, nil
}

// releaseExport supprime un export sans relancer git dedans.
func (m Manager) releaseExport(dir string) func() {
	return func() {
		// Un test a pu rendre des dossiers non inscriptibles.
		filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
			if err == nil && d.IsDir() {
				os.Chmod(p, 0o700)
			}
			return nil
		})
		os.RemoveAll(dir)
		m.git(context.Background(), m.Repo, "worktree", "prune")
	}
}

// ErrSymlink : le commit (ou l'arbre exporté) contient un lien symbolique.
var ErrSymlink = errors.New("workspace: lien symbolique versionné — jamais vérifié ni compilé : il peut faire entrer du code hors du commit contrôlé (ticket « Sécu deploy-export-lien-symbolique-hors-commi »)")

// commitSymlinks : les chemins des liens symboliques (mode 120000) du
// commit, lus par git dans le dépôt principal, dans l'ordre de ls-tree.
// Une entrée illisible est une erreur (refus par défaut).
func (m Manager) commitSymlinks(ctx context.Context, commit string) ([]string, error) {
	args := []string{"-c", "core.quotePath=false", "ls-tree", "-r", "-z", "--full-tree", commit}
	out, err := m.run(m.repoCmd(ctx, args...), args)
	if err != nil {
		return nil, err
	}
	var links []string
	for _, e := range strings.Split(out, "\x00") {
		if e == "" {
			continue
		}
		meta, p, ok := strings.Cut(e, "\t")
		f := strings.Fields(meta)
		if !ok || len(f) == 0 {
			return nil, fmt.Errorf("workspace: sortie de ls-tree illisible : %q", e)
		}
		if f[0] == "120000" {
			links = append(links, p)
		}
	}
	return links, nil
}

// checkNoSymlinks : aucune entrée sous dir n'est un lien symbolique. La
// racine elle-même peut en être un : elle est résolue, pas comptée.
// WalkDir ne suit pas les liens ; une erreur de parcours est un refus.
func checkNoSymlinks(dir string) error {
	root, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return fmt.Errorf("%w (%s : %v)", ErrSymlink, dir, err)
	}
	var links []string
	err = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return fmt.Errorf("%w (%s : %v)", ErrSymlink, dir, err)
		}
		if p == root {
			return nil
		}
		if d.Type()&fs.ModeSymlink != 0 {
			rel, _ := filepath.Rel(root, p)
			links = append(links, filepath.ToSlash(rel))
		}
		return nil
	})
	if err != nil {
		return err
	}
	if len(links) > 0 {
		return fmt.Errorf("%w : %s", ErrSymlink, strings.Join(links, ", "))
	}
	return nil
}

// ErrTampered : le .git d'une copie de travail ne désigne plus le gitdir
// que git worktree add y a écrit. Aucune commande git n'est lancée.
var ErrTampered = errors.New("workspace: le .git de la copie de travail a été modifié — copie refusée, aucune commande git lancée")

// repoAllow : ce que git garde de l'environnement dans le dépôt principal,
// en plus de la base de safecmd — les identifiants du push, rien d'autre
// (ni URI MongoDB, ni GIT_DIR hérité).
var repoAllow = safecmd.Allow{Keys: []string{
	"SSH_AUTH_SOCK", "SSH_AGENT_PID", "GIT_SSH", "GIT_SSH_COMMAND", "GIT_ASKPASS", "SSH_ASKPASS",
	"GH_TOKEN", "GITHUB_TOKEN", "GH_CONFIG_DIR", "DISPLAY", "WSLENV", "WSL_DISTRO_NAME", "WSL_INTEROP",
}}

// gitBaseEnv : auteur explicite (les commits de l'agent sont
// identifiables) et jamais d'invite interactive (l'application n'a pas de
// terminal, une invite bloquerait sans fin).
var gitBaseEnv = []string{
	"GIT_AUTHOR_NAME=Agent Jarvis", "GIT_AUTHOR_EMAIL=agent@jarvis.local",
	"GIT_COMMITTER_NAME=Agent Jarvis", "GIT_COMMITTER_EMAIL=agent@jarvis.local",
	"GIT_TERMINAL_PROMPT=0",
}

// sameDir : a et b désignent le même dossier (liens résolus si possible).
func sameDir(a, b string) bool {
	norm := func(p string) string {
		if abs, err := filepath.Abs(p); err == nil {
			p = abs
		}
		if r, err := filepath.EvalSymlinks(p); err == nil {
			return r
		}
		return filepath.Clean(p)
	}
	return norm(a) == norm(b)
}

// repoCmd : une commande git dans le dépôt principal, de confiance (le bac
// à sable ne peut pas l'écrire) : ses réglages et hooks restent actifs.
func (m Manager) repoCmd(ctx context.Context, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = m.Repo
	cmd.Env = append(safecmd.Env(os.Environ(), &repoAllow), gitBaseEnv...)
	return cmd
}

// commonDir : le dossier git commun du dépôt principal, en absolu.
func (m Manager) commonDir(ctx context.Context) (string, error) {
	out, err := m.run(m.repoCmd(ctx, "rev-parse", "--git-common-dir"), []string{"rev-parse", "--git-common-dir"})
	if err != nil {
		return "", err
	}
	p := strings.TrimSpace(out)
	if !filepath.IsAbs(p) {
		p = filepath.Join(m.Repo, p)
	}
	return filepath.Abs(p)
}

// worktreeGitDir : le gitdir de la copie dir, trouvé côté dépôt principal
// (<commun>/worktrees/*/gitdir), jamais dans le .git de la copie.
func (m Manager) worktreeGitDir(ctx context.Context, dir string) (string, error) {
	common, err := m.commonDir(ctx)
	if err != nil {
		return "", err
	}
	root := filepath.Join(common, "worktrees")
	entries, err := os.ReadDir(root)
	if err != nil && !os.IsNotExist(err) {
		return "", fmt.Errorf("workspace: %w", err)
	}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		b, err := os.ReadFile(filepath.Join(root, e.Name(), "gitdir"))
		if err != nil {
			continue
		}
		p := strings.TrimSpace(string(b))
		if !filepath.IsAbs(p) {
			p = filepath.Join(root, e.Name(), p)
		}
		// Le .git lui-même n'est jamais résolu : il peut être devenu un lien.
		if filepath.Base(p) == ".git" && sameDir(filepath.Dir(p), dir) {
			return filepath.Join(root, e.Name()), nil
		}
	}
	return "", fmt.Errorf("workspace: %s n'est pas une copie de travail de %s", dir, m.Repo)
}

// checkGitFile : <dir>/.git est toujours le fichier ordinaire écrit par
// git worktree add, qui désigne gitdir.
func checkGitFile(dir, gitdir string) error {
	gitFile := filepath.Join(dir, ".git")
	fi, err := os.Lstat(gitFile)
	if err != nil || !fi.Mode().IsRegular() || fi.Size() > 4096 {
		return fmt.Errorf("%w (%s)", ErrTampered, dir)
	}
	b, err := os.ReadFile(gitFile)
	if err != nil {
		return fmt.Errorf("%w (%s)", ErrTampered, dir)
	}
	s, ok := strings.CutPrefix(strings.TrimSpace(string(b)), "gitdir:")
	if !ok {
		return fmt.Errorf("%w (%s)", ErrTampered, dir)
	}
	p := strings.TrimSpace(s)
	if !filepath.IsAbs(p) {
		p = filepath.Join(dir, p)
	}
	got, err1 := filepath.EvalSymlinks(p)
	want, err2 := filepath.EvalSymlinks(gitdir)
	if err1 != nil || err2 != nil || got != want {
		return fmt.Errorf("%w (%s)", ErrTampered, dir)
	}
	return nil
}

// worktreeGitOpts : réglages imposés à git dans une copie de travail. Ni
// fsmonitor ni hooks ; jamais de git enfant lancé dans un sous-module (il
// lirait la configuration du dépôt imbriqué, filtres compris).
var worktreeGitOpts = []string{
	"-c", "core.fsmonitor=false", "-c", "core.hooksPath=/dev/null",
	"-c", "diff.ignoreSubmodules=all", "-c", "submodule.recurse=false",
	"-c", "status.submoduleSummary=false",
}

// checkNoNestedGit : aucun .git (dossier, fichier ou lien) sous la racine
// de la copie. Un dépôt imbriqué deviendrait un sous-module que git
// inspecte en lançant un git enfant qui lit sa configuration (filtre
// clean…), choisie par le code du ticket.
func checkNoNestedGit(dir string) error {
	root := filepath.Join(dir, ".git")
	return filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return fmt.Errorf("%w (%s : %v)", ErrTampered, dir, err)
		}
		if d.Name() != ".git" || p == root {
			return nil
		}
		return fmt.Errorf("%w (dépôt git imbriqué : %s)", ErrTampered, p)
	})
}

// gitCmd construit la commande git lancée dans dir (ticket « Sécu
// sandbox-evasion-gitdir-worktree »). Le .git et le .gitattributes d'une
// copie de travail sont en écriture pour le code du ticket (bac à sable) ;
// le dépôt principal ne l'est pas. Dans une copie, git lance hors du bac à
// sable : son gitdir est donc imposé par Jarvis (GIT_DIR, trouvé côté dépôt
// principal) après contrôle du fichier .git, sans fsmonitor ni hooks, sans
// configuration système ni globale (filtres, pilotes), et avec un
// environnement minimal.
func (m Manager) gitCmd(ctx context.Context, dir string, args ...string) (*exec.Cmd, error) {
	if sameDir(dir, m.Repo) {
		cmd := m.repoCmd(ctx, args...)
		cmd.Dir = dir
		return cmd, nil
	}
	gd, err := m.worktreeGitDir(ctx, dir)
	if err != nil {
		return nil, err
	}
	if err := checkGitFile(dir, gd); err != nil {
		return nil, err
	}
	if err := checkNoNestedGit(dir); err != nil {
		return nil, err
	}
	absDir, err := filepath.Abs(dir)
	if err != nil {
		return nil, fmt.Errorf("workspace: %w", err)
	}
	full := append(slices.Clone(worktreeGitOpts), args...)
	cmd := exec.CommandContext(ctx, "git", full...)
	cmd.Dir = absDir
	env := append(safecmd.Env(os.Environ(), nil), gitBaseEnv...)
	cmd.Env = append(env, "GIT_DIR="+gd, "GIT_WORK_TREE="+absDir,
		"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null")
	return cmd, nil
}

func (m Manager) git(ctx context.Context, dir string, args ...string) (string, error) {
	cmd, err := m.gitCmd(ctx, dir, args...)
	if err != nil {
		return "", err
	}
	return m.run(cmd, args)
}

// run exécute une commande git préparée ; args sert au message d'erreur.
func (m Manager) run(cmd *exec.Cmd, args []string) (string, error) {
	var out, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("workspace: git %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return out.String(), nil
}
