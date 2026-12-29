package assistant

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"testing"
	"time"

	"github.com/JulianAndrieux/Jarvis/internal/tenancy"
)

// dueFor : les références rendues par Due pour un environnement donné
// (la collection de test est partagée).
func dueFor(t *testing.T, dir ScheduleDirectory, now time.Time, env tenancy.EnvID) []ScheduleRef {
	t.Helper()
	refs, err := dir.Due(context.Background(), now)
	if err != nil {
		t.Fatal(err)
	}
	var out []ScheduleRef
	for _, r := range refs {
		if r.Env == env {
			out = append(out, r)
		}
	}
	return out
}

// scheduleStoreContract : FakeScheduleStore et MongoScheduleStore passent le
// même contrat. stamp rend les identifiants uniques.
func scheduleStoreContract(t *testing.T, root ScheduleStore, dir ScheduleDirectory, stamp string) {
	t.Helper()
	ctx := context.Background()
	env := tenancy.EnvID("env-" + stamp)
	s := root.For(userScope(string(env), "moi"))
	base := time.Date(2026, 12, 24, 6, 0, 0, 0, time.UTC)
	freq := Frequency{Kind: FreqDaily, Hour: 7, Minute: 30}
	id := "sch-" + stamp
	sch := Schedule{ID: id, Text: "Résume mes paiements", Title: "Résume", Freq: freq, Active: true,
		NextRun: base.Add(90 * time.Minute), CreatedAt: base, UpdatedAt: base}
	if err := s.CreateSchedule(ctx, sch); err != nil {
		t.Fatal(err)
	}
	got, ok, err := s.GetSchedule(ctx, id)
	if err != nil || !ok || got.Text != sch.Text || got.Env != env || got.User != "moi" || !got.Active ||
		got.Freq.Kind != FreqDaily || got.Freq.Hour != 7 || got.Freq.Minute != 30 || !got.NextRun.Equal(sch.NextRun) || got.LastRun != nil {
		t.Fatalf("GetSchedule = %+v, %v, %v", got, ok, err)
	}
	if _, ok, err := s.GetSchedule(ctx, "absent-"+stamp); ok || err != nil {
		t.Errorf("GetSchedule(absent) = %v, %v", ok, err)
	}
	if err := s.CreateSchedule(ctx, sch); err == nil {
		t.Error("une consigne créée deux fois")
	}

	// Due : active et échue seulement, avec son propriétaire.
	if refs := dueFor(t, dir, base, env); len(refs) != 0 {
		t.Errorf("Due avant l'heure = %+v", refs)
	}
	refs := dueFor(t, dir, base.Add(2*time.Hour), env)
	if len(refs) != 1 || refs[0].ID != id || refs[0].User != "moi" || !refs[0].NextRun.Equal(sch.NextRun) {
		t.Fatalf("Due = %+v", refs)
	}

	// Claim : conditionnel sur la prochaine exécution lue.
	next := base.Add(25 * time.Hour)
	retry := base.Add(90 * time.Minute)
	if ok, err := s.Claim(ctx, id, sch.NextRun, next, retry); err != nil || !ok {
		t.Fatalf("Claim = %v, %v", ok, err)
	}
	if ok, err := s.Claim(ctx, id, sch.NextRun, next.Add(time.Hour), time.Time{}); err != nil || ok {
		t.Errorf("second Claim avec l'ancienne valeur = %v, %v", ok, err)
	}
	if ok, err := s.Claim(ctx, "absent-"+stamp, sch.NextRun, next, time.Time{}); err != nil || ok {
		t.Errorf("Claim(absent) = %v, %v", ok, err)
	}
	got, _, _ = s.GetSchedule(ctx, id)
	if !got.NextRun.Equal(next) || !got.RetrySlot.Equal(retry) {
		t.Errorf("après Claim = next %s, retry %s", got.NextRun, got.RetrySlot)
	}

	// Écritures ciblées : un UpdateSchedule ultérieur ne les efface pas.
	run := ScheduleRun{At: base.Add(91 * time.Minute), Slot: retry, Status: RunOK}
	if err := s.SetLastRun(ctx, id, run); err != nil {
		t.Fatal(err)
	}
	if err := s.SetConversation(ctx, id, "conv-"+stamp); err != nil {
		t.Fatal(err)
	}
	seen := base.Add(2 * time.Hour)
	if err := s.MarkSeen(ctx, id, seen); err != nil {
		t.Fatal(err)
	}
	upd := got
	upd.Text, upd.Title, upd.Active = "Autre texte", "Autre", false
	upd.Freq = Frequency{Kind: FreqMonthly, Hour: 8, Day: 5}
	upd.NextRun, upd.RetrySlot, upd.UpdatedAt = base.Add(48*time.Hour), time.Time{}, base.Add(3*time.Hour)
	upd.LastRun, upd.ConversationID, upd.SeenAt = nil, "", time.Time{}
	if err := s.UpdateSchedule(ctx, upd); err != nil {
		t.Fatal(err)
	}
	got, _, _ = s.GetSchedule(ctx, id)
	if got.Text != "Autre texte" || got.Title != "Autre" || got.Active || got.Freq.Kind != FreqMonthly || got.Freq.Day != 5 ||
		!got.NextRun.Equal(upd.NextRun) || !got.RetrySlot.IsZero() {
		t.Errorf("après UpdateSchedule = %+v", got)
	}
	if got.LastRun == nil || got.LastRun.Status != RunOK || !got.LastRun.At.Equal(run.At) || !got.LastRun.Slot.Equal(run.Slot) {
		t.Errorf("dernière exécution effacée : %+v", got.LastRun)
	}
	if got.ConversationID != "conv-"+stamp || !got.SeenAt.Equal(seen) {
		t.Errorf("conversation/lecture effacées : %q, %s", got.ConversationID, got.SeenAt)
	}
	// Inactive : jamais échue.
	if refs := dueFor(t, dir, base.Add(1000*time.Hour), env); len(refs) != 0 {
		t.Errorf("Due d'une consigne inactive = %+v", refs)
	}

	// Liste : ordre de création.
	id2 := "tch-" + stamp
	if err := s.CreateSchedule(ctx, Schedule{ID: id2, Text: "b", Freq: freq, CreatedAt: base.Add(time.Minute)}); err != nil {
		t.Fatal(err)
	}
	list, err := s.ListSchedules(ctx)
	if err != nil || len(list) != 2 || list[0].ID != id || list[1].ID != id2 {
		t.Fatalf("ListSchedules = %+v, %v", list, err)
	}

	for name, call := range map[string]func() error{
		"UpdateSchedule":  func() error { return s.UpdateSchedule(ctx, Schedule{ID: "absent-" + stamp}) },
		"SetLastRun":      func() error { return s.SetLastRun(ctx, "absent-"+stamp, run) },
		"SetConversation": func() error { return s.SetConversation(ctx, "absent-"+stamp, "x") },
		"MarkSeen":        func() error { return s.MarkSeen(ctx, "absent-"+stamp, seen) },
		"DeleteSchedule":  func() error { return s.DeleteSchedule(ctx, "absent-"+stamp) },
	} {
		if err := call(); !errors.Is(err, ErrScheduleNotFound) {
			t.Errorf("%s sur une consigne absente : %v", name, err)
		}
	}

	// Limite par user.
	for i := 2; i < MaxSchedulesPerUser; i++ {
		if err := s.CreateSchedule(ctx, Schedule{ID: fmt.Sprintf("n%02d-%s", i, stamp), Text: "x", Freq: freq, CreatedAt: base}); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.CreateSchedule(ctx, Schedule{ID: "trop-" + stamp, Text: "x", Freq: freq}); !errors.Is(err, ErrTooManySchedules) {
		t.Errorf("au-delà de la limite : %v", err)
	}
	// Un autre user n'est pas concerné par ma limite.
	other := root.For(userScope(string(env), "collegue"))
	if err := other.CreateSchedule(ctx, Schedule{ID: "autre-" + stamp, Text: "x", Freq: freq}); err != nil {
		t.Errorf("limite partagée entre users : %v", err)
	}

	list, _ = s.ListSchedules(ctx)
	for _, sc := range list {
		if err := s.DeleteSchedule(ctx, sc.ID); err != nil {
			t.Error(err)
		}
	}
	_ = other.DeleteSchedule(ctx, "autre-"+stamp)
	if _, ok, _ := s.GetSchedule(ctx, id); ok {
		t.Error("la consigne supprimée est toujours là")
	}
}

func TestFakeScheduleStore_Contract(t *testing.T) {
	s := NewFakeScheduleStore()
	scheduleStoreContract(t, s, s.Directory(), "fake")
}

// Contrat d'isolation : la consigne d'un user est invisible et intouchable
// depuis un autre user ou un autre environnement ; Due rend chacune avec
// son propriétaire.
func scheduleIsolationContract(t *testing.T, root ScheduleStore, dir ScheduleDirectory, stamp string) {
	t.Helper()
	ctx := context.Background()
	envA, envB := tenancy.EnvID("A-"+stamp), tenancy.EnvID("B-"+stamp)
	mine := root.For(userScope(string(envA), "moi"))
	theirs := root.For(userScope(string(envB), "bob"))
	when := time.Date(2026, 12, 24, 6, 30, 0, 0, time.UTC)
	freq := Frequency{Kind: FreqDaily, Hour: 7, Minute: 30}
	id := "iso-" + stamp
	if err := mine.CreateSchedule(ctx, Schedule{ID: id, Text: "privée", Freq: freq, Active: true, NextRun: when}); err != nil {
		t.Fatal(err)
	}
	if err := theirs.CreateSchedule(ctx, Schedule{ID: id + "-b", Text: "de bob", Freq: freq, Active: true, NextRun: when}); err != nil {
		t.Fatal(err)
	}
	for name, other := range map[string]ScheduleStore{
		"autre user":          root.For(userScope(string(envA), "collegue")),
		"autre environnement": root.For(userScope(string(envB), "moi")),
	} {
		if _, ok, err := other.GetSchedule(ctx, id); ok || err != nil {
			t.Errorf("%s : GetSchedule = %v, %v", name, ok, err)
		}
		if l, err := other.ListSchedules(ctx); err != nil || len(l) != 0 {
			t.Errorf("%s : ListSchedules = %d, %v", name, len(l), err)
		}
		if err := other.UpdateSchedule(ctx, Schedule{ID: id, Text: "volée"}); !errors.Is(err, ErrScheduleNotFound) {
			t.Errorf("%s : UpdateSchedule = %v", name, err)
		}
		if ok, err := other.Claim(ctx, id, when, when.Add(time.Hour), time.Time{}); ok || err != nil {
			t.Errorf("%s : Claim = %v, %v", name, ok, err)
		}
		if err := other.SetLastRun(ctx, id, ScheduleRun{Status: RunOK}); !errors.Is(err, ErrScheduleNotFound) {
			t.Errorf("%s : SetLastRun = %v", name, err)
		}
		if err := other.SetConversation(ctx, id, "x"); !errors.Is(err, ErrScheduleNotFound) {
			t.Errorf("%s : SetConversation = %v", name, err)
		}
		if err := other.MarkSeen(ctx, id, when); !errors.Is(err, ErrScheduleNotFound) {
			t.Errorf("%s : MarkSeen = %v", name, err)
		}
		if err := other.DeleteSchedule(ctx, id); !errors.Is(err, ErrScheduleNotFound) {
			t.Errorf("%s : DeleteSchedule = %v", name, err)
		}
	}
	got, ok, _ := mine.GetSchedule(ctx, id)
	if !ok || got.Text != "privée" || !got.NextRun.Equal(when) || got.LastRun != nil || got.ConversationID != "" {
		t.Errorf("ma consigne après les essais des autres = %+v, %v", got, ok)
	}
	a := dueFor(t, dir, when, envA)
	b := dueFor(t, dir, when, envB)
	if len(a) != 1 || a[0].ID != id || a[0].User != "moi" || len(b) != 1 || b[0].ID != id+"-b" || b[0].User != "bob" {
		t.Errorf("Due = %+v / %+v", a, b)
	}
	_ = mine.DeleteSchedule(ctx, id)
	_ = theirs.DeleteSchedule(ctx, id+"-b")
}

func TestFakeScheduleStore_Isolation(t *testing.T) {
	s := NewFakeScheduleStore()
	scheduleIsolationContract(t, s, s.Directory(), "fake")
}

// Norme (cf. jalons 43-44) : aucune méthode du ScheduleStore ne travaille
// sans environnement. Directory est exclue nommément : elle rend un autre
// type, réservé au planificateur, qui traverse les portées par nature mais
// ne rend que des références (ni texte, ni conversation) — l'exécution
// repasse ensuite par For(portée du propriétaire).
func TestScheduleStore_RefusesEveryMethodWithoutScope(t *testing.T) {
	v := reflect.ValueOf(NewFakeScheduleStore().For(tenancy.Scope{}))
	ctx := reflect.ValueOf(context.Background())
	checked := 0
	for i := 0; i < v.NumMethod(); i++ {
		name := v.Type().Method(i).Name
		if name == "For" || name == "Directory" {
			continue
		}
		m := v.Method(i)
		args := []reflect.Value{ctx}
		for a := 1; a < m.Type().NumIn(); a++ {
			args = append(args, reflect.Zero(m.Type().In(a)))
		}
		var got error
		for _, out := range m.Call(args) {
			if err, ok := out.Interface().(error); ok && err != nil {
				got = err
			}
		}
		if !errors.Is(got, tenancy.ErrNoEnv) {
			t.Errorf("%s sans portée : err = %v, veut tenancy.ErrNoEnv", name, got)
		}
		checked++
	}
	if checked < 9 {
		t.Fatalf("%d méthodes vérifiées seulement", checked)
	}
}
