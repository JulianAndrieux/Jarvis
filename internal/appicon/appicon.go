// Package appicon dessine l'icône de Jarvis pour l'écran d'accueil d'un
// téléphone (application web installable) : un carré en dégradé — celui
// de la marque dans l'en-tête de l'application — et un « J » blanc tracé
// en rectangles, sans police ni fichier embarqué.
//
// Pas de coins arrondis ni de transparence : iOS arrondit lui-même et pose
// un fond noir sous les pixels transparents.
package appicon

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/png"
)

// MaxSize borne la taille d'un rendu : l'icône est servie sans session,
// une taille arbitraire ferait allouer n'importe quoi.
const MaxSize = 2048

var (
	from  = color.RGBA{0x4a, 0x5b, 0xdc, 0xff} // #4a5bdc
	to    = color.RGBA{0x9a, 0x5b, 0xd5, 0xff} // #9a5bd5
	white = color.RGBA{0xff, 0xff, 0xff, 0xff}
)

// glyph : les rectangles du J, en fractions de la taille (x0, y0, x1, y1).
var glyph = [][4]float64{
	{0.36, 0.20, 0.72, 0.30}, // barre du haut
	{0.54, 0.20, 0.66, 0.72}, // fût
	{0.30, 0.64, 0.66, 0.76}, // pied
	{0.30, 0.52, 0.42, 0.76}, // crochet
}

// StemCenter : un point au centre du fût du J (pour les tests).
func StemCenter(size int) (x, y int) {
	return int(0.60 * float64(size)), int(0.46 * float64(size))
}

// Render dessine l'icône en size×size pixels.
func Render(size int) (image.Image, error) {
	if size <= 0 || size > MaxSize {
		return nil, fmt.Errorf("appicon: taille %d hors de [1, %d]", size, MaxSize)
	}
	img := image.NewRGBA(image.Rect(0, 0, size, size))
	span := float64(2*size - 2)
	if span <= 0 {
		span = 1
	}
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			t := float64(x+y) / span // dégradé diagonal
			img.SetRGBA(x, y, color.RGBA{
				R: lerp(from.R, to.R, t), G: lerp(from.G, to.G, t), B: lerp(from.B, to.B, t), A: 0xff,
			})
		}
	}
	f := float64(size)
	for _, g := range glyph {
		x0, y0, x1, y1 := int(g[0]*f), int(g[1]*f), int(g[2]*f), int(g[3]*f)
		for y := y0; y < y1; y++ {
			for x := x0; x < x1; x++ {
				img.SetRGBA(x, y, white)
			}
		}
	}
	return img, nil
}

func lerp(a, b uint8, t float64) uint8 {
	return uint8(float64(a) + (float64(b)-float64(a))*t + 0.5)
}

// PNG rend l'icône encodée en PNG (octets identiques d'un appel à l'autre).
func PNG(size int) ([]byte, error) {
	img, err := Render(size)
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return nil, fmt.Errorf("appicon: encodage PNG : %w", err)
	}
	return buf.Bytes(), nil
}
