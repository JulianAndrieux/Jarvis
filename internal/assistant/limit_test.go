package assistant

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/JulianAndrieux/Jarvis/internal/usagelimit"
)

// Pendant la limite d'usage de Claude, la réponse le dit en clair (avec
// l'heure de reprise) au lieu d'une erreur brute, et la pause est notée.
func TestService_UsageLimitGivesAReadableReply(t *testing.T) {
	reset := testNow.Add(2 * time.Hour)
	runner := &fakeRunner{script: func(ctx context.Context, req Request) (Reply, error) {
		return Reply{}, fmt.Errorf("session : %w", &usagelimit.Error{ResetAt: reset, Text: "You've hit your 5-hour limit · resets 6:40pm (Europe/Luxembourg) · out of usage credits"})
	}}
	svc, _ := newService(runner)
	svc.Limits = &usagelimit.Tracker{Now: func() time.Time { return testNow }}
	ctx := context.Background()
	conv, err := svc.Start(ctx, "bonjour")
	if err != nil {
		t.Fatal(err)
	}
	svc.Wait()
	got, _, _ := svc.Get(ctx, conv.ID)
	reply := got.Messages[len(got.Messages)-1]
	want := "Limite d'usage de Claude atteinte, de nouveau disponible vers " + usagelimit.Clock(reset.Add(2*time.Minute))
	if !reply.Limited || reply.Error != want {
		t.Errorf("reply = %+v, want Limited and %q", reply, want)
	}
	if strings.Contains(reply.Error, "claude code :") {
		t.Errorf("erreur brute : %q", reply.Error)
	}
	if u, ok := svc.Limits.Until(); !ok || !u.Equal(reset.Add(2*time.Minute)) {
		t.Errorf("tracker = %v, %v", u, ok)
	}
}
