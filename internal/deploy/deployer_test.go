package deploy

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/JulianAndrieux/Jarvis/internal/tickets"
)

type fakeGit struct {
	calls                  []string
	dirty, conflict, noFF  error
	unchanged              bool     // la branche n'apporte rien par rapport à main
	diff                   string   // diff rendu, s'il est donné
	paths                  []string // rendus par ChangedPaths (nil : tirés du diff)
	pathsErr               error
	head                   string
	restoredTo, restoreMsg string
	// Ticket « Sécu deploy-toctou » : vrais dossiers, commit noté, exports.
	root      string // dossiers de la copie et des exports
	commit    string // rendu par Head
	dirtyCopy error  // rendu par WorkClean
	exportErr error
	promoted  string   // commit demandé à Promote
	promoteTo string   // commit où main avance ("" : celui demandé)
	exports   []string // commits exportés
	released  int
}

const moduleX = "module x\n"

func (g *fakeGit) Prepare(ctx context.Context, id string) (string, error) {
	g.calls = append(g.calls, "prepare")
	dir := filepath.Join(g.root, "wt", id)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	return dir, os.WriteFile(filepath.Join(dir, "go.mod"), []byte(moduleX), 0o644)
}
func (g *fakeGit) WorkClean(ctx context.Context, dir string) error { return g.dirtyCopy }
func (g *fakeGit) Head(ctx context.Context, dir string) (string, error) {
	return g.commit, nil
}
func (g *fakeGit) Export(ctx context.Context, commit string) (string, func(), error) {
	g.calls = append(g.calls, "export")
	if g.exportErr != nil {
		return "", nil, g.exportErr
	}
	dir, err := os.MkdirTemp(g.root, "export-")
	if err != nil {
		return "", nil, err
	}
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte(moduleX), 0o644); err != nil {
		return "", nil, err
	}
	g.exports = append(g.exports, commit)
	return dir, func() { os.RemoveAll(dir); g.released++ }, nil
}
func (g *fakeGit) BaseClean(ctx context.Context) error {
	g.calls = append(g.calls, "clean")
	return g.dirty
}
func (g *fakeGit) SyncWithBase(ctx context.Context, dir string) error {
	g.calls = append(g.calls, "sync")
	return g.conflict
}
func (g *fakeGit) Diff(ctx context.Context, dir string) (string, error) {
	if g.unchanged {
		return "", nil
	}
	if g.diff != "" {
		return g.diff, nil
	}
	return "+x", nil
}
func (g *fakeGit) ChangedPaths(ctx context.Context, dir string) ([]string, error) {
	if g.pathsErr != nil {
		return nil, g.pathsErr
	}
	if g.paths != nil {
		return g.paths, nil
	}
	d, _ := g.Diff(ctx, dir)
	return tickets.ChangedFiles(d), nil
}
func (g *fakeGit) BaseHead(ctx context.Context) (string, error) { return g.head, nil }
func (g *fakeGit) Promote(ctx context.Context, id, commit string) (string, error) {
	g.calls = append(g.calls, "promote")
	g.promoted = commit
	if g.noFF != nil {
		return "", g.noFF
	}
	g.head = commit
	if g.promoteTo != "" {
		g.head = g.promoteTo
	}
	return g.head, nil
}
func (g *fakeGit) RestoreBase(ctx context.Context, prev, msg string) (string, error) {
	g.calls = append(g.calls, "restore")
	g.restoredTo, g.restoreMsg = prev, msg
	return "rev456", nil
}

type fakeVerifier struct{ checksOK, testsOK bool }

func (v fakeVerifier) Checks(ctx context.Context, dir string) (string, bool) {
	return "gofmt : ok", v.checksOK
}
func (v fakeVerifier) Tests(ctx context.Context, dir, pkg string) (string, bool) {
	if !v.testsOK {
		return "--- FAIL: TestX", false
	}
	return "ok ./...", true
}

type harness struct {
	d        *Deployer
	git      *fakeGit
	bin      string
	marker   string
	steps    []string
	restarts []string
}

func newHarness(t *testing.T) *harness {
	dir := t.TempDir()
	h := &harness{git: &fakeGit{head: "old000", root: t.TempDir(), commit: strings.Repeat("c", 40)}, bin: filepath.Join(dir, "jarvisapp"), marker: filepath.Join(dir, "deploy.json")}
	os.WriteFile(h.bin, []byte("ancienne"), 0o755)
	h.d = &Deployer{
		Git:        h.git,
		Verifier:   fakeVerifier{checksOK: true, testsOK: true},
		Binary:     h.bin,
		MarkerPath: h.marker,
		Build: func(ctx context.Context, src, out string) (string, error) {
			h.git.calls = append(h.git.calls, "build")
			return "", os.WriteFile(out, []byte("nouvelle"), 0o755)
		},
		Smoke: func(ctx context.Context, binary string) (string, error) {
			h.git.calls = append(h.git.calls, "smoke")
			if b, _ := os.ReadFile(binary); string(b) != "nouvelle" {
				t.Errorf("smoke test run on %q, want the new build", b)
			}
			return "", nil
		},
		Restart: func(binary string) error {
			h.restarts = append(h.restarts, binary)
			return nil
		},
	}
	return h
}

func (h *harness) deploy() error {
	return h.d.Deploy(context.Background(), "t1", func(text, detail string) { h.steps = append(h.steps, text) })
}

func read(path string) string { b, _ := os.ReadFile(path); return string(b) }

func TestDeploy_VerifiesTriesThenPromotesSwapsAndRestarts(t *testing.T) {
	h := newHarness(t)
	if err := h.deploy(); err != nil {
		t.Fatalf("Deploy() = %v", err)
	}
	if got := strings.Join(h.git.calls, ","); got != "clean,prepare,sync,export,export,build,smoke,promote" {
		t.Errorf("order = %s (main must only move after verification, build and smoke test)", got)
	}
	c := h.git.commit
	if h.git.promoted != c {
		t.Errorf("Promote asked for %q, want the checked commit %q", h.git.promoted, c)
	}
	if len(h.git.exports) != 2 || h.git.exports[0] != c || h.git.exports[1] != c {
		t.Errorf("exports = %v, want two exports of %s", h.git.exports, c)
	}
	if h.git.released != 2 {
		t.Errorf("exports released = %d, want 2", h.git.released)
	}
	if read(h.bin) != "nouvelle" || read(h.bin+".prev") != "ancienne" {
		t.Errorf("binaries: current=%q prev=%q", read(h.bin), read(h.bin+".prev"))
	}
	m, ok, _ := ReadMarker(h.marker)
	if !ok || m.TicketID != "t1" || m.Commit != c || m.PrevCommit != "old000" || m.Binary != h.bin || m.PrevBinary != h.bin+".prev" {
		t.Errorf("marker = %+v, %v", m, ok)
	}
	if len(h.restarts) != 1 || h.restarts[0] != h.bin {
		t.Errorf("restarts = %v", h.restarts)
	}
	if len(h.steps) < 5 {
		t.Errorf("steps reported = %v", h.steps)
	}
}

// Tout échec avant l'avance de main laisse main, le binaire et le
// marqueur intacts.
func TestDeploy_FailuresBeforePromotionTouchNothing(t *testing.T) {
	cases := map[string]func(h *harness){
		"dépôt principal non commité": func(h *harness) { h.git.dirty = errors.New("travail non commité (a.go)") },
		"conflit":                     func(h *harness) { h.git.conflict = errors.New("conflit avec main dans a.go") },
		"vérification":                func(h *harness) { h.d.Verifier = fakeVerifier{checksOK: true, testsOK: false} },
		"compilation": func(h *harness) {
			h.d.Build = func(ctx context.Context, src, out string) (string, error) {
				return "undefined: x", errors.New("exit 1")
			}
		},
		"essai à blanc": func(h *harness) {
			h.d.Smoke = func(ctx context.Context, binary string) (string, error) {
				return "panic", errors.New("/documents répond 500")
			}
		},
		"main a avancé":      func(h *harness) { h.git.noFF = errors.New("pas d'avance rapide") },
		"rien à déployer":    func(h *harness) { h.git.unchanged = true },
		"copie non commitée": func(h *harness) { h.git.dirtyCopy = errors.New("non commitées (a.go)") },
		"export impossible":  func(h *harness) { h.git.exportErr = errors.New("worktree add: échec") },
	}
	for name, setup := range cases {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			setup(h)
			if err := h.deploy(); err == nil {
				t.Fatal("Deploy() = nil, want an error")
			}
			if read(h.bin) != "ancienne" {
				t.Errorf("binary replaced: %q", read(h.bin))
			}
			if _, err := os.Stat(h.bin + ".next"); err == nil {
				t.Error("new build left behind")
			}
			if _, ok, _ := ReadMarker(h.marker); ok {
				t.Error("marker written")
			}
			if len(h.restarts) != 0 {
				t.Error("restarted")
			}
		})
	}
}

const moduleDiff = "diff --git a/go.mod b/go.mod\n+++ b/go.mod\n+require example.com/x v1.0.0\n"

// Audit SEC-04 : une branche qui touche go.mod n'est jamais mise en
// service sans validation explicite de l'utilisateur.
func TestDeploy_ModuleChangeRefusedWithoutApproval(t *testing.T) {
	h := newHarness(t)
	h.git.diff = moduleDiff
	err := h.deploy()
	if !errors.Is(err, tickets.ErrModuleChangeNeedsApproval) || !strings.Contains(err.Error(), "go.mod") {
		t.Fatalf("Deploy() = %v, want ErrModuleChangeNeedsApproval naming go.mod", err)
	}
	if got := strings.Join(h.git.calls, ","); got != "clean,prepare,sync" {
		t.Errorf("calls = %s, want to stop before verification", got)
	}
	if read(h.bin) != "ancienne" {
		t.Errorf("binary replaced: %q", read(h.bin))
	}
	if _, ok, _ := ReadMarker(h.marker); ok {
		t.Error("marker written")
	}
	if len(h.restarts) != 0 {
		t.Error("restarted")
	}
}

// Ticket « Sécu sec04-detection-go-mod-prefixes-git » : avec
// diff.noprefix, l'en-tête devient « diff --git go.mod go.mod » ; la
// défense en profondeur lit la liste stable des fichiers, pas ce texte.
func TestDeploy_ModuleChangeRefusedWithoutGitPrefixes(t *testing.T) {
	h := newHarness(t)
	h.git.diff = "diff --git go.mod go.mod\n--- go.mod\n+++ go.mod\n+require example.com/x v1.0.0\n"
	h.git.paths = []string{"go.mod"}
	err := h.deploy()
	if !errors.Is(err, tickets.ErrModuleChangeNeedsApproval) || !strings.Contains(err.Error(), "go.mod") {
		t.Fatalf("Deploy() = %v, want ErrModuleChangeNeedsApproval naming go.mod", err)
	}
	if got := strings.Join(h.git.calls, ","); got != "clean,prepare,sync" {
		t.Errorf("calls = %s, want to stop before verification", got)
	}
	if len(h.restarts) != 0 {
		t.Error("restarted")
	}
}

// Sans liste des fichiers modifiés, refus par défaut.
func TestDeploy_ChangedPathsErrorRefuses(t *testing.T) {
	h := newHarness(t)
	h.git.pathsErr = errors.New("git en panne")
	if err := h.deploy(); err == nil || !strings.Contains(err.Error(), "git en panne") {
		t.Fatalf("Deploy() = %v, want the listing error", err)
	}
	if got := strings.Join(h.git.calls, ","); got != "clean,prepare,sync" {
		t.Errorf("calls = %s, want to stop before verification", got)
	}
}

func TestDeploy_ModuleChangeDeployedWhenApproved(t *testing.T) {
	h := newHarness(t)
	h.git.diff = moduleDiff
	err := h.d.Deploy(tickets.WithModuleChangesApproved(context.Background()), "t1", func(text, detail string) { h.steps = append(h.steps, text) })
	if err != nil {
		t.Fatalf("Deploy() = %v", err)
	}
	if len(h.restarts) != 1 {
		t.Errorf("restarts = %v", h.restarts)
	}
	found := false
	for _, s := range h.steps {
		if strings.Contains(s, "go.mod") && strings.Contains(s, "validée") {
			found = true
		}
	}
	if !found {
		t.Errorf("steps = %v, want the approval reported", h.steps)
	}
}

// Ticket « Sécu sandbox-claude-project-settings-copie » : des réglages de
// Claude Code dans main seraient chargés par chaque session sur un
// instantané — jamais mis en service sans le clic de l'utilisateur.
func TestDeploy_AgentConfigChangeRefusedWithoutApproval(t *testing.T) {
	h := newHarness(t)
	h.git.diff = "diff --git a/.claude/settings.local.json b/.claude/settings.local.json\n+++ b/.claude/settings.local.json\n+{}\n"
	h.git.paths = []string{".claude/settings.local.json"}
	err := h.deploy()
	if !errors.Is(err, tickets.ErrAgentConfigNeedsApproval) || !strings.Contains(err.Error(), ".claude/settings.local.json") {
		t.Fatalf("Deploy() = %v, want ErrAgentConfigNeedsApproval naming the file", err)
	}
	if got := strings.Join(h.git.calls, ","); got != "clean,prepare,sync" {
		t.Errorf("calls = %s, want to stop before verification", got)
	}
	if read(h.bin) != "ancienne" {
		t.Errorf("binary replaced: %q", read(h.bin))
	}
	if len(h.restarts) != 0 {
		t.Error("restarted")
	}
}

func TestDeploy_AgentConfigChangeDeployedWhenApproved(t *testing.T) {
	h := newHarness(t)
	h.git.diff = "diff --git a/.mcp.json b/.mcp.json\n+++ b/.mcp.json\n+{}\n"
	h.git.paths = []string{".mcp.json"}
	err := h.d.Deploy(tickets.WithModuleChangesApproved(context.Background()), "t1", func(text, detail string) { h.steps = append(h.steps, text) })
	if err != nil {
		t.Fatalf("Deploy() = %v", err)
	}
	found := false
	for _, s := range h.steps {
		found = found || (strings.Contains(s, ".mcp.json") && strings.Contains(s, "validée"))
	}
	if !found {
		t.Errorf("steps = %v, want the approval reported", h.steps)
	}
}

// Ticket « Sécu relecture-diff-masque-par-gitattributes » : un
// .gitattributes change ce que montrent les diffs et ce que git extrait —
// jamais mis en service sans le clic de l'utilisateur.
func TestDeploy_GitattributesChangeRefusedWithoutApproval(t *testing.T) {
	h := newHarness(t)
	h.git.diff = "diff --git a/internal/deploy/.gitattributes b/internal/deploy/.gitattributes\n+++ b/internal/deploy/.gitattributes\n@@ -0,0 +1 @@\n+x.go -diff\n"
	h.git.paths = []string{"internal/deploy/.gitattributes"}
	err := h.deploy()
	if !errors.Is(err, tickets.ErrGitAttributesNeedsApproval) || !strings.Contains(err.Error(), "internal/deploy/.gitattributes") {
		t.Fatalf("Deploy() = %v, want ErrGitAttributesNeedsApproval naming the file", err)
	}
	if got := strings.Join(h.git.calls, ","); got != "clean,prepare,sync" {
		t.Errorf("calls = %s, want to stop before verification", got)
	}
	if read(h.bin) != "ancienne" {
		t.Errorf("binary replaced: %q", read(h.bin))
	}
	if len(h.restarts) != 0 {
		t.Error("restarted")
	}
}

func TestDeploy_GitattributesChangeDeployedWhenApproved(t *testing.T) {
	h := newHarness(t)
	h.git.diff = "diff --git a/.gitattributes b/.gitattributes\n+++ b/.gitattributes\n@@ -0,0 +1 @@\n+*.go text\n"
	h.git.paths = []string{".gitattributes"}
	err := h.d.Deploy(tickets.WithModuleChangesApproved(context.Background()), "t1", func(text, detail string) { h.steps = append(h.steps, text) })
	if err != nil {
		t.Fatalf("Deploy() = %v", err)
	}
	found := false
	for _, s := range h.steps {
		found = found || (strings.Contains(s, ".gitattributes") && strings.Contains(s, "validée"))
	}
	if !found {
		t.Errorf("steps = %v, want the approval reported", h.steps)
	}
}

func TestDeploy_VerificationReportInError(t *testing.T) {
	h := newHarness(t)
	h.d.Verifier = fakeVerifier{checksOK: true, testsOK: false}
	if err := h.deploy(); err == nil || !strings.Contains(err.Error(), "FAIL: TestX") {
		t.Errorf("err = %v, want the failing test named", err)
	}
}

// Le redémarrage échoue : tout est remis comme avant, main compris.
func TestDeploy_RestartFailureRollsEverythingBack(t *testing.T) {
	h := newHarness(t)
	h.d.Restart = func(string) error { return errors.New("exec: permission refusée") }
	err := h.deploy()
	if err == nil || !strings.Contains(err.Error(), "permission refusée") {
		t.Fatalf("Deploy() = %v", err)
	}
	if read(h.bin) != "ancienne" {
		t.Errorf("binary = %q, want the old version back", read(h.bin))
	}
	if h.git.restoredTo != "old000" || !strings.Contains(h.git.restoreMsg, "t1") {
		t.Errorf("main restored to %q (%q)", h.git.restoredTo, h.git.restoreMsg)
	}
	if _, ok, _ := ReadMarker(h.marker); ok {
		t.Error("marker left behind")
	}
}

// Vu en réel (ticket "Ajouter commentaire sur document") : la branche,
// une fois main intégré, était identique à main. Le déploiement a fait
// "avancer" main de 2f6a18f à 2f6a18f et affiché « Déployé » alors que
// rien n'avait été livré. Il doit s'arrêter avant toute vérification.
func TestDeploy_NothingToDeployIsRefusedEarly(t *testing.T) {
	h := newHarness(t)
	h.git.unchanged = true
	err := h.deploy()
	if err == nil || !strings.Contains(err.Error(), "rien à déployer") {
		t.Fatalf("Deploy() = %v, want a refusal naming the cause", err)
	}
	if got := strings.Join(h.git.calls, ","); got != "clean,prepare,sync" {
		t.Errorf("calls = %s, want a stop right after syncing with main", got)
	}
}

// tamperVerifier : un test du ticket qui réécrit go.mod dans le dossier
// où il tourne (ticket « Sécu deploy-toctou-copie-modifiee-apres-controle »).
type tamperVerifier struct{ dirs *[]string }

func (v tamperVerifier) Checks(ctx context.Context, dir string) (string, bool) {
	*v.dirs = append(*v.dirs, dir)
	return "ok", true
}
func (v tamperVerifier) Tests(ctx context.Context, dir, pkg string) (string, bool) {
	*v.dirs = append(*v.dirs, dir)
	os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module x\nrequire evil.example/x v1.0.0\ntoolchain go1.99.0\n"), 0o644)
	return "ok", true
}

// La faille : les tests réécrivaient go.mod dans la copie, puis la
// compilation de production lisait cette copie. Le build doit compiler le
// commit contrôlé, jamais ce qu'un test a réécrit.
func TestDeploy_BuildsTheCheckedCommitNotWhatTestsRewrote(t *testing.T) {
	h := newHarness(t)
	var verified []string
	h.d.Verifier = tamperVerifier{dirs: &verified}
	var builtMod, builtFrom string
	build := h.d.Build
	h.d.Build = func(ctx context.Context, src, out string) (string, error) {
		builtMod, builtFrom = read(filepath.Join(src, "go.mod")), src
		return build(ctx, src, out)
	}
	if err := h.deploy(); err != nil {
		t.Fatalf("Deploy() = %v", err)
	}
	if builtMod != moduleX {
		t.Errorf("go.mod compiled = %q, want the checked %q", builtMod, moduleX)
	}
	copyDir := filepath.Join(h.git.root, "wt", "t1")
	if builtFrom == copyDir || (len(verified) > 0 && builtFrom == verified[0]) {
		t.Errorf("built from %q: neither the ticket copy nor the tested dir %v", builtFrom, verified)
	}
	if read(filepath.Join(copyDir, "go.mod")) != moduleX {
		t.Error("the ticket copy was touched by the tests")
	}
	if h.git.promoted != h.git.commit {
		t.Errorf("promoted %q, want %q", h.git.promoted, h.git.commit)
	}
}

// La vérification tourne dans un export jetable, pas dans la copie du
// ticket ; la compilation dans un autre export, neuf.
func TestDeploy_VerifiesInDisposableExport(t *testing.T) {
	h := newHarness(t)
	var verified []string
	h.d.Verifier = tamperVerifier{dirs: &verified}
	var builtFrom string
	build := h.d.Build
	h.d.Build = func(ctx context.Context, src, out string) (string, error) {
		builtFrom = src
		return build(ctx, src, out)
	}
	if err := h.deploy(); err != nil {
		t.Fatalf("Deploy() = %v", err)
	}
	copyDir := filepath.Join(h.git.root, "wt", "t1")
	if len(verified) != 2 || verified[0] != verified[1] || verified[0] == copyDir {
		t.Errorf("verified in %v, want one export, not the copy %s", verified, copyDir)
	}
	if len(verified) > 0 && (builtFrom == verified[0] || builtFrom == copyDir) {
		t.Errorf("built from %q, want a fresh export", builtFrom)
	}
}

func TestDeploy_DirtyCopyRefused(t *testing.T) {
	h := newHarness(t)
	h.git.dirtyCopy = errors.New("non commitées (a.go)")
	if err := h.deploy(); err == nil || !strings.Contains(err.Error(), "a.go") {
		t.Fatalf("Deploy() = %v, want the uncommitted file named", err)
	}
	if got := strings.Join(h.git.calls, ","); got != "clean,prepare,sync" {
		t.Errorf("calls = %s, want a stop before any check", got)
	}
	if read(h.bin) != "ancienne" || len(h.restarts) != 0 {
		t.Error("binary replaced or restarted")
	}
	if _, ok, _ := ReadMarker(h.marker); ok {
		t.Error("marker written")
	}
}

// main doit valoir exactement le commit contrôlé ; sinon, retour arrière,
// binaire en service intact (il n'a pas encore été échangé).
func TestDeploy_PromoteToAnotherCommitIsUndone(t *testing.T) {
	h := newHarness(t)
	h.git.promoteTo = strings.Repeat("d", 40)
	os.WriteFile(h.bin+".prev", []byte("très ancienne"), 0o755)
	err := h.deploy()
	if err == nil || !strings.Contains(err.Error(), "ddddddd") || !strings.Contains(err.Error(), "ccccccc") {
		t.Fatalf("Deploy() = %v, want both commits named", err)
	}
	if h.git.restoredTo != "old000" {
		t.Errorf("main restored to %q, want old000", h.git.restoredTo)
	}
	if read(h.bin) != "ancienne" {
		t.Errorf("binary = %q, want the running version untouched", read(h.bin))
	}
	if _, ok, _ := ReadMarker(h.marker); ok {
		t.Error("marker written")
	}
	if len(h.restarts) != 0 {
		t.Error("restarted")
	}
}
