package main

import (
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/JulianAndrieux/Jarvis/internal/googleauth"
	"github.com/JulianAndrieux/Jarvis/internal/publicurl"
)

const testPublic = "https://jarvis.tail1234.ts.net"

func mustPublic(t *testing.T) publicurl.URL {
	t.Helper()
	u, err := publicurl.Parse(testPublic)
	if err != nil {
		t.Fatal(err)
	}
	return u
}

func TestSecureCookie(t *testing.T) {
	s, _, _ := newAuthServer(t)
	s.Public = mustPublic(t)

	r := httptest.NewRequest("GET", "http://jarvis.tail1234.ts.net/", nil)
	if !s.secureCookie(r) {
		t.Error("par l'hôte public (proxy TLS), le cookie doit être Secure")
	}
	r = httptest.NewRequest("GET", "http://127.0.0.1:8090/", nil)
	if s.secureCookie(r) {
		t.Error("en local sans TLS, pas de Secure (le cookie ne serait jamais renvoyé)")
	}
	r.TLS = &tls.ConnectionState{}
	if !s.secureCookie(r) {
		t.Error("une requête en TLS donne toujours Secure")
	}
}

func sessionCookieOf(t *testing.T, rec *httptest.ResponseRecorder) *http.Cookie {
	t.Helper()
	for _, c := range rec.Result().Cookies() {
		if c.Name == sessionCookie {
			return c
		}
	}
	t.Fatalf("aucun cookie de session (code %d, %s)", rec.Code, rec.Body.String())
	return nil
}

func TestLocalLogin_SessionCookieSecureViaPublicHost(t *testing.T) {
	s, _, _ := newAuthServer(t)
	s.Public = mustPublic(t)

	rec := httptest.NewRecorder()
	s.Routes().ServeHTTP(rec, httptest.NewRequest("GET", "http://jarvis.tail1234.ts.net/auth/local?token=jeton-de-secours", nil))
	if c := sessionCookieOf(t, rec); !c.Secure {
		t.Error("par l'hôte public, le cookie de session doit être Secure")
	}

	s.LocalLogin = NewLocalLogin("autre-jeton", time.Now(), time.Minute)
	rec = httptest.NewRecorder()
	s.Routes().ServeHTTP(rec, httptest.NewRequest("GET", "http://127.0.0.1:8090/auth/local?token=autre-jeton", nil))
	if c := sessionCookieOf(t, rec); c.Secure {
		t.Error("en local, comportement inchangé : pas de Secure")
	}
}

func authServerWithPublicOAuth(t *testing.T, tokenURL string) *Server {
	t.Helper()
	s, _, _ := newAuthServer(t)
	s.Public = mustPublic(t)
	s.OAuth = googleauth.Config{ClientID: "client-1", ClientSecret: "secret",
		RedirectURL: "http://127.0.0.1:8090/auth/callback", AuthURL: "https://accounts.example/auth", TokenURL: tokenURL}
	s.OAuthPublic = s.OAuth
	s.OAuthPublic.RedirectURL = s.Public.Callback()
	return s
}

func redirectURIOf(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	loc, err := url.Parse(rec.Header().Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	return loc.Query().Get("redirect_uri")
}

func TestAuthStart_UsesPublicRedirectForPublicHost(t *testing.T) {
	s := authServerWithPublicOAuth(t, "")
	rec := httptest.NewRecorder()
	s.Routes().ServeHTTP(rec, httptest.NewRequest("GET", "http://jarvis.tail1234.ts.net/auth/google", nil))
	if got := redirectURIOf(t, rec); got != testPublic+"/auth/callback" {
		t.Errorf("redirect_uri = %q, veut l'adresse publique", got)
	}
	for _, c := range rec.Result().Cookies() {
		if c.Name == oauthCookie && !c.Secure {
			t.Error("le cookie de la tentative doit être Secure par l'hôte public")
		}
	}

	rec = httptest.NewRecorder()
	s.Routes().ServeHTTP(rec, httptest.NewRequest("GET", "http://127.0.0.1:8090/auth/google", nil))
	if got := redirectURIOf(t, rec); got != "http://127.0.0.1:8090/auth/callback" {
		t.Errorf("redirect_uri = %q, veut l'adresse locale", got)
	}
}

// fakeIDToken : un jeton d'identité non signé (l'échange en direct sur TLS
// en tient lieu, cf. internal/googleauth).
func fakeIDToken(claims map[string]any) string {
	enc := base64.RawURLEncoding
	head := enc.EncodeToString([]byte(`{"alg":"none"}`))
	body, _ := json.Marshal(claims)
	return head + "." + enc.EncodeToString(body) + ".sig"
}

func TestAuthCallback_ExchangesWithSameRedirect(t *testing.T) {
	var gotRedirect string
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		gotRedirect = r.PostForm.Get("redirect_uri")
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"access_token":"at","token_type":"Bearer","id_token":%q}`, fakeIDToken(map[string]any{
			"iss": "https://accounts.google.com", "aud": "client-1", "sub": "g-1",
			"email": "julian@example.test", "email_verified": true, "exp": time.Now().Add(time.Hour).Unix(),
		}))
	}))
	defer provider.Close()
	s := authServerWithPublicOAuth(t, provider.URL)

	req := httptest.NewRequest("GET", "http://jarvis.tail1234.ts.net/auth/callback?state=st&code=c", nil)
	req.AddCookie(&http.Cookie{Name: oauthCookie, Value: "st|verif"})
	rec := httptest.NewRecorder()
	s.Routes().ServeHTTP(rec, req)
	if gotRedirect != testPublic+"/auth/callback" {
		t.Errorf("redirect_uri de l'échange = %q, veut celui du départ (Google l'exige)", gotRedirect)
	}
	if c := sessionCookieOf(t, rec); !c.Secure {
		t.Error("session ouverte par l'hôte public : cookie Secure attendu")
	}
}

func TestPublicURLRequiresAuth(t *testing.T) {
	u, err := checkPublicURL("", false)
	if err != nil || u.Enabled() {
		t.Errorf("vide : désactivé sans erreur (%+v, %v)", u, err)
	}
	_, err = checkPublicURL(testPublic, false)
	if err == nil || !strings.Contains(err.Error(), "authentification") {
		t.Errorf("sans authentification, l'adresse publique doit être refusée : %v", err)
	}
	if _, err := checkPublicURL("http://x.ts.net", true); err == nil || !strings.Contains(err.Error(), "https") {
		t.Errorf("adresse invalide : l'erreur de Parse attendue, reçu %v", err)
	}
	u, err = checkPublicURL(testPublic, true)
	if err != nil || !u.Matches("jarvis.tail1234.ts.net") {
		t.Errorf("avec authentification : %+v, %v", u, err)
	}
}

func TestRoutes_PublicOriginAccepted(t *testing.T) {
	s, mgr, _ := newAuthServer(t)
	s.Public = mustPublic(t)
	token := signIn(t, mgr, "julian@example.test")

	post := func(origin string) int {
		req := withSession(httptest.NewRequest("POST", "http://jarvis.tail1234.ts.net/tasks",
			strings.NewReader("title=Acheter+du+pain")), token)
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Origin", origin)
		rec := httptest.NewRecorder()
		s.Routes().ServeHTTP(rec, req)
		return rec.Code
	}
	if code := post(testPublic); code == http.StatusForbidden {
		t.Error("l'origine publique doit passer le contrôle d'origine")
	}
	if code := post("https://autre.ts.net"); code != http.StatusForbidden {
		t.Errorf("une autre origine : code %d, veut 403", code)
	}
}
