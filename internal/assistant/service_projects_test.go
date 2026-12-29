package assistant

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/JulianAndrieux/Jarvis/internal/notes"
	"github.com/JulianAndrieux/Jarvis/internal/projects"
	"github.com/JulianAndrieux/Jarvis/internal/tenancy"
)

// projectService : un assistant avec des projets, et un projet « Maison »
// qui regroupe la note n1 (pas n2).
func projectService(t *testing.T, runner Runner) (*Service, projects.Project, context.Context) {
	t.Helper()
	svc, ns := newService(runner)
	svc.Projects = &projects.Service{Store: projects.NewFakeStore(), Now: func() time.Time { return testNow }}
	ctx := tenancy.WithScope(context.Background(), tenancy.LocalScope())
	p, err := svc.Projects.Create(ctx, "Maison", "Travaux de la toiture", "Réponds toujours avec le nom de l'artisan.")
	if err != nil {
		t.Fatal(err)
	}
	db := ns.DB(ctx)
	for _, n := range []notes.Note{
		{ID: "n1", Title: "Couvreur", Body: "Artisan : Dubois.", CreatedAt: testNow, UpdatedAt: testNow},
		{ID: "n2", Title: "Voiture", Body: "Vidange.", CreatedAt: testNow, UpdatedAt: testNow},
	} {
		if err := db.CreateNote(ctx, n); err != nil {
			t.Fatal(err)
		}
	}
	if err := svc.Projects.Attach(ctx, p.ID, projects.KindNote, "n1", "Couvreur"); err != nil {
		t.Fatal(err)
	}
	return svc, p, ctx
}

func TestStartInProject_ConsignesDuProjetDansLePrompt(t *testing.T) {
	runner := &fakeRunner{script: func(ctx context.Context, req Request) (Reply, error) { return Reply{Text: "ok"}, nil }}
	svc, p, ctx := projectService(t, runner)
	conv, err := svc.StartInProject(ctx, p.ID, "Qui refait la toiture ?")
	if err != nil {
		t.Fatal(err)
	}
	svc.Wait()
	if conv.ProjectID != p.ID {
		t.Errorf("conversation : projet = %q", conv.ProjectID)
	}
	sys := runner.last().System
	for _, want := range []string{"Maison", "Travaux de la toiture", "Réponds toujours avec le nom de l'artisan.", "everywhere", "1 note"} {
		if !strings.Contains(sys, want) {
			t.Errorf("consignes sans %q :\n%s", want, sys)
		}
	}
	got, _, _ := svc.Get(ctx, conv.ID)
	if got.ProjectID != p.ID || !strings.Contains(got.Messages[1].System, "Réponds toujours avec le nom de l'artisan.") {
		t.Errorf("enregistré : projet %q, consignes %.80q", got.ProjectID, got.Messages[1].System)
	}
}

func TestStart_SansProjet_ConsignesInchangees(t *testing.T) {
	runner := &fakeRunner{script: func(ctx context.Context, req Request) (Reply, error) { return Reply{Text: "ok"}, nil }}
	svc, _, ctx := projectService(t, runner)
	if _, err := svc.Start(ctx, "bonjour"); err != nil {
		t.Fatal(err)
	}
	svc.Wait()
	if sys := runner.last().System; strings.Contains(sys, "Projet de cette conversation") || strings.Contains(sys, "Maison") {
		t.Errorf("section Projet sans projet :\n%s", sys)
	}
}

func TestStartInProject_ProjetInconnuOuDunAutreEnvironnement(t *testing.T) {
	runner := &fakeRunner{script: func(ctx context.Context, req Request) (Reply, error) { return Reply{Text: "ok"}, nil }}
	svc, p, ctx := projectService(t, runner)
	if _, err := svc.StartInProject(ctx, "absent", "bonjour"); !errors.Is(err, projects.ErrNotFound) {
		t.Errorf("projet inconnu : %v", err)
	}
	other := tenancy.WithScope(context.Background(), tenancy.Scope{Env: "ailleurs", User: tenancy.LocalUser, Session: "s", Role: tenancy.RoleMember})
	if _, err := svc.StartInProject(other, p.ID, "bonjour"); !errors.Is(err, projects.ErrNotFound) {
		t.Errorf("projet d'un autre environnement : %v", err)
	}
	for _, c := range []context.Context{ctx, other} {
		if list, _ := svc.List(c); len(list) != 0 {
			t.Errorf("conversation créée malgré le refus : %+v", list)
		}
	}
	noProjects, _ := newService(runner)
	if _, err := noProjects.StartInProject(ctx, p.ID, "bonjour"); err == nil {
		t.Error("projet accepté sans service de projets")
	}
}

// Les outils de la réponse sont limités au projet ; un projet supprimé
// depuis lève la limite, et la réponse le dit au modèle.
func TestStartInProject_OutilsLimitesPuisProjetSupprime(t *testing.T) {
	var found []string
	runner := &fakeRunner{script: func(ctx context.Context, req Request) (Reply, error) {
		out, err := callTool(ctx, req, "search_notes", `{}`)
		if err != nil {
			return Reply{}, err
		}
		found = append(found, out)
		return Reply{Text: "ok"}, nil
	}}
	svc, p, ctx := projectService(t, runner)
	conv, err := svc.StartInProject(ctx, p.ID, "mes notes ?")
	if err != nil {
		t.Fatal(err)
	}
	svc.Wait()
	if len(found) != 1 || !strings.Contains(found[0], "n1") || strings.Contains(found[0], "n2") {
		t.Fatalf("recherche dans le projet = %v", found)
	}
	if err := svc.Projects.Delete(ctx, p.ID); err != nil {
		t.Fatal(err)
	}
	if err := svc.Ask(ctx, conv.ID, "et maintenant ?"); err != nil {
		t.Fatal(err)
	}
	svc.Wait()
	if len(found) != 2 || !strings.Contains(found[1], "n2") {
		t.Errorf("projet supprimé : la recherche reste limitée = %v", found)
	}
	if sys := runner.last().System; !strings.Contains(sys, "n'existe plus") {
		t.Errorf("le modèle n'est pas prévenu :\n%s", sys)
	}
}

// Avec un modèle local, les consignes du projet sont raccourcies (petit
// contexte), et c'est dit.
func TestStartInProject_ModeleLocal_ConsignesRaccourcies(t *testing.T) {
	runner := &fakeRunner{script: func(ctx context.Context, req Request) (Reply, error) { return Reply{Text: "ok"}, nil }}
	svc, p, ctx := projectService(t, runner)
	svc.Runner = nil
	svc.Models = []ModelOption{{ID: "local-documents", Label: "Qwen3-8B", Local: true, Runner: runner}}
	long := strings.Repeat("a", localProjectInstructions+500)
	if _, err := svc.Projects.Save(ctx, p.ID, "Maison", "", long); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.StartInProject(ctx, p.ID, "bonjour"); err != nil {
		t.Fatal(err)
	}
	svc.Wait()
	sys := runner.last().System
	if strings.Contains(sys, long) || !strings.Contains(sys, strings.Repeat("a", localProjectInstructions)) || !strings.Contains(sys, "raccourcies") {
		t.Errorf("consignes non raccourcies pour le modèle local (%d car.)", len(sys))
	}
}
