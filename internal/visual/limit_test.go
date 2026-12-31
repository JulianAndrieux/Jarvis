package visual

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/JulianAndrieux/Jarvis/internal/httplimit"
)

// Une réponse démesurée du modèle de vision est une erreur, pas un verdict
// (audit SEC-14) ; la borne par défaut accepte une réponse normale.
func TestVisionJudge_ResponseTooLarge(t *testing.T) {
	reply := `{"verdict": "acceptable", "summary": "` + strings.Repeat("x", 2000) + `", "issues": []}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"message": map[string]any{"role": "assistant", "content": reply}}}})
		w.Write(b)
	}))
	defer srv.Close()

	req := JudgeRequest{Title: "t", Captures: []Capture{{Page: "/", Before: []byte("a"), After: []byte("b")}}}
	j := VisionJudge{BaseURL: srv.URL + "/v1", Model: "devstral", MaxResponseBytes: 1024}
	res, err := j.Judge(context.Background(), req)
	if !errors.Is(err, httplimit.ErrTooLarge) {
		t.Fatalf("erreur %v, attendu ErrTooLarge", err)
	}
	if res.Approved || res.Summary != "" {
		t.Fatalf("verdict rendu malgré l'erreur : %+v", res)
	}

	j.MaxResponseBytes = 0
	if res, err := j.Judge(context.Background(), req); err != nil || !res.Approved {
		t.Fatalf("borne par défaut : err=%v, %+v", err, res.Approved)
	}
}
