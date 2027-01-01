package main

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"time"

	"github.com/JulianAndrieux/Jarvis/internal/collect"
	"github.com/JulianAndrieux/Jarvis/internal/gate"
	"github.com/JulianAndrieux/Jarvis/internal/llm"
	"github.com/JulianAndrieux/Jarvis/internal/news"
	"github.com/JulianAndrieux/Jarvis/internal/polymarket"
	"github.com/JulianAndrieux/Jarvis/internal/tenancy"
	"github.com/JulianAndrieux/Jarvis/internal/trading"
)

// newMarketClient : la lecture de Polymarket pour l'affichage (en cache),
// nil si --polymarket=false.
func newMarketClient(m marketFlags) *polymarket.CachedClient {
	if !m.Polymarket {
		return nil
	}
	return &polymarket.CachedClient{Client: &polymarket.HTTPClient{
		GammaURL: m.Gamma, ClobURL: m.Clob, DataURL: m.Data,
		HTTP: &http.Client{Timeout: 20 * time.Second},
	}}
}

// collectorDeps : ce dont la collecte des marchés a besoin.
type collectorDeps struct {
	Flags    marketFlags
	Store    collect.Store
	LLM      llm.HTTPClient
	LLMModel string
	Prompt   func() string
	Gate     *gate.Gate
	Watched  trading.Store
	WatchEnv string
}

// newCollector : prix à la minute et actualités des marchés (jalon 54).
func newCollector(d collectorDeps) (*collect.Collector, error) {
	m := d.Flags
	feeds, err := news.ParseFeedList(m.NewsFeeds)
	if err != nil {
		return nil, fmt.Errorf("--news-feeds : %w", err)
	}
	env := tenancy.EnvID(d.WatchEnv)
	c := &collect.Collector{
		Store: d.Store,
		// Sans cache : la collecte lit des plages, l'affichage des instantanés.
		Market:   &polymarket.HTTPClient{GammaURL: m.Gamma, ClobURL: m.Clob, DataURL: m.Data, HTTP: &http.Client{Timeout: 60 * time.Second}},
		Feeds:    &news.RSS{Feeds: feeds, HTTP: &http.Client{Timeout: 30 * time.Second}},
		Keywords: collect.LLMKeywords{LLM: d.LLM, Model: d.LLMModel, Prompt: d.Prompt},
		Acquire: func(ctx context.Context) (func(), error) {
			return d.Gate.AcquireFair(ctx, gate.Documents, env)
		},
		Tags: splitList(m.Tags), PerTag: m.PerTag, Backfill: m.Backfill,
		// Les marchés suivis de l'environnement de l'instance (celui du
		// dossier surveillé) deviennent des cibles : seul leur slug,
		// public, sert à la collecte.
		Watched: func(ctx context.Context) ([]trading.Watch, error) {
			return d.Watched.For(tenancy.System(env)).ListWatches(ctx)
		},
		Log: log.Printf,
	}
	if m.GDELTURL != "" {
		c.GDELT = &news.GDELT{BaseURL: m.GDELTURL, HTTP: &http.Client{Timeout: 60 * time.Second}}
	}
	return c, nil
}

// openCollectStore : les collections de la collecte (demande une vraie base).
func openCollectStore(f *appFlags, uri string) (*collect.MongoStore, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	s, err := collect.NewMongoStore(ctx, uri, f.Mongo.DB, f.Mongo.MarketDataPrefix)
	if err != nil {
		return nil, fmt.Errorf("collecte : %w", err)
	}
	return s, nil
}

// wireMarkets : onglet Marchés et collecte, posés sur le serveur. La
// collecte est lancée par lc.Go.
func wireMarkets(lc *lifecycle, srv *Server, f *appFlags, uri string, d collectorDeps) error {
	client := newMarketClient(f.Markets)
	if client == nil {
		return nil
	}
	srv.Market = client
	srv.Trading = d.Watched
	m := f.Markets
	log.Printf("jarvisapp: onglet Marchés actif (lecture seule de %s, %s et %s)", m.Gamma, m.Clob, m.Data)
	if !m.Collect {
		return nil
	}
	// Flux vérifiés avant d'ouvrir la base.
	feeds, err := news.ParseFeedList(m.NewsFeeds)
	if err != nil {
		return fmt.Errorf("--news-feeds : %w", err)
	}
	st, err := openCollectStore(f, uri)
	if err != nil {
		return err
	}
	d.Store, d.Flags = st, m
	c, err := newCollector(d)
	if err != nil {
		return err
	}
	srv.Collect, srv.Collector = st, c
	lc.Go("collecte", c.Run)
	log.Printf("jarvisapp: collecte des marchés active (%d flux, GDELT %s, catégories %s)", len(feeds), m.GDELTURL, m.Tags)
	return nil
}
