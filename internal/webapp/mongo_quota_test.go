package webapp

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"go.mongodb.org/mongo-driver/v2/mongo"
)

func TestIsAtlasQuotaError(t *testing.T) {
	quota := mongo.CommandError{Code: 8000, Name: "AtlasError", Message: "you are over your space quota, using 512 MB of 512 MB"}
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{"commande", quota, true},
		{"écriture", mongo.WriteException{WriteErrors: []mongo.WriteError{{Code: 8000, Message: "you are over your space quota, using 512 MB of 512 MB"}}}, true},
		{"enveloppée", fmt.Errorf("upload original: %w", quota), true},
		{"texte seul", errors.New("(AtlasError) you are over your space quota"), true},
		{"8000 autre", mongo.CommandError{Code: 8000, Name: "AtlasError", Message: "bad auth : authentication failed"}, false},
		{"autre", errors.New("timeout"), false},
		{"nil", nil, false},
	}
	for _, c := range cases {
		if got := isAtlasQuotaError(c.err); got != c.want {
			t.Errorf("%s : isAtlasQuotaError = %v, veut %v", c.name, got, c.want)
		}
	}
}

func TestWrapQuota(t *testing.T) {
	quota := mongo.CommandError{Code: 8000, Name: "AtlasError", Message: "you are over your space quota"}
	err := wrapQuota(fmt.Errorf("create: %w", quota))
	if !errors.Is(err, ErrStorageFull) || !strings.Contains(err.Error(), "space quota") {
		t.Fatalf("wrapQuota = %v", err)
	}
	other := errors.New("timeout")
	if wrapQuota(other) != other {
		t.Fatal("une autre erreur doit être rendue telle quelle")
	}
	if wrapQuota(nil) != nil {
		t.Fatal("nil doit rester nil")
	}
}
