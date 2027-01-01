package projectinfo

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// AuditPath est le document d'audit sécurité et qualité, relatif à la
// racine du module.
const AuditPath = "docs/audit-securite-qualite.md"

// AuditTicket est une ligne du plan de remédiation de l'audit, prête à
// devenir un ticket : la clé « Audit NN » l'identifie d'un démarrage à
// l'autre (d'où la règle de ne jamais renuméroter le plan).
type AuditTicket struct {
	Number     int
	Key        string   // "Audit 01"
	Title      string   // "Audit 01 — Refuser les hôtes inconnus (rebinding DNS) [SEC-01]"
	IDs        []string // constats traités, dans l'ordre du plan
	Wave       string   // "Vague 1 — immédiat"
	Criteria   []string // critères écrits dans le plan
	Need       string   // Markdown : contexte et corps des constats
	Acceptance string   // un critère par ligne
}

var (
	auditItemStart = regexp.MustCompile(`^(\d+)\. `)
	auditItem      = regexp.MustCompile(`^(\d+)\. \*(.+?)\*(.*)$`)
	auditWave      = regexp.MustCompile(`^\*\*(Vague[^*]*)\*\*\s*$`)
	auditID        = regexp.MustCompile(`(SEC|QUA)-\d{2}`)
	auditFinding   = regexp.MustCompile(`(?m)^### ((?:SEC|QUA)-\d{2}) — (.+)$`)
)

// auditFixedCriteria s'ajoutent aux critères de chaque ticket d'audit.
var auditFixedCriteria = []string{
	"Tests écrits d'abord (TDD), suite complète verte (gofmt, vet, go test)",
	"Dans `docs/audit-securite-qualite.md`, chaque constat traité est marqué « (corrigé) » à la fin de son titre `###` et de sa ligne de synthèse, avec une phrase « **Correction** : … » sous sa recommandation ; ne pas retirer sa section (la norme `internal/projectinfo/docs_norm_test.go` compte les constats, et les tickets d'audit suivants les lisent), ni retirer ou renuméroter la ligne du plan de remédiation",
	"`docs/jalons.md` : entrée du ticket (détail) dans « État des jalons » ; CLAUDE.md : une entrée courte dans « État des jalons », et « Décisions et règles en vigueur » mise à jour si une règle change",
}

// ParseAuditPlan lit la section « ## Plan de remédiation » du document
// d'audit et rend un ticket par ligne numérotée, avec le corps des
// constats cités.
func ParseAuditPlan(doc string) ([]AuditTicket, error) {
	plan, ok := auditSection(doc, "## Plan de remédiation")
	if !ok {
		return nil, fmt.Errorf("audit : section « ## Plan de remédiation » introuvable")
	}
	bodies := auditFindings(doc)

	// Lignes des items, suites indentées recollées.
	type raw struct{ text, wave string }
	var items []raw
	wave := ""
	for _, line := range strings.Split(plan, "\n") {
		trimmed := strings.TrimSpace(line)
		switch {
		case auditWave.MatchString(trimmed):
			wave = strings.TrimSpace(auditWave.FindStringSubmatch(trimmed)[1])
		case auditItemStart.MatchString(line):
			items = append(items, raw{text: trimmed, wave: wave})
		case len(items) > 0 && trimmed != "" && strings.HasPrefix(line, "   "):
			items[len(items)-1].text += " " + trimmed
		}
	}
	if len(items) == 0 {
		return nil, fmt.Errorf("audit : aucun point dans le plan de remédiation")
	}

	seen := map[int]bool{}
	var out []AuditTicket
	for _, it := range items {
		m := auditItem.FindStringSubmatch(it.text)
		if m == nil {
			return nil, fmt.Errorf("audit : point illisible : %q", it.text)
		}
		n, _ := strconv.Atoi(m[1])
		if seen[n] {
			return nil, fmt.Errorf("audit : point %d en double", n)
		}
		seen[n] = true
		title := strings.TrimSpace(m[2])
		if title == "" {
			return nil, fmt.Errorf("audit : point %d sans titre", n)
		}
		rest := m[3]
		// Précision entre le titre et le tiret : « (scripts inline sortis) ».
		if i := strings.Index(rest, " — "); i >= 0 {
			if extra := strings.TrimSpace(rest[:i]); extra != "" {
				title += " " + extra
			}
			rest = rest[i:]
		}
		var criteria []string
		if i := strings.Index(rest, "Critères :"); i >= 0 {
			c := strings.TrimSuffix(strings.TrimSpace(rest[i+len("Critères :"):]), ".")
			rest = rest[:i]
			for _, part := range strings.Split(c, " ; ") {
				if part = strings.TrimSpace(part); part != "" {
					criteria = append(criteria, part)
				}
			}
		}
		var ids []string
		for _, id := range auditID.FindAllString(rest, -1) {
			if !contains(ids, id) {
				ids = append(ids, id)
			}
		}
		t := AuditTicket{Number: n, Key: fmt.Sprintf("Audit %02d", n), IDs: ids, Wave: it.wave, Criteria: criteria}
		t.Title = t.Key + " — " + title
		if len(ids) > 0 {
			t.Title += " [" + strings.Join(ids, ", ") + "]"
		}
		t.Need = auditNeed(t, bodies)
		t.Acceptance = strings.Join(append(append([]string{}, criteria...), auditFixedCriteria...), "\n")
		out = append(out, t)
	}
	return out, nil
}

func auditNeed(t AuditTicket, bodies map[string]string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Ticket issu de l'audit sécurité et qualité (`%s`, plan de remédiation, point %d", AuditPath, t.Number)
	if t.Wave != "" {
		b.WriteString(", " + t.Wave)
	}
	b.WriteString(").")
	if len(t.IDs) > 0 {
		b.WriteString(" Constats traités : " + strings.Join(t.IDs, ", ") + ".")
	}
	b.WriteString("\n")
	for _, id := range t.IDs {
		if body, ok := bodies[id]; ok {
			b.WriteString("\n" + body + "\n")
		} else {
			fmt.Fprintf(&b, "\n%s : section retirée du document depuis l'audit (sans doute traitée en partie par un autre point du plan). Ce point du plan reste à faire : pars de son titre et de ses critères, et vérifie dans le code ce qui manque encore.\n", id)
		}
	}
	b.WriteString("\nLis le document entier pour le contexte ; ne corrige que ces constats.")
	return b.String()
}

// auditSection : le texte qui suit le titre heading, jusqu'au titre « ## »
// suivant.
func auditSection(doc, heading string) (string, bool) {
	lines := strings.Split(doc, "\n")
	for i, l := range lines {
		if strings.TrimSpace(l) != heading {
			continue
		}
		end := len(lines)
		for j := i + 1; j < len(lines); j++ {
			if strings.HasPrefix(lines[j], "## ") {
				end = j
				break
			}
		}
		return strings.Join(lines[i+1:end], "\n"), true
	}
	return "", false
}

// auditFindings : chaque constat « ### ID — titre », titre et corps
// compris, jusqu'au titre suivant.
func auditFindings(doc string) map[string]string {
	out := map[string]string{}
	locs := auditFinding.FindAllStringSubmatchIndex(doc, -1)
	for _, loc := range locs {
		id := doc[loc[2]:loc[3]]
		rest := doc[loc[1]:]
		end := len(rest)
		for _, sep := range []string{"\n### ", "\n## "} {
			if i := strings.Index(rest, sep); i >= 0 && i < end {
				end = i
			}
		}
		out[id] = strings.TrimSpace(doc[loc[0]:loc[1]] + rest[:end])
	}
	return out
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}
