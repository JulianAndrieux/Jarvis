package templates

import (
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestSparkline(t *testing.T) {
	if got := Sparkline(nil, 100, 200, 40); got != "" {
		t.Errorf("valeurs vides : %q", got)
	}
	got := Sparkline([]float64{0, 50, 100, 150, -5}, 100, 200, 40)
	pts := strings.Fields(got)
	if len(pts) != 5 {
		t.Fatalf("points = %q", got)
	}
	prevX := -1.0
	for _, p := range pts {
		xs, ys, ok := strings.Cut(p, ",")
		if !ok {
			t.Fatalf("point %q", p)
		}
		x, _ := strconv.ParseFloat(xs, 64)
		y, _ := strconv.ParseFloat(ys, 64)
		if x <= prevX {
			t.Errorf("x non croissants : %q", got)
		}
		prevX = x
		if y < 0 || y > 40 {
			t.Errorf("y hors du cadre : %q", got)
		}
	}
	if !strings.HasPrefix(got, "0.0,40.0") || !strings.Contains(got, "200.0,") {
		t.Errorf("bornes : %q", got)
	}
	// Un seul point : une ligne plate sur toute la largeur.
	if got := Sparkline([]float64{10}, 0, 200, 40); len(strings.Fields(got)) != 2 {
		t.Errorf("un point : %q", got)
	}
}

func TestPercentAndUsageClass(t *testing.T) {
	if Percent(1, 0) != 0 || Percent(50, 200) != 25 || Percent(300, 200) != 100 {
		t.Error("Percent")
	}
	for p, want := range map[float64]string{10: "", 85: "", 85.1: "warn", 95: "warn", 95.1: "bad", 100: "bad"} {
		if got := UsageClass(p); got != want {
			t.Errorf("UsageClass(%v) = %q, veut %q", p, got, want)
		}
	}
}

func TestRateAndDuration(t *testing.T) {
	for in, want := range map[float64]string{0: "0 o/s", 512: "512 o/s", 2048: "2 Ko/s", 1.2 * (1 << 20): "1,2 Mo/s", 3 * (1 << 30): "3,0 Go/s"} {
		if got := Rate(in); got != want {
			t.Errorf("Rate(%v) = %q, veut %q", in, got, want)
		}
	}
	for in, want := range map[time.Duration]string{
		30 * time.Second:             "30 s",
		12 * time.Minute:             "12 min",
		2*time.Hour + 5*time.Minute:  "2 h 5 min",
		3*24*time.Hour + 4*time.Hour: "3 j 4 h",
	} {
		if got := Duration(in); got != want {
			t.Errorf("Duration(%s) = %q, veut %q", in, got, want)
		}
	}
}

func TestHumanSize_LargeUnits(t *testing.T) {
	if got := HumanSize(3 << 30); got != "3,0 Go" {
		t.Errorf("Go : %q", got)
	}
	if got := HumanSize(2 << 40); got != "2,0 To" {
		t.Errorf("To : %q", got)
	}
}

func TestIsAdmin_Monitoring(t *testing.T) {
	if !isAdmin("monitoring") {
		t.Error("la supervision est une page de l'Admin")
	}
}
