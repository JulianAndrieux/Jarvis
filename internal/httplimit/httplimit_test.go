package httplimit

import (
	"bytes"
	"errors"
	"io"
	"strings"
	"testing"
)

func TestReadAll_UnderLimit(t *testing.T) {
	got, err := ReadAll(strings.NewReader("0123456789"), 10)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "0123456789" {
		t.Fatalf("lu %q", got)
	}
}

func TestReadAll_OverLimit(t *testing.T) {
	got, err := ReadAll(strings.NewReader("0123456789A"), 10)
	if !errors.Is(err, ErrTooLarge) {
		t.Fatalf("erreur %v, attendu ErrTooLarge", err)
	}
	if got != nil {
		t.Fatalf("réponse tronquée rendue : %q", got)
	}
	if !strings.Contains(err.Error(), "plus de 10 octets") {
		t.Fatalf("message %q ne cite pas la limite", err)
	}
}

type endless struct{ n int64 }

func (e *endless) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = 'a'
	}
	e.n += int64(len(p))
	return len(p), nil
}

// Une réponse sans fin n'est pas lue en entier : au plus max+1 octets.
func TestReadAll_StopsReading(t *testing.T) {
	r := &endless{}
	if _, err := ReadAll(r, 1024); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("erreur %v", err)
	}
	if r.n > 1025 {
		t.Fatalf("%d octets lus, au plus 1025 attendus", r.n)
	}
}

type failing struct{}

var errBoom = errors.New("boom")

func (failing) Read([]byte) (int, error) { return 0, errBoom }

func TestReadAll_ReaderError(t *testing.T) {
	if _, err := ReadAll(io.MultiReader(bytes.NewReader([]byte("ab")), failing{}), 10); !errors.Is(err, errBoom) {
		t.Fatalf("erreur %v, attendu boom", err)
	}
}

func TestLimit_DefaultIs64MiB(t *testing.T) {
	if Limit(0) != 64<<20 || Limit(-1) != 64<<20 || Limit(5) != 5 {
		t.Fatalf("Limit : %d %d %d", Limit(0), Limit(-1), Limit(5))
	}
}

func TestMaxResponse_Is64MiB(t *testing.T) {
	if MaxResponse != 64<<20 {
		t.Fatalf("MaxResponse = %d", MaxResponse)
	}
}
