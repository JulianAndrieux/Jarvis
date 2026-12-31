package agent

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

// Une réponse démesurée du serveur est une erreur (audit SEC-14), et la
// borne survit à WithTemperature.
func TestHTTPModel_ResponseTooLarge(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"`+strings.Repeat("x", 2000)+`"}}]}`)
	}))
	defer srv.Close()

	m := HTTPModel{BaseURL: srv.URL, Model: "m", MaxResponseBytes: 1024}
	msgs := []Message{{Role: "user", Content: "bonjour"}}
	if _, err := m.Chat(context.Background(), msgs, nil); !errors.Is(err, httplimit.ErrTooLarge) {
		t.Fatalf("erreur %v, attendu ErrTooLarge", err)
	}
	warm := m.WithTemperature(0.5)
	if _, err := warm.Chat(context.Background(), msgs, nil); !errors.Is(err, httplimit.ErrTooLarge) {
		t.Fatalf("après WithTemperature : erreur %v, attendu ErrTooLarge", err)
	}

	m.MaxResponseBytes = 0
	out, err := m.Chat(context.Background(), msgs, nil)
	if err != nil || len(out.Content) != 2000 {
		t.Fatalf("borne par défaut : err=%v, %d caractères", err, len(out.Content))
	}
}
