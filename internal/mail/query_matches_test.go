package mail

import "testing"

// Query.Matches : le prédicat de la fake, exporté pour filtrer en mémoire
// (recherche de l'assistant limitée à un projet). Le contrat Fake/Mongo
// garantit qu'il reste d'accord avec le filtre Mongo.
func TestQuery_Matches(t *testing.T) {
	m := Mail{
		Subject: "Facture Toiture", From: Address{Name: "Paul Artisan", Email: "paul@example.org"},
		Text:   "Merci de régler avant le 30.",
		Triage: Triage{Category: Action, Summary: "Devis à valider", Reply: true, Version: TriageVersion},
	}
	paid := m
	paid.Payment = Payment{ToPay: true}
	paid.Paid = true
	toPay := m
	toPay.Payment = Payment{ToPay: true}
	archived := m
	archived.Archived = true

	cases := []struct {
		name string
		q    Query
		m    Mail
		want bool
	}{
		{"vide", Query{}, m, true},
		{"objet sans casse", Query{Search: "toiture"}, m, true},
		{"expéditeur", Query{Search: "ARTISAN"}, m, true},
		{"adresse", Query{Search: "paul@"}, m, true},
		{"texte", Query{Search: "régler"}, m, true},
		{"résumé", Query{Search: "à valider"}, m, true},
		{"absent", Query{Search: "piscine"}, m, false},
		{"réponse attendue", Query{Reply: true}, m, true},
		{"catégorie", Query{Category: Newsletter}, m, false},
		{"à payer", Query{ToPay: true}, toPay, true},
		{"payé exclu", Query{ToPay: true}, paid, false},
		{"rien à payer", Query{ToPay: true}, m, false},
		{"archivé masqué par défaut", Query{}, archived, false},
		{"seulement les archivés", Query{Archive: ArchiveOnly}, archived, true},
		{"seulement les archivés : non archivé exclu", Query{Archive: ArchiveOnly}, m, false},
	}
	for _, c := range cases {
		if got := c.q.Matches(c.m); got != c.want {
			t.Errorf("%s : Matches = %v, veut %v", c.name, got, c.want)
		}
	}
}
