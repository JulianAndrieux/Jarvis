package appicon

import (
	"bytes"
	"image/color"
	"image/png"
	"testing"
)

func TestRender_Size(t *testing.T) {
	for _, n := range []int{180, 192, 512} {
		img, err := Render(n)
		if err != nil {
			t.Fatalf("Render(%d) : %v", n, err)
		}
		if b := img.Bounds(); b.Min.X != 0 || b.Min.Y != 0 || b.Dx() != n || b.Dy() != n {
			t.Errorf("Render(%d) : bornes %v", n, b)
		}
	}
}

func TestRender_RejectsBadSize(t *testing.T) {
	for _, n := range []int{0, -1, MaxSize + 1} {
		if _, err := Render(n); err == nil {
			t.Errorf("Render(%d) doit échouer", n)
		}
	}
}

func isWhite(c color.Color) bool {
	r, g, b, a := c.RGBA()
	return r == 0xffff && g == 0xffff && b == 0xffff && a == 0xffff
}

func TestRender_OpaqueCornersAndWhiteGlyph(t *testing.T) {
	const n = 180
	img, err := Render(n)
	if err != nil {
		t.Fatal(err)
	}
	// iOS pose un fond noir sous la transparence : aucun pixel transparent.
	for _, p := range [][2]int{{0, 0}, {n - 1, 0}, {0, n - 1}, {n - 1, n - 1}} {
		if _, _, _, a := img.At(p[0], p[1]).RGBA(); a != 0xffff {
			t.Errorf("coin %v non opaque", p)
		}
		if isWhite(img.At(p[0], p[1])) {
			t.Errorf("coin %v blanc : le fond doit être le dégradé", p)
		}
	}
	// Centre de la barre verticale du J.
	x, y := StemCenter(n)
	if !isWhite(img.At(x, y)) {
		t.Errorf("le pixel (%d,%d) doit appartenir au J blanc, reçu %v", x, y, img.At(x, y))
	}
}

func TestPNG_Decodes(t *testing.T) {
	b, err := PNG(192)
	if err != nil {
		t.Fatal(err)
	}
	img, err := png.Decode(bytes.NewReader(b))
	if err != nil {
		t.Fatalf("PNG illisible : %v", err)
	}
	if img.Bounds().Dx() != 192 || img.Bounds().Dy() != 192 {
		t.Errorf("taille %v", img.Bounds())
	}
}

func TestPNG_Deterministic(t *testing.T) {
	a, err := PNG(180)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := PNG(180)
	if !bytes.Equal(a, b) {
		t.Error("deux rendus doivent donner les mêmes octets")
	}
}
