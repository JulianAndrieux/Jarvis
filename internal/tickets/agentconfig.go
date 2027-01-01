package tickets

import (
	"errors"
	"path"
	"strings"
)

// Réglages de Claude Code (ticket « Sécu sandbox-claude-project-settings-
// copie ») : un dossier .claude (settings*.json, agents, commandes…), un
// .mcp.json ou un CLAUDE.local.md, à n'importe quel niveau — Claude Code
// remonte les dossiers parents. Dans main, ils seraient chargés par chaque
// session sur un instantané (analyse, agent sécurité) : env vers un autre
// serveur, apiKeyHelper (commande shell avec réseau), permissions élargies.
const agentConfigDir = ".claude"

var agentConfigExact = map[string]bool{".mcp.json": true, "CLAUDE.local.md": true}

// ErrAgentConfigNeedsApproval : le déployeur refuse une branche qui
// modifie des réglages de Claude Code sans validation de l'utilisateur.
var ErrAgentConfigNeedsApproval = errors.New("réglages de Claude Code (.claude/, .mcp.json) : jamais mis en service sans ta validation — ticket « Sécu sandbox-claude-project-settings-copie »")

// IsAgentConfigPath : le chemin est (ou est sous) un réglage de Claude Code.
func IsAgentConfigPath(p string) bool {
	if p == "" {
		return false
	}
	if agentConfigExact[path.Base(p)] {
		return true
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == agentConfigDir {
			return true
		}
	}
	return false
}

// AgentConfigPaths : les réglages de Claude Code d'une liste de chemins,
// sans doublon, dans l'ordre reçu (Workspace.ChangedPaths, comme
// ModulePaths).
func AgentConfigPaths(paths []string) []string {
	var out []string
	seen := map[string]bool{}
	for _, p := range paths {
		if IsAgentConfigPath(p) && !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	return out
}

// HeldPaths : les chemins qui retiennent un diff pour le clic de
// l'utilisateur — fichiers de module (SEC-04), réglages de Claude Code et
// attributs git (.gitattributes).
func HeldPaths(paths []string) []string {
	var out []string
	seen := map[string]bool{}
	for _, p := range paths {
		if (moduleFileNames[path.Base(p)] || IsAgentConfigPath(p) || IsGitAttributesPath(p)) && !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	return out
}
