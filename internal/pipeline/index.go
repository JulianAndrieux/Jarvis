package pipeline

import (
	"context"
	"fmt"

	"github.com/JulianAndrieux/Jarvis/internal/parsing"
	"github.com/JulianAndrieux/Jarvis/internal/triage"
)

// Index n'exécute que le Triage : le texte natif de chaque page (pdftotext)
// devient cherchable, les pages sans texte fiable sont seulement comptées
// (PagesNeedingOCR). **Jamais de VLM ni de LLM** — c'est ce que garantit
// l'import en masse « stocker et indexer » : le traitement IA se lance
// ensuite à la demande (RunAuto).
func (p Pipeline) Index(ctx context.Context, path string) (Result, error) {
	nativePages, err := p.TextExtractor.ExtractPerPage(ctx, path)
	if err != nil {
		return Result{}, fmt.Errorf("pipeline: triage extract %s: %w", path, err)
	}
	thresholds := p.Thresholds
	if thresholds == (triage.Thresholds{}) {
		thresholds = triage.DefaultThresholds()
	}
	triageResult := triage.Score(nativePages, thresholds)
	merged := Merge(nativePages, triageResult, nil)
	pageTexts := make([]triage.PageText, len(merged))
	for i, m := range merged {
		pageTexts[i] = triage.PageText{Page: m.Page, Text: m.Text}
	}
	return Result{
		Path:       path,
		Triage:     triageResult,
		Pages:      merged,
		SearchText: concatPageTexts(pageTexts),
	}, nil
}

// PagesNeedingOCR liste les pages d'un résultat dont le texte natif n'est
// pas fiable (scans) : celles que seul le VLM saurait lire.
func PagesNeedingOCR(r Result) []int {
	return parsing.PagesNeedingParsing(r.Triage)
}
