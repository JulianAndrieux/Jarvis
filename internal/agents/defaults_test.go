package agents

import (
	"github.com/JulianAndrieux/Jarvis/internal/collect"
	"slices"
	"strings"
	"testing"

	"github.com/JulianAndrieux/Jarvis/internal/mail"
)

// Les agents du système, chacun avec un prompt par défaut valide (sinon il
// serait refusé à la première modification) et ses outils.
func TestDefaults_ValidAgents(t *testing.T) {
	defs := Defaults(Models{Documents: "qwen3-8b Q5_K_M", Tickets: "qwen3-8b"})
	ids := []string{Classification, Extraction, MailTriage, MailPayment, MarketKeywords, Analysis, Development, Review, Assistant}
	if len(defs) != len(ids) {
		t.Fatalf("defs = %d, want %d", len(defs), len(ids))
	}
	for i, d := range defs {
		if d.ID != ids[i] || d.Name == "" || d.Role == "" || d.Group == "" || d.Model == "" {
			t.Errorf("def %d = %+v", i, d)
		}
		if err := Validate(d, d.DefaultPrompt); err != nil {
			t.Errorf("%s: default prompt invalid: %v", d.ID, err)
		}
	}
	if len(defs[5].Tools) == 0 || len(defs[6].Tools) <= len(defs[5].Tools) {
		t.Errorf("tools: analysis %v, development %v (development adds write tools)", defs[5].Tools, defs[6].Tools)
	}
	if defs[2].Group != "Emails" || defs[2].Model != "qwen3-8b Q5_K_M" {
		t.Errorf("mail triage = %+v, want the documents model", defs[2])
	}
	if len(defs[0].Placeholders) != 1 || len(defs[1].Placeholders) != 1 {
		t.Error("classification and extraction each need their placeholder")
	}
}

// Paiements des emails : un agent de la famille Emails, sur le modèle des
// documents, au prompt par défaut celui du paquet mail.
func TestDefaults_IncludesMailPayment(t *testing.T) {
	for _, d := range Defaults(Models{Documents: "qwen3-8b Q5_K_M", Tickets: "devstral"}) {
		if d.ID != MailPayment {
			continue
		}
		if d.DefaultPrompt != mail.DefaultPaymentPrompt || d.Group != "Emails" || d.Model != "qwen3-8b Q5_K_M" || d.Name == "" {
			t.Errorf("mail payment = %+v", d)
		}
		return
	}
	t.Fatal("no mail payment agent")
}

func TestDefaults_IncludesMarketKeywords(t *testing.T) {
	for _, d := range Defaults(Models{Documents: "qwen3-8b Q5_K_M"}) {
		if d.ID == MarketKeywords {
			if d.DefaultPrompt != collect.DefaultKeywordsPrompt || d.Group != "Marchés" || d.Model != "qwen3-8b Q5_K_M" {
				t.Errorf("market keywords = %+v", d)
			}
			return
		}
	}
	t.Fatal("no market keywords agent")
}

// L'assistant (jalon 55) : consignes modifiables, date obligatoire, et la
// liste de ses outils — sans aucun outil de suppression.
func TestDefaults_IncludesAssistant(t *testing.T) {
	for _, d := range Defaults(Models{Documents: "m", Tickets: "t"}) {
		if d.ID != Assistant {
			continue
		}
		if d.Group != "Assistant" || !strings.Contains(d.Model, "Claude") || len(d.Tools) < 12 {
			t.Errorf("assistant = %+v", d)
		}
		// Au choix de l'utilisateur : Claude ou un modèle local ; seul Claude
		// envoie ce qu'il lit à Anthropic.
		if !strings.Contains(d.Model, "local") || !strings.Contains(d.Role, "seulement avec Claude") {
			t.Errorf("modèle = %q, rôle = %q", d.Model, d.Role)
		}
		// Préférences (ticket « retenir mes préférences ») : l'outil qui les
		// propose, et ce que le code ajoute.
		if !slices.Contains(d.Tools, "propose_preference") || !strings.Contains(d.Appended, "préférences retenues") {
			t.Errorf("préférences : outils %v, ajouté %q", d.Tools, d.Appended)
		}
		if len(d.Placeholders) != 1 || d.Placeholders[0].Name != "date" {
			t.Errorf("repères = %+v", d.Placeholders)
		}
		if err := Validate(d, "Consignes sans la date"); err == nil {
			t.Error("consignes sans {{date}} acceptées")
		}
		for _, tool := range d.Tools {
			// Seule exception : un doublon avéré, toujours soumis à la
			// validation de l'utilisateur (ticket « trier les documents »).
			if strings.Contains(tool, "delete") && tool != "delete_duplicate_document" {
				t.Errorf("outil de suppression : %s", tool)
			}
		}
		return
	}
	t.Fatal("agent assistant absent")
}
