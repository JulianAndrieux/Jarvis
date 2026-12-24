package pipeline

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/JulianAndrieux/Jarvis/internal/classify"
	"github.com/JulianAndrieux/Jarvis/internal/doctype"
	"github.com/JulianAndrieux/Jarvis/internal/llm"
	"github.com/JulianAndrieux/Jarvis/internal/triage"
	"github.com/JulianAndrieux/Jarvis/internal/vlm"
)

type countingRenderer struct{ calls atomic.Int32 }

func (r *countingRenderer) RenderPage(ctx context.Context, path string, page int, dpi int) ([]byte, error) {
	r.calls.Add(1)
	return []byte("png"), nil
}

// L'import en masse (« stocker et indexer ») n'appelle aucun modèle : seul
// le texte natif est extrait.
func TestPipeline_Index_NativeTextOnly_NoModelCalls(t *testing.T) {
	native := "Facture F-1 Acme - " + longEnoughText()
	renderer := &countingRenderer{}
	vlmClient := &vlm.FakeClient{}
	llmClient := &llm.FakeClient{}
	classifier := &classify.FakeClassifier{}
	p := Pipeline{
		TextExtractor: triage.FakeExtractor{Pages: []triage.PageText{
			{Page: 1, Text: native},
			{Page: 2, Text: ""},
		}},
		Renderer:   renderer,
		VLM:        vlmClient,
		LLM:        llmClient,
		Classifier: classifier,
		Registry:   doctype.NewDefaultRegistry(),
	}

	res, err := p.Index(context.Background(), "doc.pdf")
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Pages) != 1 || res.Pages[0].Page != 1 || res.Pages[0].Source != SourceNative {
		t.Fatalf("Pages = %+v, veut la page 1 native seule", res.Pages)
	}
	if res.SearchText != native {
		t.Fatalf("SearchText = %q", res.SearchText)
	}
	if len(res.Triage.Pages) != 2 {
		t.Fatalf("Triage non renseigné : %+v", res.Triage)
	}
	if len(vlmClient.Calls) != 0 || len(llmClient.Calls) != 0 || renderer.calls.Load() != 0 || classifier.GotText != "" {
		t.Fatalf("un modèle a été appelé : vlm=%d llm=%d rendu=%d classif=%q",
			len(vlmClient.Calls), len(llmClient.Calls), renderer.calls.Load(), classifier.GotText)
	}
	if got := PagesNeedingOCR(res); !reflect.DeepEqual(got, []int{2}) {
		t.Fatalf("PagesNeedingOCR = %v, veut [2]", got)
	}
}

func TestPagesNeedingOCR_AllNative(t *testing.T) {
	p := Pipeline{TextExtractor: triage.FakeExtractor{Pages: []triage.PageText{{Page: 1, Text: longEnoughText()}}}}
	res, err := p.Index(context.Background(), "doc.pdf")
	if err != nil {
		t.Fatal(err)
	}
	if got := PagesNeedingOCR(res); got != nil {
		t.Fatalf("PagesNeedingOCR = %v, veut nil", got)
	}
}

func TestPipeline_Index_TriageError(t *testing.T) {
	boom := errors.New("pdftotext boom")
	p := Pipeline{TextExtractor: triage.FakeExtractor{Err: boom}}
	_, err := p.Index(context.Background(), "doc.pdf")
	if !errors.Is(err, boom) || !strings.Contains(err.Error(), "doc.pdf") {
		t.Fatalf("err = %v", err)
	}
}
