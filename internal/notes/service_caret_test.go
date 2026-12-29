package notes

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/JulianAndrieux/Jarvis/internal/changes"
	"github.com/JulianAndrieux/Jarvis/internal/tenancy"
)

// Archiver retire la note de la page ; désarchiver l'y remet. Les deux
// sont journalisés, champ par champ ; archiver deux fois n'écrit rien.
func TestService_ArchiveAndUnarchiveNote(t *testing.T) {
	svc, j, ctx := journalService(t)
	n, err := svc.NewNote(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	got, err := svc.ArchiveNote(ctx, n.ID)
	if err != nil || !got.Archived || got.ArchivedAt.IsZero() {
		t.Fatalf("ArchiveNote = %+v, %v", got, err)
	}
	active, _ := svc.DB(ctx).ListNotes(ctx, NoteQuery{HideArchived: true})
	if len(active) != 0 {
		t.Errorf("une note archivée est encore parmi les actives : %+v", active)
	}
	before, _ := j.List(ctx, changes.Query{Env: tenancy.Local, Kind: changes.KindNote, Target: n.ID})
	if _, err := svc.ArchiveNote(ctx, n.ID); err != nil {
		t.Fatal(err)
	}
	after, _ := j.List(ctx, changes.Query{Env: tenancy.Local, Kind: changes.KindNote, Target: n.ID})
	if len(after) != len(before) {
		t.Errorf("archiver une note déjà archivée a journalisé %d opérations", len(after)-len(before))
	}
	fields := map[string]bool{}
	for _, o := range after {
		fields[o.Field] = true
	}
	if !fields["archived"] || !fields["archived_at"] {
		t.Errorf("journal = %v, veut archived et archived_at", fields)
	}
	got, err = svc.UnarchiveNote(ctx, n.ID)
	if err != nil || got.Archived || !got.ArchivedAt.IsZero() {
		t.Fatalf("UnarchiveNote = %+v, %v", got, err)
	}
	if _, err := svc.ArchiveNote(ctx, "absente"); err == nil {
		t.Error("ArchiveNote(inconnue) = nil")
	}
}

// Enregistrer le titre et le texte d'une note : une ligne « ^ » crée sa
// tâche (saisie rapide : échéance et priorité), une seule fois.
func TestService_SaveNoteText_CreatesCaretTasks(t *testing.T) {
	s, store, _ := newTestService()
	ctx := context.Background()
	n, _ := s.NewNote(ctx, "")
	n, _, _ = store.GetNote(ctx, n.ID) // la version enregistrée
	saved, err := s.SaveNoteText(ctx, n.ID, n.Version, "  Maison  ", "Intro\n^ Appeler Paul demain !\nx^2")
	if err != nil {
		t.Fatal(err)
	}
	if saved.Title != "Maison" || ActiveText(saved) != "Intro\n^ Appeler Paul demain !\nx^2" {
		t.Errorf("SaveNoteText = %+v", saved)
	}
	tasks, _ := store.ListTasks(ctx, TaskQuery{NoteID: n.ID})
	if len(tasks) != 1 || tasks[0].Title != "Appeler Paul" || tasks[0].Due != "2026-09-24" || tasks[0].Priority != High {
		t.Fatalf("tâches = %+v", tasks)
	}
	cur, _, _ := store.GetNote(ctx, n.ID)
	if len(cur.Blocks) != 1 || len(cur.Blocks[0].CaretTasks) != 1 || cur.Blocks[0].CaretTasks[0].TaskID != tasks[0].ID {
		t.Fatalf("lien de la ligne ^ = %+v", cur.Blocks)
	}

	// Même texte réenregistré : pas de doublon, et rien d'écrit.
	if _, err := s.SaveNoteText(ctx, n.ID, cur.Version, "Maison", ActiveText(cur)); err != nil {
		t.Fatal(err)
	}
	// La tâche cochée, puis la note réenregistrée : rien de nouveau.
	if _, err := s.ToggleTask(ctx, tasks[0].ID); err != nil {
		t.Fatal(err)
	}
	cur, _, _ = store.GetNote(ctx, n.ID)
	if _, err := s.SaveNoteText(ctx, n.ID, cur.Version, "Maison", ActiveText(cur)); err != nil {
		t.Fatal(err)
	}
	if tasks, _ := store.ListTasks(ctx, TaskQuery{NoteID: n.ID}); len(tasks) != 1 {
		t.Fatalf("réenregistrer a recréé des tâches : %+v", tasks)
	}

	// Une ligne de plus : une tâche de plus ; la première ligne retirée :
	// sa tâche reste (jamais de suppression silencieuse), le lien part.
	cur, _, _ = store.GetNote(ctx, n.ID)
	if _, err := s.SaveNoteText(ctx, n.ID, cur.Version, "Maison", "- ^ Payer EDF"); err != nil {
		t.Fatal(err)
	}
	tasks, _ = store.ListTasks(ctx, TaskQuery{NoteID: n.ID})
	// Les deux tâches ont la même date de création (horloge figée) : leur
	// ordre n'est pas garanti, on cherche la nouvelle par son titre (le test
	// échouait une fois sur quelques-unes en comparant tasks[1]).
	if len(tasks) != 2 || (tasks[0].Title != "Payer EDF" && tasks[1].Title != "Payer EDF") {
		t.Fatalf("tâches = %+v", tasks)
	}
	cur, _, _ = store.GetNote(ctx, n.ID)
	if links := cur.Blocks[0].CaretTasks; len(links) != 1 || links[0].Line != "Payer EDF" {
		t.Errorf("liens après retrait de la ligne = %+v", links)
	}
}

// Une version périmée : conflit, rien d'écrit, aucune tâche créée.
func TestService_SaveNoteText_ConflictCreatesNothing(t *testing.T) {
	s, store, _ := newTestService()
	ctx := context.Background()
	n, _ := s.NewNote(ctx, "")
	n, _, _ = store.GetNote(ctx, n.ID) // la version enregistrée
	if _, err := s.SaveNoteText(ctx, n.ID, n.Version, "Premier", "un"); err != nil {
		t.Fatal(err)
	}
	_, err := s.SaveNoteText(ctx, n.ID, n.Version, "Second", "^ Payer EDF")
	var conflict *Conflict
	if !errors.As(err, &conflict) || conflict.Current.Title != "Premier" {
		t.Fatalf("SaveNoteText(version périmée) = %v, veut un *Conflict", err)
	}
	if tasks, _ := store.ListTasks(ctx, TaskQuery{}); len(tasks) != 0 {
		t.Errorf("un conflit a créé des tâches : %+v", tasks)
	}
	if got, _, _ := store.GetNote(ctx, n.ID); got.Title != "Premier" {
		t.Errorf("un conflit a écrit : %q", got.Title)
	}
	if _, err := s.SaveNoteText(ctx, "absente", 1, "x", "y"); err == nil {
		t.Error("SaveNoteText(inconnue) = nil")
	}
}

// Une note à plusieurs boîtes devient une seule boîte, les archivées
// gardées ; un titre vide devient « Sans titre ».
func TestService_SaveNoteText_MergesBoxes(t *testing.T) {
	s, store, _ := newTestService()
	ctx := context.Background()
	n, _ := s.NewNote(ctx, "")
	b2, _ := s.AddBlock(ctx, n.ID, "")
	if _, err := s.SaveBlock(ctx, n.ID, b2.ID, "archivée", "vieux"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ArchiveBlock(ctx, n.ID, b2.ID, ""); err != nil {
		t.Fatal(err)
	}
	s.AddBlock(ctx, n.ID, "")
	cur, _, _ := store.GetNote(ctx, n.ID)
	saved, err := s.SaveNoteText(ctx, n.ID, cur.Version, " ", "tout")
	if err != nil {
		t.Fatal(err)
	}
	if saved.Title != "Sans titre" || len(saved.Blocks) != 2 || saved.Blocks[0].Text != "tout" || !saved.Blocks[1].Archived {
		t.Errorf("SaveNoteText = %+v", saved)
	}
	if !strings.Contains(saved.Body, "archivée") {
		t.Error("le texte d'une boîte archivée doit rester cherchable")
	}
}

// L'assistant écrit par SaveBlock (append_to_note) : même règle.
func TestService_SaveBlock_CreatesCaretTasks(t *testing.T) {
	s, store, _ := newTestService()
	ctx := context.Background()
	n, _ := s.NewNote(ctx, "")
	if _, err := s.SaveBlock(ctx, n.ID, n.Blocks[0].ID, "^ Relancer le notaire", ""); err != nil {
		t.Fatal(err)
	}
	tasks, _ := store.ListTasks(ctx, TaskQuery{NoteID: n.ID})
	if len(tasks) != 1 || tasks[0].Title != "Relancer le notaire" {
		t.Fatalf("tâches = %+v", tasks)
	}
}
