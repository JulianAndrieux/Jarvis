package cameras

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/JulianAndrieux/Jarvis/internal/httplimit"
)

// Une réponse démesurée de go2rtc est une erreur (audit SEC-14), même si un
// JSON valide tiendrait dans le début ; la borne par défaut accepte une
// réponse normale.
func TestList_ResponseTooLarge(t *testing.T) {
	c := fakeGo2rtc(t, func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"c210_30":{"x":"`+strings.Repeat("a", 2000)+`"}}`)
	})
	c.maxBody = 1024
	if _, err := c.List(context.Background()); !errors.Is(err, httplimit.ErrTooLarge) {
		t.Fatalf("erreur %v, attendu ErrTooLarge", err)
	}
	c.maxBody = 0
	got, err := c.List(context.Background())
	if err != nil || len(got) != 1 || got[0].Name != "c210_30" {
		t.Fatalf("borne par défaut : err=%v, %+v", err, got)
	}
}
