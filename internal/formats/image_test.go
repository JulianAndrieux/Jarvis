package formats

import (
	"bytes"
	"context"
	"encoding/binary"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// marked : w x h blanc, avec un coin haut-gauche rouge.
func marked(w, h int) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			c := color.RGBA{255, 255, 255, 255}
			if x < w/4 && y < h/4 {
				c = color.RGBA{255, 0, 0, 255}
			}
			img.SetRGBA(x, y, c)
		}
	}
	return img
}

func isRed(c color.Color) bool {
	r, g, _, _ := c.RGBA()
	return r > 0xC000 && g < 0x4000
}

// withOrientation insère un bloc EXIF minimal dans un JPEG.
func withOrientation(jpg []byte, o uint16) []byte {
	tiff := []byte("MM\x00\x2a\x00\x00\x00\x08\x00\x01\x01\x12\x00\x03\x00\x00\x00\x01")
	tiff = binary.BigEndian.AppendUint16(tiff, o)
	tiff = append(tiff, 0, 0, 0, 0, 0, 0)
	body := append([]byte("Exif\x00\x00"), tiff...)
	out := append([]byte{}, jpg[:2]...)
	out = append(out, 0xFF, 0xE1)
	out = binary.BigEndian.AppendUint16(out, uint16(len(body)+2))
	out = append(out, body...)
	return append(out, jpg[2:]...)
}

func convertNative(t *testing.T, name string, data []byte) (Rendition, error) {
	t.Helper()
	src := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(src, data, 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", t.TempDir()) // ni sips ni heif-convert
	return (&LocalConverter{}).Convert(context.Background(), Detect(name, data), src)
}

func TestNativeImage_PDFWithoutSips(t *testing.T) {
	var b bytes.Buffer
	png.Encode(&b, marked(3000, 1500))
	r, err := convertNative(t, "photo.png", b.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	// Grand côté ramené à 2400 px, soit 842.93 pt à 205 DPI.
	for _, want := range []string{"%PDF-", "/Width 2400 /Height 1200", "/MediaBox [0 0 842.93 421.46]", "%%EOF"} {
		if !strings.Contains(string(r.PDF), want) {
			t.Errorf("PDF lacks %q", want)
		}
	}
	if len(r.Preview) != 0 {
		t.Error("a PNG needs no preview")
	}
}

// Une photo de téléphone tenue debout : pixels couchés + orientation 6.
func TestNativeImage_AppliesPhoneOrientation(t *testing.T) {
	corner := map[uint16]image.Point{ // où doit se trouver le coin rouge
		1: {0, 0}, 2: {1, 0}, 3: {1, 1}, 4: {0, 1}, 5: {0, 0}, 6: {1, 0}, 7: {1, 1}, 8: {0, 1},
	}
	var b bytes.Buffer
	jpeg.Encode(&b, marked(80, 40), nil)
	for o, at := range corner {
		data := withOrientation(b.Bytes(), o)
		src := filepath.Join(t.TempDir(), "p.jpg")
		os.WriteFile(src, data, 0o644)
		jpg, _, err := (&LocalConverter{}).nativeImage(context.Background(), t.TempDir(), src)
		if err != nil {
			t.Fatal(err)
		}
		img, _, _ := image.Decode(bytes.NewReader(jpg))
		w, h := img.Bounds().Dx(), img.Bounds().Dy()
		if portrait := h > w; portrait != (o >= 5) {
			t.Errorf("orientation %d: %d x %d", o, w, h)
		}
		if !isRed(img.At(3+at.X*(w-7), 3+at.Y*(h-7))) {
			t.Errorf("orientation %d: red corner not at %v", o, at)
		}
	}
}

func TestNativeImage_ClearErrors(t *testing.T) {
	if _, err := convertNative(t, "casse.jpg", []byte("\xff\xd8\xff\xe1\x00")); err == nil {
		t.Error("broken image accepted")
	}
	if _, err := convertNative(t, "a.heic", []byte("\x00\x00\x00\x18ftypheic\x00\x00\x00\x00mif1heic")); err == nil || !strings.Contains(err.Error(), "heif-convert") {
		t.Errorf("HEIC without decoder: %v, want the missing tool named", err)
	}
	// Dimensions énormes annoncées par un petit fichier : refusées avant
	// le décodage.
	var b bytes.Buffer
	png.Encode(&b, marked(4, 4))
	huge := b.Bytes()
	binary.BigEndian.PutUint32(huge[16:], 60000)
	binary.BigEndian.PutUint32(huge[20:], 60000)
	if _, err := convertNative(t, "bombe.png", huge); err == nil {
		t.Error("huge image accepted")
	}
}
