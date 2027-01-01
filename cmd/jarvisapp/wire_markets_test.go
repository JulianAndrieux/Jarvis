package main

import (
	"context"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/JulianAndrieux/Jarvis/internal/collect"
	"github.com/JulianAndrieux/Jarvis/internal/gate"
	"github.com/JulianAndrieux/Jarvis/internal/news"
	"github.com/JulianAndrieux/Jarvis/internal/polymarket"
	"github.com/JulianAndrieux/Jarvis/internal/tenancy"
	"github.com/JulianAndrieux/Jarvis/internal/trading"
)

func TestNewMarketClient(t *testing.T) {
	if newMarketClient(marketFlags{}) != nil {
		t.Error("client malgré --polymarket=false")
	}
	c := newMarketClient(marketFlags{Polymarket: true, Gamma: "g", Clob: "c", Data: "d"})
	h, ok := c.Client.(*polymarket.HTTPClient)
	if !ok || h.GammaURL != "g" || h.ClobURL != "c" || h.DataURL != "d" {
		t.Errorf("%#v", c.Client)
	}
}

func TestNewCollector(t *testing.T) {
	watched := trading.NewFakeStore()
	ctx := context.Background()
	if err := watched.For(tenancy.System("maison")).AddWatch(ctx, trading.Watch{Slug: "ici", AddedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if err := watched.For(tenancy.System("ailleurs")).AddWatch(ctx, trading.Watch{Slug: "la-bas", AddedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	d := collectorDeps{
		Flags: marketFlags{NewsFeeds: "Fed=https://example.org/feed", Tags: "crypto, politics", PerTag: 3, Backfill: time.Hour},
		Store: collect.NewFakeStore(), Gate: gate.New(1), Watched: watched, WatchEnv: "maison",
	}
	c, err := newCollector(d)
	if err != nil {
		t.Fatal(err)
	}
	if c.GDELT != nil {
		t.Error("GDELT sans adresse")
	}
	if !reflect.DeepEqual(c.Tags, []string{"crypto", "politics"}) || c.PerTag != 3 || c.Backfill != time.Hour {
		t.Errorf("réglages : %v %d %s", c.Tags, c.PerTag, c.Backfill)
	}
	if rss, ok := c.Feeds.(*news.RSS); !ok || len(rss.Feeds) != 1 {
		t.Errorf("flux : %#v", c.Feeds)
	}
	ws, err := c.Watched(ctx)
	if err != nil || len(ws) != 1 || ws[0].Slug != "ici" {
		t.Errorf("marchés suivis : %v %v", ws, err)
	}

	d.Flags.GDELTURL = "https://gdelt.example"
	if c, _ := newCollector(d); c.GDELT == nil {
		t.Error("GDELT absent")
	}

	d.Flags.NewsFeeds = "pas une liste"
	if _, err := newCollector(d); err == nil || !strings.HasPrefix(err.Error(), "--news-feeds : ") {
		t.Errorf("flux invalides : %v", err)
	}
}
