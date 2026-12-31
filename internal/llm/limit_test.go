package llm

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
	content := `{\"note\":\"` + strings.Repeat("x", 2000) + `\"}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"choices":[{"message":{"content":"`+content+`"}}]}`)
	}))
	defer srv.Close()

	c := HTTPClient{BaseURL: srv.URL, Model: "m", MaxResponseBytes: 1024}
	req := ExtractRequest{Page: 1, Text: "t", Prompt: "p", Schema: []byte(`{"type":"object"}`)}
	res, err := c.Extract(context.Background(), req)
	if !errors.Is(err, httplimit.ErrTooLarge) {
		t.Fatalf("erreur %v, attendu ErrTooLarge", err)
	}
	if res.JSON != nil {
		t.Fatalf("résultat rendu malgré l'erreur : %s", res.JSON)
	}

	c.MaxResponseBytes = 0
	res, err = c.Extract(context.Background(), req)
	if err != nil || len(res.JSON) < 2000 {
		t.Fatalf("borne par défaut : err=%v, %d octets", err, len(res.JSON))
	}
}
