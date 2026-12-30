package sysmon

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
)

func rawDoc(t *testing.T, d bson.D) bson.Raw {
	t.Helper()
	b, err := bson.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	return bson.Raw(b)
}

func TestParseDBStats_AcceptsEveryNumericType(t *testing.T) {
	raw := rawDoc(t, bson.D{
		{Key: "db", Value: "jarvis"},
		{Key: "collections", Value: int32(12)},
		{Key: "objects", Value: int64(3456)},
		{Key: "dataSize", Value: float64(1.5e9)},
		{Key: "storageSize", Value: int64(900_000_000)},
		{Key: "indexSize", Value: int32(4096)},
		{Key: "fsUsedSize", Value: float64(2e11)},
		{Key: "fsTotalSize", Value: int64(5e11)},
	})
	got, err := ParseDBStats(raw)
	if err != nil {
		t.Fatal(err)
	}
	want := DBStats{Data: 1_500_000_000, Storage: 900_000_000, Index: 4096, Objects: 3456, Collections: 12, FSUsed: 2e11, FSTotal: 5e11}
	if got != want {
		t.Errorf("dbStats = %+v, veut %+v", got, want)
	}
	got, err = ParseDBStats(rawDoc(t, bson.D{{Key: "db", Value: "x"}}))
	if err != nil || got != (DBStats{}) {
		t.Errorf("champs absents : %+v, %v", got, err)
	}
	if _, err := ParseDBStats(bson.Raw{0x01}); err == nil {
		t.Error("document illisible : erreur attendue")
	}
}

func TestParseCollStats(t *testing.T) {
	raw := rawDoc(t, bson.D{
		{Key: "ns", Value: "jarvis.jobs_files.chunks"},
		{Key: "storageStats", Value: bson.D{
			{Key: "size", Value: int64(10_000)},
			{Key: "count", Value: int32(7)},
			{Key: "storageSize", Value: float64(8000)},
			{Key: "totalIndexSize", Value: int32(500)},
		}},
	})
	got, err := ParseCollStats(raw)
	if err != nil {
		t.Fatal(err)
	}
	want := CollectionSize{Name: "jobs_files.chunks", Data: 10_000, Count: 7, Storage: 8000, Index: 500}
	if got != want {
		t.Errorf("collStats = %+v, veut %+v", got, want)
	}
	if _, err := ParseCollStats(rawDoc(t, bson.D{{Key: "ns", Value: "a.b"}})); err == nil {
		t.Error("sans storageStats : erreur attendue")
	}
}

func TestTopCollections(t *testing.T) {
	cols := []CollectionSize{
		{Name: "a", Storage: 10, Index: 1},
		{Name: "b", Storage: 100, Index: 0},
		{Name: "c", Storage: 50, Index: 60},
		{Name: "d", Storage: 1, Index: 1, Data: 3, Count: 2},
		{Name: "e", Storage: 2, Index: 0, Data: 4, Count: 1},
	}
	got := TopCollections(cols, 3)
	if len(got) != 4 {
		t.Fatalf("collections = %+v", got)
	}
	if got[0].Name != "c" || got[1].Name != "b" || got[2].Name != "a" {
		t.Errorf("ordre = %+v", got)
	}
	other := got[3]
	if !other.Others || other.Name != "2 autres" || other.Storage != 3 || other.Index != 1 || other.Data != 7 || other.Count != 3 {
		t.Errorf("autres = %+v", other)
	}
	if got := TopCollections(cols[:2], 3); len(got) != 2 {
		t.Errorf("sous la limite : %+v", got)
	}
}

type countingSizer struct {
	calls atomic.Int32
	err   bool
}

func (c *countingSizer) Sizes(context.Context) ServerSizes {
	c.calls.Add(1)
	s := ServerSizes{Server: DBServer{Name: "local"}}
	if c.err {
		s.Err = "injoignable"
	}
	return s
}

func TestCachedSizer(t *testing.T) {
	clock := time.Now()
	inner := &countingSizer{}
	c := &CachedSizer{Sizer: inner, TTL: time.Minute, Now: func() time.Time { return clock }}
	ctx := context.Background()
	c.Sizes(ctx)
	c.Sizes(ctx)
	if n := inner.calls.Load(); n != 1 {
		t.Errorf("dans le TTL : %d appels, veut 1", n)
	}
	clock = clock.Add(2 * time.Minute)
	c.Sizes(ctx)
	if n := inner.calls.Load(); n != 2 {
		t.Errorf("après le TTL : %d appels, veut 2", n)
	}
	inner.err = true
	clock = clock.Add(2 * time.Minute)
	if s := c.Sizes(ctx); s.Err == "" {
		t.Error("l'erreur n'est pas rendue")
	}
	c.Sizes(ctx)
	if n := inner.calls.Load(); n != 4 {
		t.Errorf("un échec a été gardé en cache : %d appels, veut 4", n)
	}
}

func TestMongoSizer_WithoutClient(t *testing.T) {
	s := MongoSizer{Server: DBServer{Name: "Atlas", Role: "réplique"}}.Sizes(context.Background())
	if s.Err == "" || s.Server.Name != "Atlas" {
		t.Errorf("sans client : %+v", s)
	}
}

func TestFakeSizer(t *testing.T) {
	f := FakeSizer{Result: ServerSizes{Server: DBServer{Name: "x"}}}
	if f.Sizes(context.Background()).Server.Name != "x" {
		t.Error("FakeSizer")
	}
}
