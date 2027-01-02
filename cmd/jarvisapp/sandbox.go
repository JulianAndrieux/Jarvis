package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/JulianAndrieux/Jarvis/internal/deploy"
	"github.com/JulianAndrieux/Jarvis/internal/safecmd"
	"github.com/JulianAndrieux/Jarvis/internal/sandbox"
)

// sandboxFlags : les options du bac à sable (audit SEC-17, SEC-13).
type sandboxFlags struct {
	Mode    string // auto, on, off
	Bwrap   string
	Hide    string // chemins masqués en plus, séparés par des virgules
	GoCache string // "" : ~/.cache/jarvis-sandbox/go-build
	Mongod  string // binaire des bases jetables des instances de contrôle
}

// sandboxSetup : le bac à sable retenu au démarrage (SB nil : aucun).
type sandboxSetup struct {
	SB      *sandbox.Sandbox
	GoCache string // cache Go dédié au code des tickets ("" sans bac à sable)
	Mongod  string // --check-mongod (avec ou sans bac à sable)
	Message string // à journaliser
}

// setupSandbox choisit le bac à sable (sandbox.Detect) et prépare son cache
// Go. Erreur seulement en mode on sans bac à sable utilisable.
func setupSandbox(ctx context.Context, f sandboxFlags, home string) (sandboxSetup, error) {
	sb, msg, err := sandbox.Detect(ctx, f.Mode, f.Bwrap)
	if err != nil {
		return sandboxSetup{}, err
	}
	s := sandboxSetup{SB: sb, Mongod: f.Mongod, Message: msg}
	if sb == nil {
		return s, nil
	}
	var refused []string
	for _, h := range strings.Split(f.Hide, ",") {
		h = strings.TrimSpace(h)
		switch {
		case h == "":
		case filepath.IsAbs(h):
			sb.Hide = append(sb.Hide, filepath.Clean(h))
		default:
			refused = append(refused, h)
		}
	}
	if len(refused) > 0 {
		s.Message += fmt.Sprintf(" ; --sandbox-hide : chemins relatifs ignorés (%s)", strings.Join(refused, ", "))
	}
	s.GoCache = f.GoCache
	if s.GoCache == "" {
		s.GoCache = filepath.Join(home, ".cache", "jarvis-sandbox", "go-build")
	}
	if err := os.MkdirAll(s.GoCache, 0o700); err != nil {
		return sandboxSetup{}, fmt.Errorf("bac à sable : cache Go : %w", err)
	}
	os.Chmod(s.GoCache, 0o700)
	s.Message += " — vérification et conversions sans réseau, ~/.jarvis masqué ; cache Go des tickets : " + s.GoCache
	return s, nil
}

// checkEnvKeys : les variables Go qu'une instance de contrôle garde en
// plus de la base de safecmd (elle analyse le code du module au
// démarrage).
var checkEnvKeys = []string{"GOPATH", "GOMODCACHE", "GOROOT", "GOTOOLCHAIN", "GOFLAGS", "GOPROXY", "GONOSUMDB", "GONOSUMCHECK", "GOPRIVATE", "GOENV"}

// checkEnv : l'environnement d'une instance de contrôle — une liste
// blanche (safecmd.Env), jamais MONGO_* ni aucun autre secret du processus
// en service (Sécu relecture-visuelle-env-hote-code-non-rel) ; le cache Go
// dédié s'il y a un bac à sable, sinon celui de l'hôte.
func (s sandboxSetup) checkEnv() []string {
	env := safecmd.Env(os.Environ(), &safecmd.Allow{Keys: checkEnvKeys})
	if s.GoCache != "" {
		return append(env, "GOCACHE="+s.GoCache)
	}
	if v, ok := os.LookupEnv("GOCACHE"); ok {
		env = append(env, "GOCACHE="+v)
	}
	return env
}

// writable : ce qu'une instance de contrôle peut écrire hors de /tmp — le
// cache Go dédié, puis extra (le dossier des sockets de son site).
func (s sandboxSetup) writable(extra ...string) []string {
	var out []string
	if s.GoCache != "" {
		out = append(out, s.GoCache)
	}
	for _, e := range extra {
		if e != "" {
			out = append(out, e)
		}
	}
	return out
}

// isolatedCommand : la commande d'une instance de contrôle de la relecture
// visuelle, dans le bac à sable s'il y en a un (deploy.IsolatedPolicy, sans
// réseau), siteDir (ses sockets) en écriture.
func isolatedCommand(s sandboxSetup, binary string, args []string, siteDir string) (*exec.Cmd, error) {
	cmd := exec.Command(binary, args...)
	cmd.Env = s.checkEnv()
	if err := s.SB.Wrap(cmd, deploy.IsolatedPolicy(binary, s.writable(siteDir))); err != nil {
		return nil, fmt.Errorf("bac à sable : %w", err)
	}
	return cmd, nil
}
