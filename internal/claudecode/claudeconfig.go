package claudecode

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Ticket « Sécu sandbox-claude-config-liste-noire-incomp » : une session
// enfermée ne voit pas le dossier de configuration de Claude de l'hôte
// (~/.claude, $CLAUDE_CONFIG_DIR, ~/.claude.json — masqués). Elle travaille
// dans un CLAUDE_CONFIG_DIR jetable qui ne contient qu'une copie des
// identifiants et du fichier d'état ; après la session, seul le jeton OAuth
// renouvelé revient sur l'hôte, validé, et le dossier est supprimé. Une
// liste blanche, donc : rien de ce que le code d'un ticket écrit sous ce
// dossier (consignes, mémoire, transcriptions, scripts) ne survit.
//
// Ticket « Sécu sandbox-claude-jeton-oauth-substitue-hot » : le jeton ne
// revient que s'il désigne le même compte et la même organisation que celui
// de l'hôte — identité attendue lue hors du bac à sable (état de l'hôte, ou
// profil OAuth du jeton d'origine), comparée au profil OAuth du nouveau
// jeton ; tout doute est un refus.

// maxCredentialsSize : taille maximale lue d'un fichier d'identifiants.
const maxCredentialsSize = 1 << 20

// errHostCredentialsChanged : les identifiants de l'hôte ont changé pendant
// la session (un autre Claude a renouvelé le jeton) — la version de l'hôte
// est gardée.
var errHostCredentialsChanged = errors.New("identifiants de l'hôte modifiés pendant la session")

// credMu sérialise les recopies de jeton des sessions de Jarvis.
var credMu sync.Mutex

// sessionConfig : le CLAUDE_CONFIG_DIR jetable d'une session enfermée.
type sessionConfig struct {
	Dir      string // dossier jetable (0700)
	hostRoot string // $CLAUDE_CONFIG_DIR absolu, sinon ~/.claude
	original []byte // .credentials.json de l'hôte au départ (nil : absent)
	// hostState : le fichier d'état de l'hôte copié (jamais sous Dir) —
	// source de l'identité attendue du jeton.
	hostState string
}

// oauthIdentity : le compte et l'organisation Anthropic d'un jeton OAuth.
type oauthIdentity struct{ Account, Organization string }

// profileFetcher : l'identité du compte d'un accessToken.
type profileFetcher func(ctx context.Context, accessToken string) (oauthIdentity, error)

// profileURL : le profil OAuth d'Anthropic (exception 5 de CLAUDE.md : le
// jeton seul y part, comme pour Claude Code lui-même).
const profileURL = "https://api.anthropic.com/api/oauth/profile"

// fetchOAuthProfile : le profil réel ; remplacé dans les tests.
var fetchOAuthProfile profileFetcher = httpProfileFetcher(profileURL)

// errForeignToken : le jeton de la session n'est pas du compte de l'hôte.
var errForeignToken = errors.New("identifiants de la session : jeton d'un autre compte ou d'une autre organisation")

// httpProfileFetcher interroge url avec le jeton : GET, redirections jamais
// suivies (le jeton ne part nulle part ailleurs), statut 200 exigé, corps
// borné, account.uuid exigé. Les erreurs ne contiennent jamais le jeton.
func httpProfileFetcher(url string) profileFetcher {
	client := &http.Client{
		Timeout:       10 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	return func(ctx context.Context, accessToken string) (oauthIdentity, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		if err != nil {
			return oauthIdentity{}, fmt.Errorf("profil OAuth : %w", err)
		}
		req.Header.Set("Authorization", "Bearer "+accessToken)
		req.Header.Set("anthropic-beta", "oauth-2025-04-20")
		resp, err := client.Do(req)
		if err != nil {
			return oauthIdentity{}, errors.New("profil OAuth : requête en échec")
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return oauthIdentity{}, fmt.Errorf("profil OAuth : statut %d", resp.StatusCode)
		}
		body, err := io.ReadAll(io.LimitReader(resp.Body, maxCredentialsSize+1))
		if err != nil {
			return oauthIdentity{}, errors.New("profil OAuth : lecture en échec")
		}
		if len(body) > maxCredentialsSize {
			return oauthIdentity{}, fmt.Errorf("profil OAuth : plus de %d octets", maxCredentialsSize)
		}
		var p struct {
			Account struct {
				UUID string `json:"uuid"`
			} `json:"account"`
			Organization struct {
				UUID string `json:"uuid"`
			} `json:"organization"`
		}
		if err := json.Unmarshal(body, &p); err != nil {
			return oauthIdentity{}, errors.New("profil OAuth : réponse illisible")
		}
		if p.Account.UUID == "" {
			return oauthIdentity{}, errors.New("profil OAuth : compte absent")
		}
		return oauthIdentity{Account: p.Account.UUID, Organization: p.Organization.UUID}, nil
	}
}

// hostIdentity : le compte noté dans le fichier d'état de l'hôte
// (oauthAccount) ; ok seulement si accountUuid est non vide.
func hostIdentity(state string) (oauthIdentity, bool) {
	if state == "" {
		return oauthIdentity{}, false
	}
	data, err := readBounded(state)
	if err != nil {
		return oauthIdentity{}, false
	}
	var st struct {
		OAuthAccount struct {
			AccountUUID      string `json:"accountUuid"`
			OrganizationUUID string `json:"organizationUuid"`
		} `json:"oauthAccount"`
	}
	if json.Unmarshal(data, &st) != nil || st.OAuthAccount.AccountUUID == "" {
		return oauthIdentity{}, false
	}
	return oauthIdentity{Account: st.OAuthAccount.AccountUUID, Organization: st.OAuthAccount.OrganizationUUID}, true
}

// hostConfigRoot : le dossier de configuration de Claude de l'hôte.
func hostConfigRoot(home string) string {
	if cfg := os.Getenv("CLAUDE_CONFIG_DIR"); filepath.IsAbs(cfg) {
		return cfg
	}
	return filepath.Join(home, ".claude")
}

// readBounded lit p, refusé au-delà de maxCredentialsSize.
func readBounded(p string) ([]byte, error) {
	f, err := os.Open(p)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, maxCredentialsSize+1))
	if err != nil {
		return nil, err
	}
	if len(b) > maxCredentialsSize {
		return nil, fmt.Errorf("%s : plus de %d octets", p, maxCredentialsSize)
	}
	return b, nil
}

// newSessionConfig crée le dossier jetable d'une session : une copie des
// identifiants de l'hôte (s'il en a) et de son fichier d'état (repli
// .config.json). En cas d'erreur, rien ne reste.
func newSessionConfig(home string) (s sessionConfig, err error) {
	s.hostRoot = hostConfigRoot(home)
	s.Dir, err = os.MkdirTemp("", "jarvis-claude-config-")
	if err != nil {
		return sessionConfig{}, fmt.Errorf("dossier de configuration jetable : %w", err)
	}
	defer func() {
		if err != nil {
			os.RemoveAll(s.Dir)
			s = sessionConfig{}
		}
	}()
	creds, err := readBounded(filepath.Join(s.hostRoot, ".credentials.json"))
	switch {
	case err == nil:
		if err = os.WriteFile(filepath.Join(s.Dir, ".credentials.json"), creds, 0o600); err != nil {
			return s, fmt.Errorf("copie des identifiants de Claude : %w", err)
		}
		s.original = creds
	case errors.Is(err, os.ErrNotExist):
		err = nil // ANTHROPIC_API_KEY, ou pas encore connecté
	default:
		return s, fmt.Errorf("identifiants de Claude : %w", err)
	}
	states := []string{filepath.Join(home, ".claude.json"), filepath.Join(s.hostRoot, ".config.json")}
	if os.Getenv("CLAUDE_CONFIG_DIR") == s.hostRoot {
		states[0] = filepath.Join(s.hostRoot, ".claude.json")
	}
	for _, src := range states {
		data, rerr := readBounded(src)
		if errors.Is(rerr, os.ErrNotExist) {
			continue
		}
		if rerr != nil {
			return s, fmt.Errorf("état de Claude : %w", rerr)
		}
		if err = os.WriteFile(filepath.Join(s.Dir, ".claude.json"), data, 0o600); err != nil {
			return s, fmt.Errorf("copie de l'état de Claude : %w", err)
		}
		s.hostState = src
		break
	}
	return s, nil
}

// Finish recopie le jeton OAuth renouvelé vers l'hôte (s'il est valide) puis
// supprime le dossier jetable. Sans dossier : rien.
func (s sessionConfig) Finish(ctx context.Context) {
	if s.Dir == "" {
		return
	}
	if s.original != nil {
		// Le contexte de la session peut avoir expiré : un délai à part,
		// pour ne pas refuser une recopie légitime.
		rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
		err := renewToken(rctx, filepath.Join(s.hostRoot, ".credentials.json"), s.original, filepath.Join(s.Dir, ".credentials.json"), s.hostState, fetchOAuthProfile)
		cancel()
		if err != nil {
			slog.WarnContext(ctx, "claude code : jeton renouvelé non recopié", "err", err)
		}
	}
	os.RemoveAll(s.Dir)
}

// oauthToken : les champs exigés du jeton OAuth de Claude.
type oauthToken struct {
	AccessToken  string   `json:"accessToken"`
	RefreshToken string   `json:"refreshToken"`
	ExpiresAt    *float64 `json:"expiresAt"`
}

// parseOAuth : les clés de premier niveau de data et son claudeAiOauth
// (required : absent refusé).
func parseOAuth(data []byte, required bool) (map[string]json.RawMessage, json.RawMessage, *oauthToken, error) {
	var top map[string]json.RawMessage
	if err := json.Unmarshal(data, &top); err != nil {
		return nil, nil, nil, fmt.Errorf("identifiants illisibles : %w", err)
	}
	raw, ok := top["claudeAiOauth"]
	if !ok {
		if required {
			return nil, nil, nil, errors.New("claudeAiOauth absent")
		}
		return top, nil, nil, nil
	}
	var obj map[string]json.RawMessage
	var tok oauthToken
	if err := json.Unmarshal(raw, &obj); err != nil || obj == nil {
		return nil, nil, nil, errors.New("claudeAiOauth n'est pas un objet")
	}
	if err := json.Unmarshal(raw, &tok); err != nil {
		return nil, nil, nil, fmt.Errorf("claudeAiOauth : %w", err)
	}
	if tok.AccessToken == "" || tok.RefreshToken == "" || tok.ExpiresAt == nil || *tok.ExpiresAt <= 0 {
		return nil, nil, nil, errors.New("claudeAiOauth incomplet")
	}
	return top, raw, &tok, nil
}

// renewToken recopie dans host le claudeAiOauth du fichier session, et lui
// seul : JSON lu dans une taille bornée et validé, échéance qui n'a pas
// reculé, même compte et même organisation que l'hôte (sinon
// errForeignToken ; identité attendue tirée de hostState, sinon du profil du
// jeton d'origine ; tout échec est un refus), host inchangé depuis original
// (sinon errHostCredentialsChanged, contrôlé en dernier, après les appels
// réseau), écriture atomique en 0600. Les autres clés de host sont gardées,
// celles de la session ignorées. original nil (pas d'identifiants sur
// l'hôte) : rien ; original sans claudeAiOauth : refus.
func renewToken(ctx context.Context, host string, original []byte, session, hostState string, fetch profileFetcher) error {
	if original == nil {
		return nil
	}
	credMu.Lock()
	defer credMu.Unlock()
	sess, err := readBounded(session)
	if err != nil {
		return err
	}
	if bytes.Equal(sess, original) {
		return nil
	}
	top, _, oldTok, err := parseOAuth(original, false)
	if err != nil {
		return fmt.Errorf("identifiants de l'hôte : %w", err)
	}
	_, raw, newTok, err := parseOAuth(sess, true)
	if err != nil {
		return fmt.Errorf("identifiants de la session : %w", err)
	}
	if oldTok == nil {
		return errors.New("pas de jeton OAuth sur l'hôte : rien à renouveler")
	}
	if *newTok.ExpiresAt < *oldTok.ExpiresAt {
		return errors.New("identifiants de la session : échéance antérieure à celle de l'hôte")
	}
	want, ok := hostIdentity(hostState)
	if !ok {
		if want, err = fetch(ctx, oldTok.AccessToken); err != nil {
			return fmt.Errorf("compte attendu inconnu : %w", err)
		}
	}
	got, err := fetch(ctx, newTok.AccessToken)
	if err != nil {
		return fmt.Errorf("compte du jeton de la session inconnu : %w", err)
	}
	if want.Account == "" || got != want {
		return errForeignToken
	}
	if cur, err := readBounded(host); err != nil || !bytes.Equal(cur, original) {
		return errHostCredentialsChanged
	}
	var compact bytes.Buffer
	if err := json.Compact(&compact, raw); err != nil {
		return err
	}
	top["claudeAiOauth"] = compact.Bytes()
	out, err := json.Marshal(top)
	if err != nil {
		return err
	}
	return writeAtomic(host, out)
}

// writeAtomic remplace p par data (0600), par un fichier temporaire voisin
// renommé — jamais à moitié écrit.
func writeAtomic(p string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(p), ".credentials-*.tmp")
	if err != nil {
		return err
	}
	tmp := f.Name()
	err = f.Chmod(0o600)
	if err == nil {
		_, err = f.Write(data)
	}
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp, p)
	}
	if err != nil {
		os.Remove(tmp)
	}
	return err
}

// setEnv : env avec key=val, toute autre valeur de key retirée.
func setEnv(env []string, key, val string) []string {
	out := make([]string, 0, len(env)+1)
	for _, kv := range env {
		if !strings.HasPrefix(kv, key+"=") {
			out = append(out, kv)
		}
	}
	return append(out, key+"="+val)
}
