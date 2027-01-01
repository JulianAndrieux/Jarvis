package claudecode

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
)

// Ticket « Sécu sandbox-claude-jeton-oauth-substitue-hot » : le code d'un
// ticket peut réécrire les identifiants de la session enfermée ; un jeton
// bien formé d'un autre compte Anthropic ne doit jamais revenir sur l'hôte.

var (
	accA = oauthIdentity{Account: "acc-A", Organization: "org-A"}
	accB = oauthIdentity{Account: "acc-B", Organization: "org-B"}
)

// profiles : un faux profil OAuth qui rend ids[jeton] (erreur « 401 » pour un
// jeton inconnu) et note les jetons interrogés dans calls (si non nil).
func profiles(ids map[string]oauthIdentity, calls *[]string) profileFetcher {
	return func(_ context.Context, tok string) (oauthIdentity, error) {
		if calls != nil {
			*calls = append(*calls, tok)
		}
		id, ok := ids[tok]
		if !ok {
			return oauthIdentity{}, errors.New("401")
		}
		return id, nil
	}
}

// acceptAll : tout jeton est du compte A — les refus viennent d'ailleurs.
func acceptAll(context.Context, string) (oauthIdentity, error) { return accA, nil }

// stubProfiles remplace le profil OAuth réel le temps du test ; rend la
// liste des jetons interrogés.
func stubProfiles(t *testing.T, ids map[string]oauthIdentity) *[]string {
	t.Helper()
	calls := &[]string{}
	old := fetchOAuthProfile
	fetchOAuthProfile = profiles(ids, calls)
	t.Cleanup(func() { fetchOAuthProfile = old })
	return calls
}

// assertRefused : err non nil et hôte octet pour octet inchangé.
func assertRefused(t *testing.T, err error, host, want string) {
	t.Helper()
	if err == nil {
		t.Error("recopie acceptée")
	}
	if b, _ := os.ReadFile(host); string(b) != want {
		t.Errorf("hôte modifié : %s", b)
	}
}

// Reproduction de la faille : un jeton bien formé, à l'échéance plus
// tardive, mais d'un autre compte, n'est pas recopié.
func TestRenewToken_RejectsTokenOfAnotherAccount(t *testing.T) {
	host, sess := writeCreds(t, origCreds, sessCreds)
	err := renewToken(context.Background(), host, []byte(origCreds), sess, "", profiles(map[string]oauthIdentity{"a1": accA, "a2": accB}, nil))
	assertRefused(t, err, host, origCreds)
	if err != nil && !strings.Contains(err.Error(), "autre compte") {
		t.Errorf("err = %v, attendu « autre compte »", err)
	}
	if err != nil && (strings.Contains(err.Error(), "a2") || strings.Contains(err.Error(), "r2")) {
		t.Errorf("jeton dans l'erreur : %v", err)
	}
}

func TestRenewToken_RejectsOtherOrganization(t *testing.T) {
	host, sess := writeCreds(t, origCreds, sessCreds)
	err := renewToken(context.Background(), host, []byte(origCreds), sess, "",
		profiles(map[string]oauthIdentity{"a1": accA, "a2": {Account: "acc-A", Organization: "org-B"}}, nil))
	assertRefused(t, err, host, origCreds)
}

func TestRenewToken_FailsClosed(t *testing.T) {
	noOAuthState := filepath.Join(t.TempDir(), ".claude.json")
	os.WriteFile(noOAuthState, []byte(`{"userID":"u"}`), 0o600)
	for _, tc := range []struct {
		name  string
		ids   map[string]oauthIdentity
		state string
	}{
		{name: "profil du nouveau jeton en erreur", ids: map[string]oauthIdentity{"a1": accA}},
		{name: "compte attendu introuvable", ids: map[string]oauthIdentity{"a2": accA}},
		{name: "compte vide des deux côtés", ids: map[string]oauthIdentity{"a1": {}, "a2": {}}},
		{name: "état sans oauthAccount", ids: map[string]oauthIdentity{"a2": accA}, state: noOAuthState},
		{name: "état absent", ids: map[string]oauthIdentity{"a2": accA}, state: filepath.Join(t.TempDir(), "absent.json")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			host, sess := writeCreds(t, origCreds, sessCreds)
			err := renewToken(context.Background(), host, []byte(origCreds), sess, tc.state, profiles(tc.ids, nil))
			assertRefused(t, err, host, origCreds)
		})
	}
}

func TestRenewToken_ExpectedIdentityFromHostState(t *testing.T) {
	for _, tc := range []struct {
		name, account string
		ok            bool
	}{{"même compte", "acc-A", true}, {"autre compte", "acc-B", false}} {
		t.Run(tc.name, func(t *testing.T) {
			state := filepath.Join(t.TempDir(), ".claude.json")
			os.WriteFile(state, []byte(`{"userID":"u","oauthAccount":{"accountUuid":"`+tc.account+`","organizationUuid":"org-A","emailAddress":"x"}}`), 0o600)
			host, sess := writeCreds(t, origCreds, sessCreds)
			var calls []string
			err := renewToken(context.Background(), host, []byte(origCreds), sess, state, profiles(map[string]oauthIdentity{"a2": accA}, &calls))
			if !slices.Equal(calls, []string{"a2"}) {
				t.Errorf("jetons interrogés = %q, attendu [a2] seulement", calls)
			}
			if !tc.ok {
				assertRefused(t, err, host, origCreds)
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			b, _ := os.ReadFile(host)
			if o, _ := oauthOf(t, b); o["accessToken"] != "a2" {
				t.Errorf("jeton pas renouvelé : %s", b)
			}
		})
	}
}

// Un hôte sans claudeAiOauth n'en reçoit pas un de la session.
func TestRenewToken_HostWithoutOAuthGetsNone(t *testing.T) {
	const noOAuth = `{"mcpOAuth":{"k":"v"}}`
	host, sess := writeCreds(t, noOAuth, sessCreds)
	err := renewToken(context.Background(), host, []byte(noOAuth), sess, "", acceptAll)
	assertRefused(t, err, host, noOAuth)
}

// profileServer : un faux point d'accès de profil ; h reçoit la requête.
func profileServer(t *testing.T, h http.HandlerFunc) string {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return srv.URL + "/api/oauth/profile"
}

func TestHTTPProfileFetcher(t *testing.T) {
	t.Run("nominal", func(t *testing.T) {
		url := profileServer(t, func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodGet || r.URL.Path != "/api/oauth/profile" {
				t.Errorf("requête = %s %s", r.Method, r.URL.Path)
			}
			if got := r.Header.Get("Authorization"); got != "Bearer tok" {
				t.Errorf("Authorization = %q", got)
			}
			if got := r.Header.Get("anthropic-beta"); got != "oauth-2025-04-20" {
				t.Errorf("anthropic-beta = %q", got)
			}
			fmt.Fprint(w, `{"account":{"uuid":"u","email":"x"},"organization":{"uuid":"o"}}`)
		})
		id, err := httpProfileFetcher(url)(context.Background(), "tok")
		if err != nil || id != (oauthIdentity{Account: "u", Organization: "o"}) {
			t.Errorf("identité = %+v, %v", id, err)
		}
	})
	for name, h := range map[string]http.HandlerFunc{
		"401": func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusUnauthorized)
			fmt.Fprint(w, `{"account":{"uuid":"u"}}`)
		},
		"JSON invalide": func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, `{"account":`) },
		"compte absent": func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, `{"organization":{"uuid":"o"}}`) },
		"corps trop gros": func(w http.ResponseWriter, _ *http.Request) {
			fmt.Fprint(w, `{"account":{"uuid":"u"},"pad":"`+strings.Repeat("x", maxCredentialsSize)+`"}`)
		},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := httpProfileFetcher(profileServer(t, h))(context.Background(), "secret-tok")
			if err == nil {
				t.Fatal("accepté")
			}
			if strings.Contains(err.Error(), "secret-tok") {
				t.Errorf("jeton dans l'erreur : %v", err)
			}
		})
	}
	t.Run("redirection non suivie", func(t *testing.T) {
		var hit atomic.Bool
		other := profileServer(t, func(w http.ResponseWriter, _ *http.Request) {
			hit.Store(true)
			fmt.Fprint(w, `{"account":{"uuid":"u"},"organization":{"uuid":"o"}}`)
		})
		url := profileServer(t, func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, other, http.StatusFound)
		})
		if _, err := httpProfileFetcher(url)(context.Background(), "tok"); err == nil {
			t.Error("redirection acceptée")
		}
		if hit.Load() {
			t.Error("redirection suivie : le jeton est parti ailleurs")
		}
	})
}

// Le profil réel vise l'API d'Anthropic, en https.
func TestProfileURL(t *testing.T) {
	if profileURL != "https://api.anthropic.com/api/oauth/profile" {
		t.Errorf("profileURL = %q", profileURL)
	}
}
