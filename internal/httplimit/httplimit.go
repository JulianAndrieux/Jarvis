// Package httplimit borne la lecture des réponses HTTP des services locaux
// (llama.cpp, go2rtc) : une réponse démesurée est une erreur, jamais une
// lecture tronquée en silence ni une mémoire remplie (audit SEC-14).
package httplimit

import (
	"errors"
	"fmt"
	"io"
)

// MaxResponse : la borne par défaut, 64 Mo.
const MaxResponse int64 = 64 << 20

// ErrTooLarge : la réponse dépasse la borne.
var ErrTooLarge = errors.New("réponse trop grande")

// Limit rend max s'il est positif, sinon MaxResponse.
func Limit(max int64) int64 {
	if max > 0 {
		return max
	}
	return MaxResponse
}

// ReadAll lit au plus Limit(max) octets de r. Au-delà, il rend une erreur
// qui enveloppe ErrTooLarge (il lit max+1 octets pour le savoir, pas plus).
func ReadAll(r io.Reader, max int64) ([]byte, error) {
	max = Limit(max)
	b, err := io.ReadAll(io.LimitReader(r, max+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > max {
		return nil, fmt.Errorf("%w : plus de %d octets", ErrTooLarge, max)
	}
	return b, nil
}
