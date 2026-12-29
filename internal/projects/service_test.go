package projects

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/JulianAndrieux/Jarvis/internal/changes"
	"github.com/JulianAndrieux/Jarvis/internal/tenancy"
)

func journalService(t *testing.T) (*Service, *changes.FakeJournal, context.Context) {
	t.Helper()
	j := changes.NewFakeJournal()
	svc := &Service{
		Store:   NewFakeStore(),
		Now:     func() time.Time { return t0 },
		Changes: &changes.Recorder{Journal: j, Now: func() time.Time { return t0 }},
	}
	ctx := tenancy.WithScope(context.Background(), tenancy.Scope{Env: tenancy.Local, User: "u-1", Session: "s-1", Role: tenancy.RoleMember})
	return svc, j, ctx
}

func opsOf(t *testing.T, j *changes.FakeJournal, ctx context.Context, kind changes.Kind) []changes.Op {
	t.Helper()
	ops, err := j.List(ctx, changes.Query{Env: tenancy.Local, Kind: kind})
	if err != nil {
		t.Fatal(err)
	}
	return ops
}

func findOp(ops []changes.Op, a changes.Action) changes.Op {
	for _, o := range ops {
		if o.Action == a {
			return o
		}
	}
	return changes.Op{}
}

func TestService_CreateValidatesAndRecords(t *testing.T) {
	svc, j, ctx := journalService(t)
	if _, err := svc.Create(ctx, "   ", "", ""); !errors.Is(err, ErrInvalidName) {
		t.Errorf("nom vide : %v", err)
	}
	if _, err := svc.Create(ctx, strings.Repeat("a", MaxName+1), "", ""); !errors.Is(err, ErrTooLong) {
		t.Errorf("nom trop long : %v", err)
	}
	if _, err := svc.Create(ctx, "x", strings.Repeat("é", MaxDescription+1), ""); !errors.Is(err, ErrTooLong) {
		t.Errorf("description trop longue : %v", err)
	}
	if _, err := svc.Create(ctx, "x", "", strings.Repeat("é", MaxInstructions+1)); !errors.Is(err, ErrTooLong) {
		t.Errorf("consignes trop longues : %v", err)
	}
	p, err := svc.Create(ctx, "  Maison  ", " Travaux ", "Cite l'artisan.")
	if err != nil {
		t.Fatal(err)
	}
	if p.ID == "" || p.Name != "Maison" || p.Description != "Travaux" || p.Instructions != "Cite l'artisan." || p.CreatedBy != "u-1" || !p.CreatedAt.Equal(t0) {
		t.Errorf("projet = %+v", p)
	}
	if got, ok, _ := svc.Get(ctx, p.ID); !ok || got.Name != "Maison" {
		t.Errorf("Get = %+v, %v", got, ok)
	}
	ops := opsOf(t, j, ctx, changes.KindProject)
	if len(ops) != 1 || ops[0].Action != changes.Create || ops[0].Target != p.ID || ops[0].Label != "Maison" {
		t.Errorf("journal = %+v", ops)
	}
}

func TestService_SaveRecordsOnlyChangedFields(t *testing.T) {
	svc, j, ctx := journalService(t)
	p, _ := svc.Create(ctx, "Maison", "Travaux", "")
	if _, err := svc.Save(ctx, p.ID, "Maison", "Travaux", ""); err != nil {
		t.Fatal(err)
	}
	if n := len(opsOf(t, j, ctx, changes.KindProject)); n != 1 {
		t.Errorf("rien n'a changé, mais %d opérations", n)
	}
	got, err := svc.Save(ctx, p.ID, "Maison", "Travaux 2027", "Toujours l'artisan.")
	if err != nil {
		t.Fatal(err)
	}
	if got.Description != "Travaux 2027" || got.Instructions != "Toujours l'artisan." {
		t.Errorf("Save = %+v", got)
	}
	fields := map[string]changes.Op{}
	for _, o := range opsOf(t, j, ctx, changes.KindProject) {
		if o.Action == changes.Set {
			fields[o.Field] = o
		}
	}
	if len(fields) != 2 || fields["description"].Before != `"Travaux"` || fields["description"].After != `"Travaux 2027"` || fields["instructions"].After != `"Toujours l'artisan."` {
		t.Errorf("opérations = %+v", fields)
	}
	if _, err := svc.Save(ctx, "absent", "x", "", ""); !errors.Is(err, ErrNotFound) {
		t.Errorf("Save(absent) = %v", err)
	}
	if _, err := svc.Save(ctx, p.ID, "", "", ""); !errors.Is(err, ErrInvalidName) {
		t.Errorf("Save(nom vide) = %v", err)
	}
}

func TestService_AttachDetachAndProjectsOf(t *testing.T) {
	svc, j, ctx := journalService(t)
	p, _ := svc.Create(ctx, "Maison", "", "")
	q, _ := svc.Create(ctx, "Assurances", "", "")
	if err := svc.Attach(ctx, p.ID, "document", "d1", "x"); !errors.Is(err, ErrInvalidKind) {
		t.Errorf("genre inconnu : %v", err)
	}
	if err := svc.Attach(ctx, p.ID, KindNote, "  ", "x"); err == nil {
		t.Error("cible vide acceptée")
	}
	if err := svc.Attach(ctx, "absent", KindNote, "n1", "x"); !errors.Is(err, ErrNotFound) {
		t.Errorf("projet absent : %v", err)
	}
	if err := svc.Attach(ctx, p.ID, KindNote, "n1", "Ma note"); err != nil {
		t.Fatal(err)
	}
	if err := svc.Attach(ctx, q.ID, KindNote, "n1", "Ma note"); err != nil {
		t.Fatal(err)
	}
	if err := svc.Attach(ctx, p.ID, KindNote, "n1", "Ma note"); !errors.Is(err, ErrLinkExists) {
		t.Errorf("doublon : %v", err)
	}
	links, _ := svc.Links(ctx, p.ID)
	if len(links) != 1 || links[0].Label != "Ma note" || links[0].CreatedBy != "u-1" {
		t.Errorf("Links = %+v", links)
	}
	of, err := svc.ProjectsOf(ctx, KindNote, "n1")
	if err != nil || len(of) != 2 || of[0].Name != "Assurances" || of[1].Name != "Maison" {
		t.Errorf("ProjectsOf = %+v, %v", of, err)
	}
	ops := opsOf(t, j, ctx, changes.KindProjectLink)
	if len(ops) != 2 || ops[0].Action != changes.Create || !strings.Contains(ops[0].Label, "Ma note") {
		t.Errorf("journal des rattachements = %+v", ops)
	}

	if err := svc.Detach(ctx, p.ID, KindNote, "n1"); err != nil {
		t.Fatal(err)
	}
	if err := svc.Detach(ctx, p.ID, KindNote, "n1"); !errors.Is(err, ErrNotFound) {
		t.Errorf("Detach(absent) = %v", err)
	}
	ops = opsOf(t, j, ctx, changes.KindProjectLink)
	if d := findOp(ops, changes.Delete); d.Target != LinkID(p.ID, KindNote, "n1") {
		t.Errorf("détachement journalisé = %+v", ops)
	}
}

func TestService_DeleteRemovesLinks(t *testing.T) {
	svc, j, ctx := journalService(t)
	p, _ := svc.Create(ctx, "Maison", "", "")
	_ = svc.Attach(ctx, p.ID, KindTask, "t1", "Appeler")
	if err := svc.Delete(ctx, p.ID); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := svc.Get(ctx, p.ID); ok {
		t.Error("projet toujours là")
	}
	if of, _ := svc.ProjectsOf(ctx, KindTask, "t1"); len(of) != 0 {
		t.Errorf("rattachement toujours là : %+v", of)
	}
	if err := svc.Delete(ctx, p.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("Delete(absent) = %v", err)
	}
	ops := opsOf(t, j, ctx, changes.KindProject)
	if d := findOp(ops, changes.Delete); d.Target != p.ID || d.Label != "Maison" {
		t.Errorf("suppression journalisée = %+v", ops)
	}
}

// Sans session (travail de fond), rien n'est journalisé.
func TestService_NoJournalWithoutSession(t *testing.T) {
	svc, j, _ := journalService(t)
	ctx := tenancy.WithScope(context.Background(), tenancy.System(tenancy.Local))
	p, err := svc.Create(ctx, "Maison", "", "")
	if err != nil {
		t.Fatal(err)
	}
	_ = svc.Attach(ctx, p.ID, KindNote, "n1", "x")
	all, _ := j.List(ctx, changes.Query{Env: tenancy.Local})
	if len(all) != 0 {
		t.Errorf("journal = %+v", all)
	}
}

// Le service écrit dans l'environnement de la portée.
func TestService_ScopedByEnvironment(t *testing.T) {
	svc := &Service{Store: NewFakeStore()}
	a := tenancy.WithScope(context.Background(), envScope("A"))
	b := tenancy.WithScope(context.Background(), envScope("B"))
	p, _ := svc.Create(a, "Maison", "", "")
	if _, ok, _ := svc.Get(b, p.ID); ok {
		t.Error("B voit le projet de A")
	}
	if err := svc.Attach(b, p.ID, KindNote, "n1", "x"); !errors.Is(err, ErrNotFound) {
		t.Errorf("B rattache au projet de A : %v", err)
	}
}
