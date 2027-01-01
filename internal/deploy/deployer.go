package deploy

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"

	"github.com/JulianAndrieux/Jarvis/internal/safecmd"
	"github.com/JulianAndrieux/Jarvis/internal/tickets"
)

// Git : opérations git du déploiement — workspace.Manager en production.
type Git interface {
	Prepare(ctx context.Context, id string) (dir string, err error)
	BaseClean(ctx context.Context) error
	SyncWithBase(ctx context.Context, dir string) error
	// Diff : ce que la branche apporte depuis sa base commune avec main.
	Diff(ctx context.Context, dir string) (string, error)
	// ChangedPaths : les fichiers modifiés depuis cette base, au format
	// stable, indépendant de la configuration git (SEC-04).
	ChangedPaths(ctx context.Context, dir string) ([]string, error)
	// WorkClean : la copie n'a rien de non commité (non suivis compris) —
	// seul le commit est déployé.
	WorkClean(ctx context.Context, dir string) error
	// Head : le commit courant de la copie, celui qui est contrôlé.
	Head(ctx context.Context, dir string) (string, error)
	// Export : une copie jetable des seuls fichiers versionnés de commit ;
	// release la supprime.
	Export(ctx context.Context, commit string) (dir string, release func(), err error)
	BaseHead(ctx context.Context) (string, error)
	// Promote avance main jusqu'à commit exactement, si la branche du
	// ticket le vaut toujours, et rend le nouveau commit de main.
	Promote(ctx context.Context, id, commit string) (string, error)
	RestoreBase(ctx context.Context, prev, message string) (string, error)
}

// Verifier : vérification complète — workspace.Checker en production.
type Verifier interface {
	Checks(ctx context.Context, dir string) (string, bool)
	Tests(ctx context.Context, dir, pkg string) (string, bool)
}

// Deployer déploie la branche d'un ticket sur l'application en service.
type Deployer struct {
	Git      Git
	Verifier Verifier
	// Binary : chemin absolu du binaire en service (bin/jarvisapp).
	Binary     string
	MarkerPath string
	// Build compile l'application de src dans out (défaut : GoBuild).
	Build func(ctx context.Context, src, out string) (string, error)
	// Smoke essaie un binaire à blanc (cf. Smoke.Run).
	Smoke func(ctx context.Context, binary string) (string, error)
	// Restart remplace le processus courant par binary (défaut : Exec).
	// Ne revient qu'en cas d'échec.
	Restart func(binary string) error
}

// Deploy mène le déploiement du ticket id. main n'avance qu'une fois la
// branche fusionnée avec main, vérifiée, compilée et essayée à blanc.
// Ce qui est déployé est exactement le commit contrôlé (SEC-04, diff) :
// vérification dans un export jetable de ce commit, compilation dans un
// export neuf, main avancé jusqu'à ce commit précis (ticket « Sécu
// deploy-toctou-copie-modifiee-apres-controle ») ;
// tout échec avant laisse main, le binaire et le marqueur intacts. En cas
// de succès, Restart remplace le processus et Deploy ne revient pas (sauf
// avec un Restart factice). onStep reçoit chaque étape (texte, détail).
func (d Deployer) Deploy(ctx context.Context, id string, onStep func(text, detail string)) error {
	step := func(text, detail string) {
		if onStep != nil {
			onStep(text, detail)
		}
	}
	if err := d.Git.BaseClean(ctx); err != nil {
		return err
	}
	dir, err := d.Git.Prepare(ctx, id)
	if err != nil {
		return err
	}
	if err := d.Git.SyncWithBase(ctx, dir); err != nil {
		return err
	}
	step("Branche à jour avec main", "")

	// Ticket « Sécu deploy-toctou-copie-modifiee-apres-controle » : ce qui
	// est contrôlé, vérifié, compilé et promu est ce commit, et lui seul.
	// Une copie non commitée ne correspondrait pas à ce que main recevrait.
	if err := d.Git.WorkClean(ctx, dir); err != nil {
		return err
	}
	commit, err := d.Git.Head(ctx, dir)
	if err != nil {
		return err
	}

	// Vu en réel : une branche identique à main une fois main intégré
	// "avançait" main sur place et le ticket passait à « Déployé » sans
	// rien livrer.
	changes, err := d.Git.Diff(ctx, dir)
	if err != nil {
		return err
	}
	if strings.TrimSpace(changes) == "" {
		return fmt.Errorf("rien à déployer : une fois main intégré, la branche du ticket n'apporte aucune modification")
	}
	// Ticket « Sécu deploy-export-lien-symbolique-hors-commi » : un lien
	// versionné ferait compiler du code hors du commit contrôlé. Refus,
	// pas une attente : aucun clic ne le lève. Le contrôle qui fait foi
	// reste Export (ls-tree du commit, puis le disque).
	if links := tickets.SymlinkFiles(changes); len(links) > 0 {
		return fmt.Errorf("%w : %s", tickets.ErrSymlinkRefused, strings.Join(links, ", "))
	}
	// Ticket « Sécu deploy-cgo-include-hors-commit » : un préambule cgo
	// ferait compiler du C hors du commit contrôlé. Refus, même validé ;
	// le contrôle qui fait foi reste CGO_ENABLED=0 et checkNoCgo (GoBuild).
	if files := tickets.CgoFiles(changes); len(files) > 0 {
		return fmt.Errorf("%w : %s", tickets.ErrCgoRefused, strings.Join(files, ", "))
	}
	// Audit SEC-04 : une dépendance n'entre jamais dans main sans regard
	// humain. Défense en profondeur : le gestionnaire des tickets retient
	// déjà ces diffs en revue ; seul le clic de l'utilisateur pose la
	// validation dans le contexte.
	// La liste des fichiers au format stable, pas les en-têtes du diff,
	// dont les préfixes dépendent de la configuration git (ticket « Sécu
	// sec04-detection-go-mod-prefixes-git ») ; sans elle, refus.
	paths, err := d.Git.ChangedPaths(ctx, dir)
	if err != nil {
		return fmt.Errorf("liste des fichiers modifiés impossible : %w", err)
	}
	if files := tickets.ModulePaths(paths); len(files) > 0 {
		if !tickets.ModuleChangesApproved(ctx) {
			return fmt.Errorf("%w : la branche modifie %s", tickets.ErrModuleChangeNeedsApproval, strings.Join(files, ", "))
		}
		step("Modification de "+strings.Join(files, ", ")+" validée par l'utilisateur", "")
	}
	// Ticket « Sécu sandbox-claude-project-settings-copie » : des réglages
	// de Claude Code (.claude/, .mcp.json, CLAUDE.local.md) seraient chargés
	// par chaque session sur un instantané de main. Même validation que
	// SEC-04 : le même clic de l'utilisateur, jamais posé par le pilote
	// automatique — pas de second drapeau qu'il pourrait poser.
	if files := tickets.AgentConfigPaths(paths); len(files) > 0 {
		if !tickets.ModuleChangesApproved(ctx) {
			return fmt.Errorf("%w : la branche modifie %s", tickets.ErrAgentConfigNeedsApproval, strings.Join(files, ", "))
		}
		step("Modification de "+strings.Join(files, ", ")+" validée par l'utilisateur", "")
	}
	// Ticket « Sécu relecture-diff-masque-par-gitattributes » : un
	// .gitattributes change ce que montrent les diffs et ce que git
	// extrait — même clic.
	if files := tickets.GitAttributesPaths(paths); len(files) > 0 {
		if !tickets.ModuleChangesApproved(ctx) {
			return fmt.Errorf("%w : la branche modifie %s", tickets.ErrGitAttributesNeedsApproval, strings.Join(files, ", "))
		}
		step("Modification de "+strings.Join(files, ", ")+" validée par l'utilisateur", "")
	}

	// Vérification et tests exécutent le code du ticket, qui peut écrire
	// dans leur dossier : un export jetable du commit, jamais la copie.
	verify := func() error {
		vdir, release, err := d.Git.Export(ctx, commit)
		if err != nil {
			return fmt.Errorf("copie de vérification impossible : %w", err)
		}
		defer release()
		checks, ok := d.Verifier.Checks(ctx, vdir)
		if !ok {
			return fmt.Errorf("vérification en échec après intégration de main :\n%s", checks)
		}
		tests, ok := d.Verifier.Tests(ctx, vdir, "./...")
		if !ok {
			return fmt.Errorf("tests en échec après intégration de main :\n%s", tests)
		}
		step("Vérification complète réussie", checks+"\n"+tests)
		return nil
	}
	if err := verify(); err != nil {
		return err
	}

	next := d.Binary + ".next"
	defer os.Remove(next) // sans effet une fois renommé
	build := d.Build
	if build == nil {
		build = GoBuild
	}
	// La compilation part d'un export neuf, créé après les tests : aucun
	// code du ticket n'a pu y écrire.
	compile := func() error {
		bdir, release, err := d.Git.Export(ctx, commit)
		if err != nil {
			return fmt.Errorf("copie de compilation impossible : %w", err)
		}
		defer release()
		if out, err := build(ctx, bdir, next); err != nil {
			return fmt.Errorf("compilation impossible : %v\n%s", err, out)
		}
		return nil
	}
	if err := compile(); err != nil {
		return err
	}
	step("Nouvelle version compilée ("+short(commit)+")", "")
	if out, err := d.Smoke(ctx, next); err != nil {
		return fmt.Errorf("%v\n%s", err, tail(out, 3000))
	}
	step("Essai à blanc réussi : la nouvelle version démarre et ses pages répondent", "")

	prev, err := d.Git.BaseHead(ctx)
	if err != nil {
		return err
	}
	got, err := d.Git.Promote(ctx, id, commit)
	if err != nil {
		return err
	}
	if got != commit {
		// Le binaire n'a pas encore été échangé : ni restoreBinary (un
		// ancien .prev serait remis à tort), ni redémarrage.
		cause := fmt.Errorf("main a avancé jusqu'à %s au lieu du commit contrôlé %s : déploiement défait", short(got), short(commit))
		if _, err := d.Git.RestoreBase(ctx, prev, fmt.Sprintf("Retour arrière du déploiement du ticket %s\n\n%v", id, cause)); err != nil {
			cause = fmt.Errorf("%v ; retour arrière de main impossible : %v", cause, err)
		}
		RemoveMarker(d.MarkerPath)
		return cause
	}
	step("main avance jusqu'au ticket ("+short(prev)+" → "+short(commit)+")", "")

	// À partir d'ici, main a bougé : tout échec défait ce qui précède.
	undo := func(cause error) error {
		d.restoreBinary()
		if _, err := d.Git.RestoreBase(ctx, prev, fmt.Sprintf("Retour arrière du déploiement du ticket %s\n\n%v", id, cause)); err != nil {
			cause = fmt.Errorf("%v ; retour arrière de main impossible : %v", cause, err)
		}
		RemoveMarker(d.MarkerPath)
		return cause
	}
	prevBinary := d.Binary + ".prev"
	if err := os.Rename(d.Binary, prevBinary); err != nil {
		return undo(fmt.Errorf("sauvegarde de l'ancienne version : %w", err))
	}
	if err := os.Rename(next, d.Binary); err != nil {
		return undo(fmt.Errorf("installation de la nouvelle version : %w", err))
	}
	m := Marker{TicketID: id, Commit: commit, PrevCommit: prev, Binary: d.Binary, PrevBinary: prevBinary, At: time.Now()}
	if err := WriteMarker(d.MarkerPath, m); err != nil {
		return undo(err)
	}
	step("Redémarrage sur la nouvelle version", "")
	restart := d.Restart
	if restart == nil {
		restart = Exec
	}
	if err := restart(d.Binary); err != nil {
		return undo(fmt.Errorf("redémarrage impossible : %w", err))
	}
	return nil
}

// restoreBinary remet l'ancienne version en place (échec après l'échange).
func (d Deployer) restoreBinary() {
	prev := d.Binary + ".prev"
	if _, err := os.Stat(prev); err != nil {
		return
	}
	os.Remove(d.Binary)
	os.Rename(prev, d.Binary)
}

// buildEnvPinned : ce que la compilation de production impose, quoi que
// dise l'hôte ou le go.mod — pas d'autre chaîne Go (toolchain), pas de
// téléchargement ni de réécriture de go.mod/go.sum, pas de git lancé pour
// estampiller la version, pas de cgo : un préambule cgo peut inclure du C
// hors du commit (#include absolu, #cgo CFLAGS/LDFLAGS), et cette
// compilation tourne hors du bac à sable (ticket « Sécu
// deploy-cgo-include-hors-commit » ; le projet n'utilise pas cgo).
var buildEnvPinned = []string{"GOTOOLCHAIN=local", "GOFLAGS=-mod=readonly -buildvcs=false", "GOPROXY=off", "CGO_ENABLED=0"}

// buildEnv : l'environnement de go build — la base de safecmd, les
// réglages Go de l'hôte (caches), ni réglage C (CGO_*, CC, CXX) ni secret
// (MONGO_URI…), puis buildEnvPinned à la place des valeurs de l'hôte
// (ticket « Sécu deploy-toctou »). Les tests tournent déjà sans proxy :
// les modules nécessaires sont dans le cache.
func buildEnv(environ []string) []string {
	var env []string
	for _, kv := range safecmd.Env(environ, &safecmd.Allow{Prefixes: []string{"GO"}}) {
		k, _, _ := strings.Cut(kv, "=")
		if k == "GOTOOLCHAIN" || k == "GOFLAGS" || k == "GOPROXY" ||
			strings.HasPrefix(k, "CGO_") || k == "CC" || k == "CXX" {
			continue
		}
		env = append(env, kv)
	}
	return append(env, buildEnvPinned...)
}

// GoBuild compile cmd/jarvisapp de src dans out, sans secret, sans
// réseau de modules ni changement de chaîne Go (buildEnv), groupe de
// processus tué au délai. Un arbre avec du cgo ou un source non Go est
// refusé avant (checkNoCgo, tickets.ErrCgoRefused) : go build n'est pas
// lancé.
func GoBuild(ctx context.Context, src, out string) (string, error) {
	if err := checkNoCgo(src); err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "go", "build", "-o", out, "./cmd/jarvisapp")
	safecmd.Prepare(cmd)
	cmd.Env = buildEnv(os.Environ())
	cmd.Dir = src
	b, err := cmd.CombinedOutput()
	return string(b), err
}

// Exec remplace le processus courant par binary, mêmes arguments et même
// environnement : même PID, donc le lanceur continue de le surveiller.
func Exec(binary string) error {
	return syscall.Exec(binary, append([]string{binary}, os.Args[1:]...), os.Environ())
}

func short(h string) string {
	if len(h) > 7 {
		return h[:7]
	}
	return h
}

func tail(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return "…" + s[len(s)-n:]
}
