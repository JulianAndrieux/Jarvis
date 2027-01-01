package agent

import "strings"

// ProjectBrief extrait de CLAUDE.md le contexte utile à l'agent : tout
// ce qui précède "## État des jalons" (contexte, contraintes,
// architecture), borné à maxChars. L'historique des jalons vit dans
// docs/jalons.md (ticket Audit 18) ; la coupe retire désormais l'état des
// jalons court et les décisions qui le suivent, comme avant.
func ProjectBrief(claudeMD string, maxChars int) string {
	if i := strings.Index(claudeMD, "\n## État des jalons"); i >= 0 {
		claudeMD = claudeMD[:i]
	}
	claudeMD = strings.TrimSpace(claudeMD)
	if maxChars > 0 && len(claudeMD) > maxChars {
		claudeMD = truncate(claudeMD, maxChars)
	}
	return claudeMD
}
