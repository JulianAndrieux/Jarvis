package main

import (
	"testing"

	"github.com/JulianAndrieux/Jarvis/internal/changes"
)

// Audit SEC-12 : l'archivage et la marque « payé » de l'assistant en mode
// validation s'affichent comme les autres actions à valider.
func TestPendingEntry_Email(t *testing.T) {
	for field, want := range map[string]string{"archived": "à archiver", "paid": "à marquer payé"} {
		e := pendingEntry(changes.Op{ID: "o1", Kind: changes.KindEmail, Target: "m1", Field: field, Action: changes.Set,
			Before: "false", After: "true", Label: "Facture", By: changes.ByAssistant, Ref: "c1/r1", Hold: true}, nil, nil)
		if e.Href != "/emails/m1" || e.What != want || e.ConvHref != "/assistant/c1" || !e.Held || !e.Assistant {
			t.Errorf("%s : entrée = %+v", field, e)
		}
	}
}
