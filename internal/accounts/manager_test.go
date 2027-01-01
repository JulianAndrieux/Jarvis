package accounts

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/JulianAndrieux/Jarvis/internal/tenancy"
)

func testManager(t *testing.T) (*Manager, *FakeStore, *time.Time) {
	t.Helper()
	now := time.Date(2026, 9, 27, 10, 0, 0, 0, time.UTC)
	store := NewFakeStore()
	m := &Manager{
		Store:      store,
		Now:        func() time.Time { return now },
		OwnerEmail: "julian@example.test",
	}
	return m, store, &now
}

// Bootstrap crée l'environnement de l'installation et son propriétaire :
// une application lancée depuis le Dock ne doit pas demander qui elle
// sert.
func TestBootstrap(t *testing.T) {
	m, store, _ := testManager(t)
	ctx := context.Background()
	if err := m.Bootstrap(ctx); err != nil {
		t.Fatalf("Bootstrap : %v", err)
	}
	if _, ok, _ := store.Env(ctx, tenancy.Local); !ok {
		t.Error("l'environnement local doit exister")
	}
	owner, ok, _ := store.UserByEmail(ctx, "julian@example.test")
	if !ok {
		t.Fatal("le propriétaire doit exister")
	}
	ms, _ := store.MembershipsOfUser(ctx, owner.ID)
	if len(ms) != 1 || ms[0].Role != tenancy.RoleOwner || ms[0].Env != tenancy.Local {
		t.Errorf("appartenances = %+v, veut propriétaire de local", ms)
	}
	// Idempotent : relancé à chaque démarrage.
	if err := m.Bootstrap(ctx); err != nil {
		t.Fatalf("second Bootstrap : %v", err)
	}
	if envs, _ := store.ListEnvs(ctx); len(envs) != 1 {
		t.Errorf("%d environnements, veut 1 : Bootstrap doit être idempotent", len(envs))
	}
}

func TestSignIn_Owner(t *testing.T) {
	m, _, _ := testManager(t)
	ctx := context.Background()
	if err := m.Bootstrap(ctx); err != nil {
		t.Fatal(err)
	}
	token, sess, err := m.SignIn(ctx, Profile{Sub: "g-1", Email: "julian@example.test", Name: "Julian", EmailVerified: true}, "Chrome")
	if err != nil {
		t.Fatalf("SignIn : %v", err)
	}
	if token == "" {
		t.Fatal("un jeton est attendu")
	}
	if len(token) < 32 {
		t.Errorf("jeton de %d caractères : trop court pour être imprévisible", len(token))
	}
	if sess.TokenHash == token {
		t.Error("le jeton ne doit jamais être stocké tel quel")
	}
	if strings.Contains(sess.TokenHash, token) {
		t.Error("le jeton ne doit pas apparaître dans l'empreinte")
	}
	scope, ok, err := m.Resolve(ctx, token)
	if err != nil || !ok {
		t.Fatalf("Resolve = (ok=%v, err=%v)", ok, err)
	}
	if scope.Env != tenancy.Local || scope.Role != tenancy.RoleOwner {
		t.Errorf("portée = %+v, veut propriétaire de local", scope)
	}
	if scope.Session == "" || scope.User == "" {
		t.Errorf("portée incomplète : %+v", scope)
	}
}

// Un compte Google ne donne rien par lui-même : il faut une appartenance.
func TestSignIn_RefuseSansAppartenance(t *testing.T) {
	m, _, _ := testManager(t)
	ctx := context.Background()
	if err := m.Bootstrap(ctx); err != nil {
		t.Fatal(err)
	}
	_, _, err := m.SignIn(ctx, Profile{Sub: "g-2", Email: "inconnu@example.test", EmailVerified: true}, "Chrome")
	if !errors.Is(err, ErrNoMembership) {
		t.Errorf("err = %v, veut ErrNoMembership", err)
	}
}

func TestSignIn_RefuseAdresseNonVerifiee(t *testing.T) {
	m, _, _ := testManager(t)
	ctx := context.Background()
	if err := m.Bootstrap(ctx); err != nil {
		t.Fatal(err)
	}
	_, _, err := m.SignIn(ctx, Profile{Sub: "g-1", Email: "julian@example.test", EmailVerified: false}, "Chrome")
	if !errors.Is(err, ErrEmailNotVerified) {
		t.Errorf("err = %v, veut ErrEmailNotVerified : une adresse non vérifiée chez Google ne prouve rien", err)
	}
}

// Désactiver un compte lui interdit d'entrer — et une connexion Google ne
// doit pas pouvoir le réactiver, d'où une écriture dédiée plutôt qu'un
// champ d'UpsertUser (trouvé en écrivant ce test : l'upsert de connexion
// écrasait silencieusement l'état).
func TestSignIn_RefuseUnCompteDesactive(t *testing.T) {
	m, store, _ := testManager(t)
	ctx := context.Background()
	if err := m.Bootstrap(ctx); err != nil {
		t.Fatal(err)
	}
	u, _, _ := store.UserByEmail(ctx, "julian@example.test")
	if err := store.SetUserDisabled(ctx, u.ID, true); err != nil {
		t.Fatal(err)
	}
	_, _, err := m.SignIn(ctx, Profile{Sub: "g-1", Email: "julian@example.test", EmailVerified: true}, "Chrome")
	if !errors.Is(err, ErrDisabled) {
		t.Errorf("err = %v, veut ErrDisabled", err)
	}
}

// Un user invité (appartenance créée avant sa première connexion) entre
// avec le rôle qu'on lui a donné, dans son environnement.
// RoleIn : le rôle d'un user dans un environnement, relu à chaque appel —
// ce que le planificateur des consignes de l'assistant utilise.
func TestManager_RoleIn(t *testing.T) {
	m, store, _ := testManager(t)
	ctx := context.Background()
	if err := m.Bootstrap(ctx); err != nil {
		t.Fatal(err)
	}
	if err := store.CreateEnv(ctx, Environment{ID: "cabinet", Name: "Cabinet"}); err != nil {
		t.Fatal(err)
	}
	marie, err := m.Invite(ctx, "cabinet", "marie@example.test", tenancy.RoleMember)
	if err != nil {
		t.Fatal(err)
	}
	if role, ok, err := m.RoleIn(ctx, marie.ID, "cabinet"); err != nil || !ok || role != tenancy.RoleMember {
		t.Errorf("membre : %q, %v, %v", role, ok, err)
	}
	if _, ok, err := m.RoleIn(ctx, marie.ID, tenancy.Local); err != nil || ok {
		t.Errorf("non-membre : %v, %v", ok, err)
	}
	owner, _, _ := store.UserByEmail(ctx, "julian@example.test")
	if role, ok, err := m.RoleIn(ctx, owner.ID, tenancy.Local); err != nil || !ok || role != tenancy.RoleOwner {
		t.Errorf("propriétaire : %q, %v, %v", role, ok, err)
	}
	if _, ok, _ := m.RoleIn(ctx, "inconnu", "cabinet"); ok {
		t.Error("user inconnu accepté")
	}
	// Un compte désactivé n'a plus accès, comme pour une session.
	if err := store.SetUserDisabled(ctx, marie.ID, true); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := m.RoleIn(ctx, marie.ID, "cabinet"); err != nil || ok {
		t.Errorf("compte désactivé : %v, %v", ok, err)
	}
}

func TestSignIn_UserInvite(t *testing.T) {
	m, store, _ := testManager(t)
	ctx := context.Background()
	if err := m.Bootstrap(ctx); err != nil {
		t.Fatal(err)
	}
	if err := store.CreateEnv(ctx, Environment{ID: "cabinet", Name: "Cabinet"}); err != nil {
		t.Fatal(err)
	}
	invited, err := m.Invite(ctx, "cabinet", "marie@example.test", tenancy.RoleAdmin)
	if err != nil {
		t.Fatalf("Invite : %v", err)
	}
	token, _, err := m.SignIn(ctx, Profile{Sub: "g-3", Email: "marie@example.test", Name: "Marie", EmailVerified: true}, "Firefox")
	if err != nil {
		t.Fatalf("SignIn : %v", err)
	}
	scope, ok, _ := m.Resolve(ctx, token)
	if !ok {
		t.Fatal("session introuvable")
	}
	if scope.Env != "cabinet" || scope.Role != tenancy.RoleAdmin {
		t.Errorf("portée = %+v, veut admin de cabinet", scope)
	}
	// L'invitation avant connexion et la connexion doivent désigner le même
	// user : sinon l'appartenance porterait sur un compte fantôme.
	if scope.User != invited.ID {
		t.Errorf("user = %q, veut %q (celui de l'invitation)", scope.User, invited.ID)
	}
}

func TestResolve_JetonInconnuOuExpire(t *testing.T) {
	m, _, now := testManager(t)
	ctx := context.Background()
	if err := m.Bootstrap(ctx); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := m.Resolve(ctx, "jeton-inventé"); err != nil || ok {
		t.Errorf("Resolve(inconnu) = (ok=%v, err=%v), veut refus sans erreur", ok, err)
	}
	token, _, err := m.SignIn(ctx, Profile{Sub: "g-1", Email: "julian@example.test", EmailVerified: true}, "Chrome")
	if err != nil {
		t.Fatal(err)
	}
	*now = now.Add(DefaultSessionTTL + time.Minute)
	if _, ok, err := m.Resolve(ctx, token); err != nil || ok {
		t.Errorf("Resolve(expiré) = (ok=%v, err=%v), veut refus : une session doit expirer", ok, err)
	}
}

// L'accès prolonge la session (expiration glissante) sans écrire à chaque
// requête : une application qui sonde toutes les 2 secondes ne doit pas
// écrire en base 30 fois par minute.
func TestResolve_ProlongeSansEcrireAChaqueFois(t *testing.T) {
	m, store, now := testManager(t)
	ctx := context.Background()
	if err := m.Bootstrap(ctx); err != nil {
		t.Fatal(err)
	}
	token, sess, err := m.SignIn(ctx, Profile{Sub: "g-1", Email: "julian@example.test", EmailVerified: true}, "Chrome")
	if err != nil {
		t.Fatal(err)
	}
	first := sess.ExpiresAt

	*now = now.Add(time.Minute)
	if _, ok, _ := m.Resolve(ctx, token); !ok {
		t.Fatal("session perdue")
	}
	after, _, _ := store.SessionByTokenHash(ctx, sess.TokenHash)
	if !after.ExpiresAt.Equal(first) {
		t.Errorf("expiration réécrite après 1 minute (%v -> %v) : trop d'écritures", first, after.ExpiresAt)
	}

	*now = now.Add(TouchInterval + time.Minute)
	if _, ok, _ := m.Resolve(ctx, token); !ok {
		t.Fatal("session perdue")
	}
	after, _, _ = store.SessionByTokenHash(ctx, sess.TokenHash)
	if !after.ExpiresAt.After(first) {
		t.Errorf("expiration = %v, devait être repoussée après %v d'inactivité", after.ExpiresAt, TouchInterval)
	}
}

func TestSignOut(t *testing.T) {
	m, _, _ := testManager(t)
	ctx := context.Background()
	if err := m.Bootstrap(ctx); err != nil {
		t.Fatal(err)
	}
	token, _, err := m.SignIn(ctx, Profile{Sub: "g-1", Email: "julian@example.test", EmailVerified: true}, "Chrome")
	if err != nil {
		t.Fatal(err)
	}
	if err := m.SignOut(ctx, token); err != nil {
		t.Fatalf("SignOut : %v", err)
	}
	if _, ok, _ := m.Resolve(ctx, token); ok {
		t.Error("la session doit être morte après déconnexion")
	}
	// Déconnecter deux fois n'est pas une erreur (double clic, onglet resté
	// ouvert).
	if err := m.SignOut(ctx, token); err != nil {
		t.Errorf("second SignOut : %v", err)
	}
}

// Changer d'environnement passe par la session, jamais par l'URL — sinon
// il suffirait d'éditer une adresse pour visiter l'environnement d'un
// autre.
func TestSwitchEnv(t *testing.T) {
	m, store, _ := testManager(t)
	ctx := context.Background()
	if err := m.Bootstrap(ctx); err != nil {
		t.Fatal(err)
	}
	if err := store.CreateEnv(ctx, Environment{ID: "cabinet", Name: "Cabinet"}); err != nil {
		t.Fatal(err)
	}
	token, _, err := m.SignIn(ctx, Profile{Sub: "g-1", Email: "julian@example.test", EmailVerified: true}, "Chrome")
	if err != nil {
		t.Fatal(err)
	}
	// Pas membre de cabinet : refusé.
	if err := m.SwitchEnv(ctx, token, "cabinet"); !errors.Is(err, ErrNoMembership) {
		t.Errorf("err = %v, veut ErrNoMembership", err)
	}
	scope, _, _ := m.Resolve(ctx, token)
	if scope.Env != tenancy.Local {
		t.Errorf("environnement = %q : un refus ne doit rien changer", scope.Env)
	}

	owner, _, _ := store.UserByEmail(ctx, "julian@example.test")
	if err := store.SetMembership(ctx, Membership{Env: "cabinet", User: owner.ID, Role: tenancy.RoleMember}); err != nil {
		t.Fatal(err)
	}
	if err := m.SwitchEnv(ctx, token, "cabinet"); err != nil {
		t.Fatalf("SwitchEnv : %v", err)
	}
	scope, _, _ = m.Resolve(ctx, token)
	if scope.Env != "cabinet" || scope.Role != tenancy.RoleMember {
		t.Errorf("portée = %+v, veut membre de cabinet — le rôle suit l'environnement", scope)
	}
}

// Deux connexions ne doivent jamais produire le même jeton.
func TestSignIn_JetonsDistincts(t *testing.T) {
	m, _, _ := testManager(t)
	ctx := context.Background()
	if err := m.Bootstrap(ctx); err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for i := 0; i < 20; i++ {
		token, _, err := m.SignIn(ctx, Profile{Sub: "g-1", Email: "julian@example.test", EmailVerified: true}, "Chrome")
		if err != nil {
			t.Fatal(err)
		}
		if seen[token] {
			t.Fatalf("jeton répété à la %de connexion", i+1)
		}
		seen[token] = true
	}
}

// L'environnement de l'installation est ouvert par défaut, même s'il
// n'est pas le premier ; sinon, le premier.
func TestPreferredEnv(t *testing.T) {
	withLocal := []Membership{{Env: "cabinet"}, {Env: tenancy.Local}}
	if got := preferredEnv(withLocal); got != tenancy.Local {
		t.Errorf("preferredEnv(cabinet, local) = %q, veut %q", got, tenancy.Local)
	}
	without := []Membership{{Env: "cabinet"}, {Env: "famille"}}
	if got := preferredEnv(without); got != "cabinet" {
		t.Errorf("preferredEnv(cabinet, famille) = %q, veut cabinet", got)
	}
}

// failingMemberships : un store dont la lecture des appartenances échoue.
type failingMemberships struct{ *FakeStore }

var errMemberships = errors.New("appartenances illisibles")

func (failingMemberships) MembershipsOfUser(context.Context, tenancy.UserID) ([]Membership, error) {
	return nil, errMemberships
}

func TestManager_EnvironmentsOf(t *testing.T) {
	m, store, _ := testManager(t)
	ctx := context.Background()
	if err := m.Bootstrap(ctx); err != nil {
		t.Fatal(err)
	}
	if err := store.CreateEnv(ctx, Environment{ID: "cabinet", Name: "Cabinet"}); err != nil {
		t.Fatal(err)
	}
	owner, _, _ := store.UserByEmail(ctx, "julian@example.test")
	for _, e := range []tenancy.EnvID{"cabinet", "disparu"} {
		if err := store.SetMembership(ctx, Membership{Env: e, User: owner.ID, Role: tenancy.RoleMember}); err != nil {
			t.Fatal(err)
		}
	}
	envs, err := m.EnvironmentsOf(ctx, owner.ID)
	if err != nil {
		t.Fatal(err)
	}
	got := map[tenancy.EnvID]bool{}
	for _, e := range envs {
		got[e.ID] = true
	}
	if len(envs) != 2 || !got[tenancy.Local] || !got["cabinet"] {
		t.Errorf("EnvironmentsOf = %+v, veut local et cabinet (l'environnement disparu est ignoré)", envs)
	}

	m.Store = failingMemberships{store}
	if _, err := m.EnvironmentsOf(ctx, owner.ID); !errors.Is(err, errMemberships) {
		t.Errorf("EnvironmentsOf avec un store en panne = %v, veut l'erreur du store", err)
	}
}

// Seules les sessions expirées à l'heure de l'horloge du Manager partent.
func TestManager_PurgeExpired(t *testing.T) {
	m, store, now := testManager(t)
	ctx := context.Background()
	for _, s := range []Session{
		{ID: "morte", TokenHash: "h1", ExpiresAt: now.Add(-time.Minute)},
		{ID: "vivante", TokenHash: "h2", ExpiresAt: now.Add(time.Hour)},
	} {
		if err := store.CreateSession(ctx, s); err != nil {
			t.Fatal(err)
		}
	}
	n, err := m.PurgeExpired(ctx)
	if err != nil || n != 1 {
		t.Fatalf("PurgeExpired = %d, %v ; veut 1, nil", n, err)
	}
	if _, ok, _ := store.SessionByTokenHash(ctx, "h1"); ok {
		t.Error("la session expirée est toujours là")
	}
	if _, ok, _ := store.SessionByTokenHash(ctx, "h2"); !ok {
		t.Error("la session valide a été retirée")
	}
}

func TestHashToken(t *testing.T) {
	h := HashToken("secret-token")
	if h != HashToken("secret-token") {
		t.Error("HashToken n'est pas déterministe")
	}
	if h == HashToken("secret-token2") {
		t.Error("HashToken ne dépend pas de l'entrée")
	}
	if len(h) != 64 || strings.Trim(h, "0123456789abcdef") != "" {
		t.Errorf("HashToken = %q, veut 64 caractères hexadécimaux", h)
	}
	if strings.Contains(h, "secret-token") {
		t.Error("le hash contient le jeton en clair")
	}
}

func TestRandomToken_Distinct(t *testing.T) {
	a, err := RandomToken()
	if err != nil {
		t.Fatal(err)
	}
	b, err := RandomToken()
	if err != nil {
		t.Fatal(err)
	}
	if a == "" || a == b {
		t.Errorf("RandomToken = %q puis %q : deux jetons doivent différer", a, b)
	}
}
