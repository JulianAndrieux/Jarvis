package accounts

import (
	"reflect"
	"testing"

	"go.mongodb.org/mongo-driver/v2/bson"
)

// Sans tag integration : une adresse est cherchée telle quelle (ses
// caractères spéciaux ne sont pas des motifs), sans tenir compte de la
// casse, et en entier (audit QUA-08).
func TestEmailFilter_LiteralAndCaseInsensitive(t *testing.T) {
	got := emailFilter("a.b+c@x.fr")
	want := bson.M{"email": bson.M{"$regex": `^a\.b\+c@x\.fr$`, "$options": "i"}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("emailFilter = %v, veut %v", got, want)
	}
}
