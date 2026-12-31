package assistant

import (
	"context"
	"strings"
	"testing"

	"github.com/JulianAndrieux/Jarvis/internal/changes"
	"github.com/JulianAndrieux/Jarvis/internal/mail"
)

// Audit SEC-12 : un email piégé ne doit pas pouvoir faire archiver
// d'autres emails ni marquer une facture payée sans validation.

func saveMail(t *testing.T, f *valFixture, env string, m mail.Mail) {
	t.Helper()
	if _, err := f.mails.For(userScope(env, "alice")).Save(context.Background(), m, nil); err != nil {
		t.Fatal(err)
	}
}

func getMail(t *testing.T, f *valFixture, env, id string) mail.Mail {
	t.Helper()
	m, ok, err := f.mails.For(userScope(env, "alice")).Get(context.Background(), id)
	if err != nil || !ok {
		t.Fatalf("Get(%s) = %v, %v", id, ok, err)
	}
	return m
}

func emailScript(f *valFixture, calls ...[2]string) func(ctx context.Context, req Request) (Reply, error) {
	return func(ctx context.Context, req Request) (Reply, error) {
		for _, c := range calls {
			if err := f.call(ctx, req, c[0], c[1]); err != nil {
				return Reply{Text: "échec : " + err.Error()}, nil
			}
		}
		return Reply{Text: "ok"}, nil
	}
}

func TestValidation_ArchiveEtPayeRetenus(t *testing.T) {
	f := newValidationFixture(t)
	alice := aliceIn("envA")
	saveMail(t, f, "envA", mail.Mail{ID: "m1", Subject: "Facture Acme", Date: testNow})
	setValidate(t, f, alice)
	f.setScript(emailScript(f, [2]string{"archive_email", `{"id":"m1"}`}, [2]string{"mark_email_paid", `{"id":"m1"}`}))
	conv := f.ask(t, alice, "archive et marque payé")

	for i, r := range f.results {
		if !strings.Contains(r, `"pending_validation": true`) || strings.Contains(r, "applied_now") {
			t.Errorf("résultat %d = %s, veut pending_validation", i, r)
		}
	}
	steps := conv.Messages[1].Steps
	if len(steps) != 2 || !steps[0].Pending || !steps[1].Pending {
		t.Errorf("étapes = %+v", steps)
	}
	if m := getMail(t, f, "envA", "m1"); m.Archived || m.Paid {
		t.Fatalf("email appliqué sans validation : archivé %v, payé %v", m.Archived, m.Paid)
	}
	ops := f.pending(t, alice)
	var ids []string
	for _, op := range ops {
		if op.Kind != changes.KindEmail || !op.Hold || op.By != changes.ByAssistant {
			t.Errorf("opération = %+v", op)
		}
		ids = append(ids, op.ID)
	}
	if len(ops) != 2 {
		t.Fatalf("en attente = %+v, veut deux opérations", ops)
	}
	res, err := f.committer.CommitOps(alice, userScope("envA", "alice"), ids...)
	if err != nil || len(res.Conflicts) != 0 || res.Applied != 2 {
		t.Fatalf("CommitOps = %+v, %v", res, err)
	}
	if m := getMail(t, f, "envA", "m1"); !m.Archived || !m.Paid {
		t.Errorf("après validation : archivé %v, payé %v", m.Archived, m.Paid)
	}
}

func TestValidation_ArchiveAnnule(t *testing.T) {
	f := newValidationFixture(t)
	alice := aliceIn("envA")
	saveMail(t, f, "envA", mail.Mail{ID: "m1", Subject: "Promo", Date: testNow})
	setValidate(t, f, alice)
	f.setScript(emailScript(f, [2]string{"archive_email", `{"id":"m1"}`}))
	f.ask(t, alice, "archive")
	ops := f.pending(t, alice)
	if len(ops) != 1 {
		t.Fatalf("en attente = %+v", ops)
	}
	if _, err := changes.Discard(alice, f.staged, "envA", "alice", ops[0].ID); err != nil {
		t.Fatal(err)
	}
	if m := getMail(t, f, "envA", "m1"); m.Archived {
		t.Error("l'email est archivé après annulation")
	}
	if left := f.pending(t, alice); len(left) != 0 {
		t.Errorf("restent = %+v", left)
	}
}

// En mode « tout de suite » (le défaut), l'archivage s'applique aussitôt.
func TestImmediat_ArchiveToujoursDirect(t *testing.T) {
	f := newValidationFixture(t)
	alice := aliceIn("envA")
	saveMail(t, f, "envA", mail.Mail{ID: "m1", Subject: "Promo", Date: testNow})
	f.setScript(emailScript(f, [2]string{"archive_email", `{"id":"m1"}`}, [2]string{"mark_email_paid", `{"id":"m1"}`}))
	f.ask(t, alice, "archive")
	if m := getMail(t, f, "envA", "m1"); !m.Archived || !m.Paid {
		t.Errorf("archivé %v, payé %v, veut appliqué tout de suite", m.Archived, m.Paid)
	}
	if left := f.pending(t, alice); len(left) != 0 {
		t.Errorf("restent = %+v", left)
	}
	for _, r := range f.results {
		if strings.Contains(r, "pending_validation") {
			t.Errorf("résultat = %s", r)
		}
	}
}

// Un email déjà archivé (ou déjà payé) : rien à mettre en attente.
func TestValidation_ArchiveDejaArchive(t *testing.T) {
	f := newValidationFixture(t)
	alice := aliceIn("envA")
	saveMail(t, f, "envA", mail.Mail{ID: "m1", Subject: "Promo", Date: testNow})
	if err := f.mails.For(userScope("envA", "alice")).SetArchived(context.Background(), "m1", true, testNow); err != nil {
		t.Fatal(err)
	}
	if err := f.mails.For(userScope("envA", "alice")).SetPaid(context.Background(), "m1", true, testNow); err != nil {
		t.Fatal(err)
	}
	setValidate(t, f, alice)
	for _, name := range []string{"archive_email", "mark_email_paid"} {
		f.results = nil
		f.setScript(emailScript(f, [2]string{name, `{"id":"m1"}`}))
		conv := f.ask(t, alice, name)
		steps := conv.Messages[len(conv.Messages)-1].Steps
		if len(steps) != 1 || !steps[0].Failed || !strings.Contains(steps[0].Error, "déjà") {
			t.Errorf("%s : étapes = %+v, veut un refus « déjà »", name, steps)
		}
	}
	if left := f.pending(t, alice); len(left) != 0 {
		t.Errorf("en attente = %+v", left)
	}
}
