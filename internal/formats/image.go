package formats

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"image"
	"image/color"
	_ "image/gif"
	"image/jpeg"
	_ "image/png"
	"os"
	"path/filepath"

	_ "golang.org/x/image/bmp"
	"golang.org/x/image/draw"
	_ "golang.org/x/image/tiff"
	_ "golang.org/x/image/webp"
)

// maxImagePixels : au-delà, l'image est refusée avant d'être décodée (un
// petit fichier peut annoncer des dimensions qui rempliraient la mémoire).
const maxImagePixels = 200_000_000

// nativeImage fait sans sips (Linux) ce que convertImage fait avec : une
// image normalisée en JPEG, posée sur une page PDF sans couche texte. Go
// décode tout sauf le HEIC, confié à heif-convert (libheif).
func (c *LocalConverter) nativeImage(ctx context.Context, work, src string) (jpg, pdf []byte, err error) {
	data, err := os.ReadFile(src)
	if err != nil {
		return nil, nil, fmt.Errorf("formats: read %s: %w", src, err)
	}
	orientation := jpegOrientation(data)
	if isHEIF(data) {
		bin := c.HeifConvert
		if bin == "" {
			bin = "heif-convert"
		}
		out := filepath.Join(work, "heif.jpg")
		if err := c.run(ctx, work, src, bin, "-q", "95", src, out); err != nil {
			return nil, nil, fmt.Errorf("formats: heic: %w", err)
		}
		if data, err = os.ReadFile(out); err != nil {
			return nil, nil, fmt.Errorf("formats: heic: %w", err)
		}
		// heif-convert a déjà redressé l'image.
		orientation = 1
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return nil, nil, fmt.Errorf("formats: image: %w", err)
	}
	if cfg.Width <= 0 || cfg.Height <= 0 || int64(cfg.Width)*int64(cfg.Height) > maxImagePixels {
		return nil, nil, fmt.Errorf("formats: image: dimensions refusées (%d x %d)", cfg.Width, cfg.Height)
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, nil, fmt.Errorf("formats: image: %w", err)
	}
	page := orient(fit(img, imageLongSidePx), orientation)
	var b bytes.Buffer
	if err := jpeg.Encode(&b, page, &jpeg.Options{Quality: 90}); err != nil {
		return nil, nil, fmt.Errorf("formats: jpeg: %w", err)
	}
	return b.Bytes(), jpegPDF(b.Bytes(), page.Bounds().Dx(), page.Bounds().Dy()), nil
}

// isHEIF reconnaît un conteneur ISO « ftyp » (HEIC, HEIF, AVIF).
func isHEIF(data []byte) bool {
	return len(data) > 12 && string(data[4:8]) == "ftyp"
}

// fit réduit img pour que son grand côté ne dépasse pas long (jamais
// d'agrandissement), sur fond blanc : le JPEG n'a pas de transparence.
func fit(img image.Image, long int) *image.RGBA {
	w, h := img.Bounds().Dx(), img.Bounds().Dy()
	if m := max(w, h); m > long {
		w, h = max(1, w*long/m), max(1, h*long/m)
	}
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.Draw(dst, dst.Bounds(), image.NewUniform(color.White), image.Point{}, draw.Src)
	draw.CatmullRom.Scale(dst, dst.Bounds(), img, img.Bounds(), draw.Over, nil)
	return dst
}

// orient applique l'orientation EXIF (1 à 8) : un téléphone enregistre la
// photo couchée et note dans quel sens la tourner.
func orient(src *image.RGBA, o int) *image.RGBA {
	if o < 2 || o > 8 {
		return src
	}
	w, h := src.Bounds().Dx(), src.Bounds().Dy()
	dw, dh := w, h
	if o >= 5 {
		dw, dh = h, w
	}
	dst := image.NewRGBA(image.Rect(0, 0, dw, dh))
	for y := range h {
		for x := range w {
			dx, dy := x, y
			switch o {
			case 2:
				dx = w - 1 - x
			case 3:
				dx, dy = w-1-x, h-1-y
			case 4:
				dy = h - 1 - y
			case 5:
				dx, dy = y, x
			case 6:
				dx, dy = h-1-y, x
			case 7:
				dx, dy = h-1-y, w-1-x
			case 8:
				dx, dy = y, w-1-x
			}
			dst.SetRGBA(dx, dy, src.RGBAAt(x, y))
		}
	}
	return dst
}

// jpegOrientation lit l'orientation EXIF d'un JPEG (1 : droite, ou
// information absente ou illisible).
func jpegOrientation(data []byte) int {
	if len(data) < 4 || data[0] != 0xFF || data[1] != 0xD8 {
		return 1
	}
	for i := 2; i+4 <= len(data) && data[i] == 0xFF; {
		marker, size := data[i+1], int(binary.BigEndian.Uint16(data[i+2:]))
		if marker == 0xDA || size < 2 || i+2+size > len(data) {
			return 1
		}
		if body := data[i+4 : i+2+size]; marker == 0xE1 && bytes.HasPrefix(body, []byte("Exif\x00\x00")) {
			return tiffOrientation(body[6:])
		}
		i += 2 + size
	}
	return 1
}

func tiffOrientation(t []byte) int {
	if len(t) < 8 {
		return 1
	}
	var bo binary.ByteOrder = binary.BigEndian
	if t[0] == 'I' {
		bo = binary.LittleEndian
	}
	off := int64(bo.Uint32(t[4:]))
	if off+2 > int64(len(t)) {
		return 1
	}
	n := int64(bo.Uint16(t[off:]))
	for e := off + 2; n > 0 && e+12 <= int64(len(t)); e, n = e+12, n-1 {
		if bo.Uint16(t[e:]) == 0x0112 {
			if o := int(bo.Uint16(t[e+8:])); o >= 1 && o <= 8 {
				return o
			}
			return 1
		}
	}
	return 1
}

// jpegPDF pose un JPEG couleur de w x h pixels sur une page PDF à sa
// taille (imageDPIValue), sans texte.
func jpegPDF(jpg []byte, w, h int) []byte {
	pw, ph := float64(w)*72/imageDPIValue, float64(h)*72/imageDPIValue
	content := fmt.Sprintf("q %.2f 0 0 %.2f 0 0 cm /Im0 Do Q", pw, ph)
	var b bytes.Buffer
	b.WriteString("%PDF-1.4\n")
	var offsets []int
	obj := func(head string, stream []byte) {
		offsets = append(offsets, b.Len())
		fmt.Fprintf(&b, "%d 0 obj\n%s\n", len(offsets), head)
		if stream != nil {
			b.WriteString("stream\n")
			b.Write(stream)
			b.WriteString("\nendstream\n")
		}
		b.WriteString("endobj\n")
	}
	obj("<< /Type /Catalog /Pages 2 0 R >>", nil)
	obj("<< /Type /Pages /Kids [3 0 R] /Count 1 >>", nil)
	obj(fmt.Sprintf("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 %.2f %.2f] /Resources << /XObject << /Im0 4 0 R >> >> /Contents 5 0 R >>", pw, ph), nil)
	obj(fmt.Sprintf("<< /Type /XObject /Subtype /Image /Width %d /Height %d /ColorSpace /DeviceRGB /BitsPerComponent 8 /Filter /DCTDecode /Length %d >>", w, h, len(jpg)), jpg)
	obj(fmt.Sprintf("<< /Length %d >>", len(content)), []byte(content))
	xref := b.Len()
	fmt.Fprintf(&b, "xref\n0 %d\n0000000000 65535 f \n", len(offsets)+1)
	for _, o := range offsets {
		fmt.Fprintf(&b, "%010d 00000 n \n", o)
	}
	fmt.Fprintf(&b, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(offsets)+1, xref)
	return b.Bytes()
}
