package trading

import (
	"reflect"
	"testing"
	"time"
)

func TestWatch_Threshold(t *testing.T) {
	for _, c := range []struct {
		move, want float64
	}{
		{0, DefaultAlertMove},
		{-0.1, DefaultAlertMove},
		{0.07, 0.07},
	} {
		if got := (Watch{AlertMove: c.move}).Threshold(); got != c.want {
			t.Errorf("Watch{AlertMove: %v}.Threshold() = %v, want %v", c.move, got, c.want)
		}
	}
}

func TestSortWatches_RecentFirstThenSlug(t *testing.T) {
	old := time.Date(2026, 11, 1, 10, 0, 0, 0, time.UTC)
	recent := old.Add(time.Hour)
	ws := []Watch{
		{Slug: "zeta", AddedAt: recent},
		{Slug: "ancien", AddedAt: old},
		{Slug: "alpha", AddedAt: recent},
	}
	SortWatches(ws)
	var got []string
	for _, w := range ws {
		got = append(got, w.Slug)
	}
	if want := []string{"alpha", "zeta", "ancien"}; !reflect.DeepEqual(got, want) {
		t.Errorf("SortWatches = %v, want %v (most recent first, then slug)", got, want)
	}
}
