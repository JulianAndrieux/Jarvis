package vlm

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/JulianAndrieux/Jarvis/internal/httplimit"
)

// Une réponse démesurée du serveur est une erreur, jamais lue en entier
// (audit SEC-14) ; la borne par défaut accepte une réponse normale.
func TestHTTPClient_ResponseTooLarge(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"choices":[{"message":{"content":"`+strings.Repeat("x", 2000)+`"}}]}`)
	}))
	defer srv.Close()

	c := HTTPClient{BaseURL: srv.URL, Model: "m", MaxResponseBytes: 1024}
	res, err := c.ParsePage(context.Background(), PageImage{Page: 1, PNG: []byte("png")})
	if !errors.Is(err, httplimit.ErrTooLarge) {
		t.Fatalf("erreur %v, attendu ErrTooLarge", err)
	}
	if res.Markdown != "" {
		t.Fatalf("résultat rendu malgré l'erreur : %+v", res)
	}

	c.MaxResponseBytes = 0
	res, err = c.ParsePage(context.Background(), PageImage{Page: 1, PNG: []byte("png")})
	if err != nil || len(res.Markdown) != 2000 {
		t.Fatalf("borne par défaut : err=%v, %d caractères", err, len(res.Markdown))
	}
}
