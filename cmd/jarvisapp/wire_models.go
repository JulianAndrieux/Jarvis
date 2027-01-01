package main

import (
	"context"
	"log"

	"github.com/JulianAndrieux/Jarvis/internal/gate"
	"github.com/JulianAndrieux/Jarvis/internal/models"
	"github.com/JulianAndrieux/Jarvis/internal/tenancy"
)

// newModelGate : la file des modèles locaux, partagée par les documents,
// les emails, la collecte et les tickets (jalons 26-27) — les modèles ne
// servent jamais deux travaux en même temps (cf. jalon 21 bis). Avec un
// fichier de profils (jalon 37), la file bascule les serveurs selon le
// travail.
func newModelGate(modelsFile string) (*gate.Gate, map[string][]models.Server, error) {
	g := gate.New(1)
	if modelsFile == "" {
		return g, nil, nil
	}
	mc, err := models.LoadConfig(modelsFile)
	if err != nil {
		return nil, nil, err
	}
	switcher := &models.Switcher{Config: mc, Runner: models.ProcessRunner{Binary: mc.Binary, LogDir: mc.LogDir}, Log: log.Printf}
	g.Switch = switcher.Use
	return g, mc.Profiles, nil
}

// warmDocumentModels : au démarrage, les modèles de documents (l'usage
// courant), à leur tour dans la file : jamais pendant un ticket.
func warmDocumentModels(g *gate.Gate) func(context.Context) {
	return func(ctx context.Context) {
		release, err := g.AcquireFair(ctx, gate.Documents, tenancy.Local)
		if err != nil {
			if ctx.Err() == nil {
				log.Printf("jarvisapp: modèles de documents : %v", err)
			}
			return
		}
		release()
		log.Printf("jarvisapp: modèles de documents prêts")
	}
}
