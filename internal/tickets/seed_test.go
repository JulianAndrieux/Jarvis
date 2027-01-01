package tickets

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

func seedProposals(keys ...string) []Proposal {
	var out []Proposal
	for _, k := range keys {
		out = append(out, Proposal{Key: k, Title: k + " — titre de " + k, Need: "besoin " + k, Acceptance: "critère " + k})
	}
	return out
}

// steppingClock avance d'une seconde à chaque lecture.
func steppingClock() func() time.Time {
	var mu sync.Mutex
	t := time.Date(2026, 12, 30, 10, 0, 0, 0, time.UTC)
	return func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		t = t.Add(time.Second)
		return t
	}
}

func byTitle(t *testing.T, s Store) map[string]Ticket {
	t.Helper()
	all, err := s.List(context.Background(), "")
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]Ticket{}
	for _, tk := range all {
		out[tk.Title] = tk
	}
	return out
}

func TestSeed_CreatesInOrderAndStartsOneAtATime(t *testing.T) {
	analyst := &fakeAnalyst{plan: "p", proceed: make(chan struct{})}
	defer close(analyst.proceed)
	m, s := newManager(analyst)
	m.Now = steppingClock()
	res, err := m.Seed(context.Background(), seedProposals("Audit 01", "Audit 02", "Audit 03"))
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Created) != 3 || len(res.Skipped) != 0 {
		t.Fatalf("result = %+v", res)
	}
	got := byTitle(t, s)
	first, second, third := got["Audit 01 — titre de Audit 01"], got["Audit 02 — titre de Audit 02"], got["Audit 03 — titre de Audit 03"]
	if first.Status != Analyzing || first.Need != "besoin Audit 01" || first.Acceptance != "critère Audit 01" {
		t.Errorf("first = %+v", first)
	}
	if second.Status != Queued || third.Status != Queued || second.PausedStage != Analyzing || third.PausedStage != Analyzing {
		t.Errorf("second = %s/%s, third = %s/%s", second.Status, second.PausedStage, third.Status, third.PausedStage)
	}
	if !second.ResumeAt.Before(third.ResumeAt) {
		t.Errorf("queue order: %v then %v", second.ResumeAt, third.ResumeAt)
	}
	if !hasEvent(first, EventStatus, "Créé depuis l'audit sécurité et qualité (Audit 01)") {
		t.Errorf("events = %+v", first.Events)
	}
}

func TestSeed_OriginInEvent(t *testing.T) {
	analyst := &fakeAnalyst{plan: "p", proceed: make(chan struct{})}
	defer close(analyst.proceed)
	m, s := newManager(analyst)
	m.Now = steppingClock()
	props := []Proposal{
		{Key: "Sécu x", Title: "Sécu x — faille", Need: "n", Origin: "l'agent sécurité"},
		{Key: "Audit 01", Title: "Audit 01 — titre", Need: "n"},
	}
	if _, err := m.Seed(context.Background(), props); err != nil {
		t.Fatal(err)
	}
	got := byTitle(t, s)
	if tk := got["Sécu x — faille"]; !hasEvent(tk, EventStatus, "Créé depuis l'agent sécurité (Sécu x)") {
		t.Errorf("events = %+v", tk.Events)
	}
	if tk := got["Audit 01 — titre"]; !hasEvent(tk, EventStatus, "Créé depuis l'audit sécurité et qualité (Audit 01)") {
		t.Errorf("events = %+v", tk.Events)
	}
}

func TestSeed_IsIdempotent(t *testing.T) {
	analyst := &fakeAnalyst{plan: "p", proceed: make(chan struct{})}
	defer close(analyst.proceed)
	m, s := newManager(analyst)
	props := seedProposals("Audit 01", "Audit 02", "Audit 03")
	if _, err := m.Seed(context.Background(), props); err != nil {
		t.Fatal(err)
	}
	res, err := m.Seed(context.Background(), props)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Created) != 0 || !reflect.DeepEqual(res.Skipped, []string{"Audit 01", "Audit 02", "Audit 03"}) {
		t.Errorf("second seed = %+v", res)
	}
	if all, _ := s.List(context.Background(), ""); len(all) != 3 {
		t.Errorf("%d tickets, want 3", len(all))
	}
}

func TestSeed_SkipsExistingWhateverStatus(t *testing.T) {
	analyst := &fakeAnalyst{plan: "p", proceed: make(chan struct{})}
	defer close(analyst.proceed)
	m, s := newManager(analyst)
	ctx := context.Background()
	s.Create(ctx, Ticket{ID: "old", Title: "Audit 02 — x", Status: Cancelled, CreatedAt: time.Now()})
	res, err := m.Seed(ctx, seedProposals("Audit 01", "Audit 02", "Audit 03"))
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Created) != 2 || !reflect.DeepEqual(res.Skipped, []string{"Audit 02"}) {
		t.Errorf("result = %+v", res)
	}
	if got := byTitle(t, s); got["Audit 02 — x"].Status != Cancelled {
		t.Errorf("cancelled ticket touched: %+v", got["Audit 02 — x"])
	}
}

func TestSeed_KeyIsNotAPrefixOfAnother(t *testing.T) {
	analyst := &fakeAnalyst{plan: "p", proceed: make(chan struct{})}
	defer close(analyst.proceed)
	m, s := newManager(analyst)
	ctx := context.Background()
	s.Create(ctx, Ticket{ID: "ten", Title: "Audit 10 — dix", Status: Deployed, CreatedAt: time.Now()})
	res, err := m.Seed(ctx, seedProposals("Audit 01", "Audit 1"))
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Created) != 2 || len(res.Skipped) != 0 {
		t.Errorf("result = %+v", res)
	}
}

func TestSeed_RejectsEmptyProposal(t *testing.T) {
	m, s := newManager(&fakeAnalyst{plan: "p"})
	for _, props := range [][]Proposal{
		{{Key: "Audit 01", Title: "Audit 01 — a"}, {Key: "Audit 02", Title: "  "}},
		{{Key: "Audit 01", Title: "Audit 01 — a"}, {Key: "", Title: "b"}},
	} {
		if _, err := m.Seed(context.Background(), props); err == nil {
			t.Errorf("Seed(%+v): error = nil", props)
		}
	}
	if all, _ := s.List(context.Background(), ""); len(all) != 0 {
		t.Errorf("%d tickets created, want 0", len(all))
	}
}

// truncatedListStore simule une base dont List est bornée (MaxList) : les
// tickets existants n'y apparaissent pas. Seed ne doit pas s'y fier.
type truncatedListStore struct{ *FakeStore }

func (s truncatedListStore) List(ctx context.Context, status Status) ([]Ticket, error) {
	return nil, nil
}

func TestSeed_DoesNotRelyOnBoundedList(t *testing.T) {
	analyst := &fakeAnalyst{plan: "p", proceed: make(chan struct{})}
	defer close(analyst.proceed)
	fs := NewFakeStore()
	m := &Manager{Store: truncatedListStore{fs}, Analyst: analyst}
	ctx := context.Background()
	fs.Create(ctx, Ticket{ID: "old", Title: "Audit 01 — x", Status: Deployed, CreatedAt: time.Now()})
	res, err := m.Seed(ctx, seedProposals("Audit 01", "Audit 02"))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(res.Skipped, []string{"Audit 01"}) || len(res.Created) != 1 {
		t.Errorf("result = %+v", res)
	}
}

// failingUpdateStore refuse toute mise à jour : aucun ticket ne peut être
// lancé.
type failingUpdateStore struct{ *FakeStore }

func (s failingUpdateStore) Update(ctx context.Context, t Ticket) error {
	return errors.New("base en panne")
}

// Un lancement impossible n'arrête pas la création : tous les tickets sont
// créés (brouillons, que la relève prendra), l'échec est rendu.
func TestSeed_LaunchFailureKeepsCreating(t *testing.T) {
	fs := NewFakeStore()
	m := &Manager{Store: failingUpdateStore{fs}, Analyst: &fakeAnalyst{plan: "p"}}
	res, err := m.Seed(context.Background(), seedProposals("Audit 01", "Audit 02", "Audit 03"))
	if err == nil || !strings.Contains(err.Error(), "base en panne") {
		t.Errorf("err = %v", err)
	}
	if len(res.Created) != 3 || len(res.NotStarted) != 3 {
		t.Errorf("result = %+v", res)
	}
	for _, tk := range byTitle(t, fs) {
		if tk.Status != Draft {
			t.Errorf("%s: status %s, want draft", tk.Title, tk.Status)
		}
	}
}

// La file se vide dans l'ordre du plan.
func TestSeed_QueuedTicketsRunAfterTheFirst(t *testing.T) {
	analyst := &fakeAnalyst{plan: "p"}
	m, s := newManager(analyst)
	m.Now = steppingClock()
	ctx := context.Background()
	if _, err := m.Seed(ctx, seedProposals("Audit 01", "Audit 02", "Audit 03")); err != nil {
		t.Fatal(err)
	}
	got := byTitle(t, s)
	first := got["Audit 01 — titre de Audit 01"]
	waitTicket(t, s, first.ID, PlanReady)
	if err := m.Cancel(ctx, first.ID); err != nil {
		t.Fatal(err)
	}
	id, err := m.PickUp(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if want := got["Audit 02 — titre de Audit 02"].ID; id != want {
		t.Errorf("PickUp = %q, want the second ticket %q", id, want)
	}
}

// Ticket « Type de ticket » : le type de la proposition est posé à la
// création ; un type inconnu arrête la boucle.
func TestSeed_KeepsKind(t *testing.T) {
	analyst := &fakeAnalyst{plan: "p", proceed: make(chan struct{})}
	defer close(analyst.proceed)
	m, s := newManager(analyst)
	m.Now = steppingClock()
	res, err := m.Seed(context.Background(), []Proposal{{Key: "Audit 99", Title: "Audit 99 — x", Kind: KindAudit}})
	if err != nil || len(res.Created) != 1 {
		t.Fatalf("Seed = %+v, %v", res, err)
	}
	if got, _, _ := s.Get(context.Background(), res.Created[0]); got.Kind != KindAudit {
		t.Errorf("kind = %q, want %q", got.Kind, KindAudit)
	}
	if _, err := m.Seed(context.Background(), []Proposal{{Key: "Audit 98", Title: "Audit 98 — y", Kind: "xyz"}}); err == nil {
		t.Error("unknown kind: error = nil")
	}
}
