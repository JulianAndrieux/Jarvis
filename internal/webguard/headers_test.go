package webguard

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func assertFour(t *testing.T, label string, h http.Header) {
	t.Helper()
	want := map[string]string{
		"Content-Security-Policy": PageCSP,
		"X-Frame-Options":         "SAMEORIGIN",
		"X-Content-Type-Options":  "nosniff",
		"Referrer-Policy":         "same-origin",
	}
	for k, v := range want {
		if got := h.Get(k); got != v {
			t.Errorf("%s : %s = %q, veut %q", label, k, got, v)
		}
	}
}

func TestSecurityHeaders_SetsAllFour(t *testing.T) {
	h := SecurityHeaders(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, "ok")
	}))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/", nil))
	assertFour(t, "200", rec.Header())
	if rec.Body.String() != "ok" {
		t.Errorf("corps %q : le handler suivant n'a pas été appelé", rec.Body.String())
	}
}

func TestSecurityHeaders_OnErrorAndRedirect(t *testing.T) {
	for label, next := range map[string]http.HandlerFunc{
		"404": http.NotFound,
		"303": func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "/login", http.StatusSeeOther) },
	} {
		rec := httptest.NewRecorder()
		SecurityHeaders(next).ServeHTTP(rec, httptest.NewRequest("GET", "/x", nil))
		assertFour(t, label, rec.Header())
	}
}

func TestSecurityHeaders_HandlerCanTightenCSP(t *testing.T) {
	const strict = "default-src 'none'; " + FrameAncestors
	h := SecurityHeaders(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Security-Policy", strict)
	}))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/", nil))
	if v := rec.Header().Values("Content-Security-Policy"); len(v) != 1 || v[0] != strict {
		t.Errorf("CSP = %q, veut la seule CSP du handler", v)
	}
	if rec.Header().Get("X-Frame-Options") != "SAMEORIGIN" {
		t.Error("X-Frame-Options perdu")
	}
}

// directives découpe une CSP en directive → valeurs.
func directives(csp string) map[string][]string {
	out := map[string][]string{}
	for _, part := range strings.Split(csp, ";") {
		f := strings.Fields(part)
		if len(f) == 0 {
			continue
		}
		out[f[0]] = f[1:]
	}
	return out
}

// Audit SEC-02, CSP complète : aucun script inline ni eval, rien d'ailleurs.
func TestPageCSP_ForbidsInlineAndEval(t *testing.T) {
	d := directives(PageCSP)
	if got := strings.Join(d["default-src"], " "); got != "'self'" {
		t.Errorf("default-src = %q, veut 'self'", got)
	}
	if got := strings.Join(d["script-src"], " "); got != "'self'" {
		t.Errorf("script-src = %q, veut exactement 'self'", got)
	}
	if v, ok := d["object-src"]; ok {
		if got := strings.Join(v, " "); got != "'none'" && got != "'self'" {
			t.Errorf("object-src = %q", got)
		}
	}
	if got := strings.Join(d["base-uri"], " "); got != "'self'" {
		t.Errorf("base-uri = %q, veut 'self'", got)
	}
	if !strings.Contains(PageCSP, FrameAncestors) {
		t.Errorf("PageCSP sans %q", FrameAncestors)
	}
	for k, v := range d {
		for _, x := range v {
			if x == "*" || x == "http:" || x == "https:" || x == "blob:" || x == "'unsafe-eval'" {
				t.Errorf("%s autorise %q", k, x)
			}
			if k != "style-src" && x == "'unsafe-inline'" {
				t.Errorf("%s autorise 'unsafe-inline' (styles seulement)", k)
			}
			if strings.HasPrefix(x, "'nonce-") || strings.HasPrefix(x, "'sha") {
				t.Errorf("%s : %q — aucun script inline, même signé", k, x)
			}
		}
	}
}

func TestFrameAncestorsCSP_Constant(t *testing.T) {
	if FrameAncestors != "frame-ancestors 'self'" {
		t.Errorf("FrameAncestors = %q", FrameAncestors)
	}
}
