package assistant

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/JulianAndrieux/Jarvis/internal/webapp"
)

// Ticket « Assistant : recherche et lecture web, sur autorisation par
// question » : le web n'est offert au modèle que pour une question où
// l'utilisateur l'a autorisé, jamais pour ce qui est automatique.

func webService(runner Runner, web bool) *Service {
	s, _ := newService(nil)
	s.Models = []ModelOption{{ID: ModelClaude, Label: "Claude", Runner: runner, Web: web}}
	return s
}

func TestAsk_WithoutWeb_RequestHasNoWeb(t *testing.T) {
	runner := okRunner()
	s := webService(runner, true)
	if _, err := s.Start(context.Background(), "bonjour"); err != nil {
		t.Fatal(err)
	}
	s.Wait()
	if req := runner.last(); req.Web || strings.Contains(req.System, WebNotice) {
		t.Errorf("web offert sans autorisation : web=%v", req.Web)
	}
}

func TestAsk_WithWeb_RequestHasWebAndNotice(t *testing.T) {
	runner := okRunner()
	s := webService(runner, true)
	conv, err := s.StartQuestion(context.Background(), Question{Text: "Taux de la BCE ?", Web: true})
	if err != nil {
		t.Fatal(err)
	}
	s.Wait()
	req := runner.last()
	if !req.Web || !strings.Contains(req.System, WebNotice) {
		t.Errorf("web=%v, notice présente=%v", req.Web, strings.Contains(req.System, WebNotice))
	}
	c, _, _ := s.Get(context.Background(), conv.ID)
	if len(c.Messages) != 2 || !c.Messages[0].Web || !c.Messages[1].Web {
		t.Errorf("messages = %+v", c.Messages)
	}
}

func TestAsk_WebIsPerQuestion(t *testing.T) {
	runner := okRunner()
	s := webService(runner, true)
	conv, err := s.StartQuestion(context.Background(), Question{Text: "q1", Web: true})
	if err != nil {
		t.Fatal(err)
	}
	s.Wait()
	if err := s.AskQuestion(context.Background(), conv.ID, Question{Text: "q2"}); err != nil {
		t.Fatal(err)
	}
	s.Wait()
	if req := runner.last(); req.Web || strings.Contains(req.System, WebNotice) {
		t.Error("le web d'une question précédente vaut pour la suivante")
	}
	c, _, _ := s.Get(context.Background(), conv.ID)
	if c.Messages[2].Web || c.Messages[3].Web {
		t.Errorf("seconde question marquée web : %+v", c.Messages[2:])
	}
}

func TestAsk_WebRefusedWhenModelHasNoWeb(t *testing.T) {
	for name, s := range map[string]*Service{
		"claude sans web": webService(okRunner(), false),
		"modèle local": func() *Service {
			s, _ := newService(nil)
			s.Models = []ModelOption{{ID: ModelLocalDocuments, Label: "Local", Local: true, Runner: okRunner()}}
			return s
		}(),
		"sans modèles": func() *Service { s, _ := newService(okRunner()); return s }(),
	} {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			if _, err := s.StartQuestion(ctx, Question{Text: "q", Web: true}); !errors.Is(err, ErrWebUnavailable) {
				t.Errorf("StartQuestion = %v", err)
			}
			if list, _ := s.List(ctx); len(list) != 0 {
				t.Errorf("conversation créée malgré le refus : %+v", list)
			}
			conv, err := s.Start(ctx, "q")
			if err != nil {
				t.Fatal(err)
			}
			s.Wait()
			if err := s.AskQuestion(ctx, conv.ID, Question{Text: "q2", Web: true}); !errors.Is(err, ErrWebUnavailable) {
				t.Errorf("AskQuestion = %v", err)
			}
			if c, _, _ := s.Get(ctx, conv.ID); len(c.Messages) != 2 {
				t.Errorf("question refusée ajoutée : %d messages", len(c.Messages))
			}
		})
	}
}

func TestWebAvailable(t *testing.T) {
	ctx := context.Background()
	if !webService(okRunner(), true).WebAvailable(ctx) {
		t.Error("Claude avec web : indisponible")
	}
	if webService(okRunner(), false).WebAvailable(ctx) {
		t.Error("Claude sans web : disponible")
	}
	if s, _ := newService(okRunner()); s.WebAvailable(ctx) {
		t.Error("sans modèles : disponible")
	}
}

func TestResume_NeverWeb(t *testing.T) {
	runner := okRunner()
	f := newAttachFixture(t, runner)
	f.svc.Models = []ModelOption{{ID: ModelClaude, Label: "Claude", Runner: runner, Web: true}}
	j := f.doc(t, "scan", webapp.StatusRunning)
	conv, err := f.svc.StartQuestion(context.Background(), Question{Text: "Résume ce scan", Attachments: []Attachment{att(j)}, Web: true})
	if err != nil {
		t.Fatal(err)
	}
	f.svc.Wait()
	if !runner.last().Web {
		t.Fatal("question avec web : pas de web")
	}
	j = f.finish(t, j, testNow.Add(time.Minute))
	f.clock.set(testNow.Add(2 * time.Minute))
	f.svc.DocumentFinished(j)
	f.svc.Wait()
	c := f.conv(t, conv.ID)
	if len(c.Messages) != 4 || !c.Messages[2].Auto {
		t.Fatalf("messages = %+v", c.Messages)
	}
	if runner.last().Web || c.Messages[3].Web {
		t.Error("la relance automatique a le web")
	}
}

func TestRunnerOnStep_RecordsWebSteps(t *testing.T) {
	var live []Step
	var s *Service
	runner := &fakeRunner{}
	runner.script = func(ctx context.Context, req Request) (Reply, error) {
		if req.OnStep == nil {
			return Reply{}, errors.New("OnStep absent")
		}
		req.OnStep(Step{Tool: "WebSearch", Summary: "« x »", Web: true})
		list, _ := s.List(ctx)
		for _, c := range list {
			full, _, _ := s.Get(ctx, c.ID)
			live = full.Live
		}
		return Reply{Text: "ok"}, nil
	}
	s = webService(runner, true)
	conv, err := s.StartQuestion(context.Background(), Question{Text: "q", Web: true})
	if err != nil {
		t.Fatal(err)
	}
	s.Wait()
	if len(live) != 1 || !live[0].Web {
		t.Errorf("étapes en cours = %+v", live)
	}
	c, _, _ := s.Get(context.Background(), conv.ID)
	if st := c.Messages[1].Steps; len(st) != 1 || st[0].Tool != "WebSearch" || !st[0].Web {
		t.Errorf("étapes = %+v", st)
	}
}

func TestWebNotice_AndDefaultInstructions(t *testing.T) {
	for _, want := range []string{"WebSearch", "WebFetch", "IBAN", "JAMAIS"} {
		if !strings.Contains(WebNotice, want) {
			t.Errorf("WebNotice sans %q", want)
		}
	}
	if !strings.Contains(DefaultInstructions, "{{date}}") || !strings.Contains(DefaultInstructions, "recherche web") {
		t.Error("consignes par défaut sans la règle du web")
	}
	if strings.Contains(DefaultInstructions, WebNotice) {
		t.Error("la notice du web est dans les consignes modifiables")
	}
}
