package polymarket

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	DefaultGammaURL = "https://gamma-api.polymarket.com"
	// DefaultClobURL : le CLOB, pour les carnets d'ordres seulement (il a
	// retiré /prices-history : HTTP 410, constaté le 20/12/2026).
	DefaultClobURL = "https://clob.polymarket.com"
	// DefaultDataURL : la data-api, qui sert l'historique des prix (v2).
	DefaultDataURL = "https://data-api.polymarket.com"
	historyPath    = "/v2/prices-history"
	// maxHistoryPages : au-delà, l'historique est abandonné avec une erreur
	// plutôt que suivi sans fin (7 jours à la minute tiennent en 2 pages de
	// 10 000 points).
	maxHistoryPages = 10
	// maxBody : une réponse plus grosse est refusée plutôt que lue en
	// mémoire sans limite.
	maxBody = 16 << 20
)

// HTTPClient lit l'API publique de Polymarket. GammaURL, ClobURL et DataURL
// vides prennent les adresses officielles.
type HTTPClient struct {
	GammaURL string
	ClobURL  string
	DataURL  string
	HTTP     *http.Client
}

func (c *HTTPClient) data() string {
	if c.DataURL == "" {
		return DefaultDataURL
	}
	return strings.TrimRight(c.DataURL, "/")
}

func (c *HTTPClient) gamma() string {
	if c.GammaURL == "" {
		return DefaultGammaURL
	}
	return strings.TrimRight(c.GammaURL, "/")
}

func (c *HTTPClient) clob() string {
	if c.ClobURL == "" {
		return DefaultClobURL
	}
	return strings.TrimRight(c.ClobURL, "/")
}

func (c *HTTPClient) get(ctx context.Context, base, path string, q url.Values, out any) error {
	u := base + path
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return fmt.Errorf("polymarket: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	hc := c.HTTP
	if hc == nil {
		hc = &http.Client{Timeout: 20 * time.Second}
	}
	resp, err := hc.Do(req)
	if err != nil {
		return fmt.Errorf("polymarket: GET %s : %w", path, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
	if err != nil {
		return fmt.Errorf("polymarket: GET %s : lecture : %w", path, err)
	}
	if len(body) > maxBody {
		return fmt.Errorf("polymarket: GET %s : réponse de plus de %d octets", path, maxBody)
	}
	if resp.StatusCode != http.StatusOK {
		snippet := strings.TrimSpace(string(body))
		if len(snippet) > 200 {
			snippet = snippet[:200] + "…"
		}
		return fmt.Errorf("polymarket: GET %s : HTTP %d : %s", path, resp.StatusCode, snippet)
	}
	if err := json.Unmarshal(body, out); err != nil {
		return fmt.Errorf("polymarket: GET %s : réponse illisible : %w", path, err)
	}
	return nil
}

func (c *HTTPClient) Search(ctx context.Context, query string) ([]Event, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return nil, nil
	}
	if len(query) > 200 {
		query = query[:200]
	}
	q := url.Values{"q": {query}, "limit_per_type": {"10"}, "events_status": {"active"}}
	var resp struct {
		Events []gammaEvent `json:"events"`
	}
	if err := c.get(ctx, c.gamma(), "/public-search", q, &resp); err != nil {
		return nil, err
	}
	return events(resp.Events)
}

func (c *HTTPClient) Market(ctx context.Context, slug string) (Market, bool, error) {
	if !ValidSlug(slug) {
		return Market{}, false, fmt.Errorf("%w : slug %q", ErrInvalidID, slug)
	}
	var resp []gammaMarket
	if err := c.get(ctx, c.gamma(), "/markets", url.Values{"slug": {slug}}, &resp); err != nil {
		return Market{}, false, err
	}
	if len(resp) == 0 {
		return Market{}, false, nil
	}
	m, err := resp[0].market()
	if err != nil {
		return Market{}, false, err
	}
	return m, true, nil
}

func (c *HTTPClient) Book(ctx context.Context, tokenID string) (Book, error) {
	if !ValidTokenID(tokenID) {
		return Book{}, fmt.Errorf("%w : jeton %q", ErrInvalidID, tokenID)
	}
	var resp struct {
		AssetID   string       `json:"asset_id"`
		Timestamp string       `json:"timestamp"`
		Bids      []gammaLevel `json:"bids"`
		Asks      []gammaLevel `json:"asks"`
	}
	if err := c.get(ctx, c.clob(), "/book", url.Values{"token_id": {tokenID}}, &resp); err != nil {
		return Book{}, err
	}
	b := Book{TokenID: tokenID, Bids: levels(resp.Bids), Asks: levels(resp.Asks)}
	if ms, err := strconv.ParseInt(resp.Timestamp, 10, 64); err == nil {
		b.At = time.UnixMilli(ms).UTC()
	}
	// L'ordre renvoyé par le CLOB n'est pas documenté comme garanti : on
	// trie plutôt que de s'y fier.
	sort.SliceStable(b.Bids, func(i, j int) bool { return b.Bids[i].Price > b.Bids[j].Price })
	sort.SliceStable(b.Asks, func(i, j int) bool { return b.Asks[i].Price < b.Asks[j].Price })
	return b, nil
}

func (c *HTTPClient) History(ctx context.Context, tokenID string, iv Interval) ([]PricePoint, error) {
	if !ValidTokenID(tokenID) {
		return nil, fmt.Errorf("%w : jeton %q", ErrInvalidID, tokenID)
	}
	if !ValidInterval(iv) {
		return nil, fmt.Errorf("%w : intervalle %q", ErrInvalidID, iv)
	}
	pts, err := c.fetchHistory(ctx, url.Values{"tokenId": {tokenID}, "interval": {string(iv)}})
	if err != nil {
		return nil, err
	}
	out := make([]PricePoint, 0, len(pts))
	for _, p := range pts {
		out = append(out, PricePoint{At: p.At, Price: p.Price})
	}
	return out, nil
}

// historyPage : une page de GET /v2/prices-history de la data-api.
type historyPage struct {
	Data []struct {
		Timestamp  int64   `json:"timestamp"`
		Price      flexNum `json:"price"`
		Resolution int64   `json:"resolution_seconds"`
	} `json:"data"`
	Pagination struct {
		HasMore    bool          `json:"has_more"`
		NextCursor historyCursor `json:"next_cursor"`
	} `json:"pagination"`
}

// historyCursor : le curseur de pagination. Seul null a été observé ; une
// chaîne ou un nombre sont acceptés, toute autre forme est une erreur.
type historyCursor string

func (h *historyCursor) UnmarshalJSON(b []byte) error {
	s := strings.TrimSpace(string(b))
	switch {
	case s == "null":
		*h = ""
	case strings.HasPrefix(s, `"`):
		var v string
		if err := json.Unmarshal(b, &v); err != nil {
			return err
		}
		*h = historyCursor(v)
	default:
		var n json.Number
		if err := json.Unmarshal(b, &n); err != nil {
			return fmt.Errorf("curseur illisible %s", b)
		}
		*h = historyCursor(n.String())
	}
	return nil
}

type historyPoint struct {
	At         time.Time
	Price      float64
	Resolution int64
}

// fetchHistory suit la pagination de la data-api jusqu'au bout, au plus
// maxHistoryPages pages : une pagination qui ne finit pas, ou qui n'avance
// plus, est une erreur — jamais une série tronquée en silence.
func (c *HTTPClient) fetchHistory(ctx context.Context, q url.Values) ([]historyPoint, error) {
	var out []historyPoint
	seen := map[string]bool{}
	cur := ""
	for page := 0; ; page++ {
		if page == maxHistoryPages {
			return nil, fmt.Errorf("polymarket: historique de plus de %d pages, abandonné", maxHistoryPages)
		}
		if cur != "" {
			q.Set("cursor", cur)
		}
		var p historyPage
		if err := c.get(ctx, c.data(), historyPath, q, &p); err != nil {
			return nil, err
		}
		for _, d := range p.Data {
			out = append(out, historyPoint{At: time.Unix(d.Timestamp, 0).UTC(), Price: num(d.Price), Resolution: d.Resolution})
		}
		if !p.Pagination.HasMore {
			break
		}
		next := string(p.Pagination.NextCursor)
		if next == "" || seen[next] {
			return nil, fmt.Errorf("polymarket: pagination de l'historique sans curseur nouveau")
		}
		seen[next] = true
		cur = next
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].At.Before(out[j].At) })
	return out, nil
}

func (c *HTTPClient) EventsByTag(ctx context.Context, tag string, limit int) ([]Event, error) {
	if !ValidTag(tag) {
		return nil, fmt.Errorf("%w : tag %q", ErrInvalidID, tag)
	}
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	q := url.Values{"tag_slug": {tag}, "active": {"true"}, "closed": {"false"}, "order": {"volume24hr"}, "ascending": {"false"}, "limit": {strconv.Itoa(limit)}}
	var resp []gammaEvent
	if err := c.get(ctx, c.gamma(), "/events", q, &resp); err != nil {
		return nil, err
	}
	return events(resp)
}

func (c *HTTPClient) HistoryRange(ctx context.Context, tokenID string, from, to time.Time) ([]PricePoint, error) {
	if !ValidTokenID(tokenID) {
		return nil, fmt.Errorf("%w : jeton %q", ErrInvalidID, tokenID)
	}
	if !to.After(from) || to.Sub(from) > MaxRangeSpan {
		return nil, fmt.Errorf("polymarket: plage d'historique invalide (%s → %s, %s au plus)", from.Format(time.RFC3339), to.Format(time.RFC3339), MaxRangeSpan)
	}
	q := url.Values{
		"tokenId":       {tokenID},
		"start":         {strconv.FormatInt(from.Unix(), 10)},
		"end":           {strconv.FormatInt(to.Unix(), 10)},
		"bucketSeconds": {"60"},
	}
	pts, err := c.fetchHistory(ctx, q)
	if err != nil {
		return nil, err
	}
	lo := from.Truncate(time.Second)
	out := make([]PricePoint, 0, len(pts))
	for _, p := range pts {
		// Le dernier point peut être le prix courant (resolution_seconds 0),
		// horodaté hors de la grille des minutes : la série à la minute de la
		// collecte ne le garde pas — le passage suivant aura sa minute.
		if p.Resolution == 0 || p.At.Before(lo) || p.At.After(to) {
			continue
		}
		out = append(out, PricePoint{At: p.At, Price: p.Price})
	}
	return out, nil
}

// events : les événements Gamma, chaque marché rattaché à son événement.
func events(in []gammaEvent) ([]Event, error) {
	out := make([]Event, 0, len(in))
	for _, ge := range in {
		e := Event{ID: ge.ID, Slug: ge.Slug, Title: ge.Title, EndDate: parseTime(ge.EndDate), Volume: num(ge.Volume)}
		for _, gm := range ge.Markets {
			m, err := gm.market()
			if err != nil {
				return nil, err
			}
			if m.EventSlug == "" {
				m.EventSlug, m.EventTitle = e.Slug, e.Title
			}
			e.Markets = append(e.Markets, m)
		}
		out = append(out, e)
	}
	return out, nil
}

// --- Décodage des réponses -------------------------------------------------

// flexNum : Gamma écrit certains nombres en chaîne (« "327952.64" ») et
// d'autres en nombre ; les deux sont acceptés.
type flexNum float64

func (f *flexNum) UnmarshalJSON(b []byte) error {
	s := strings.Trim(string(b), `"`)
	if s == "" || s == "null" {
		*f = 0
		return nil
	}
	v, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return fmt.Errorf("nombre illisible %s", b)
	}
	*f = flexNum(v)
	return nil
}

func num(f flexNum) float64 { return float64(f) }

// jsonList : Gamma encode outcomes, outcomePrices et clobTokenIds comme une
// chaîne contenant un tableau JSON.
type jsonList []string

func (l *jsonList) UnmarshalJSON(b []byte) error {
	if string(b) == "null" {
		*l = nil
		return nil
	}
	var raw string
	if err := json.Unmarshal(b, &raw); err != nil {
		// Déjà un vrai tableau : accepté aussi.
		var arr []string
		if err2 := json.Unmarshal(b, &arr); err2 != nil {
			return fmt.Errorf("liste illisible %s", b)
		}
		*l = arr
		return nil
	}
	if raw == "" {
		*l = nil
		return nil
	}
	var arr []string
	if err := json.Unmarshal([]byte(raw), &arr); err != nil {
		return fmt.Errorf("liste illisible %q", raw)
	}
	*l = arr
	return nil
}

type gammaLevel struct {
	Price flexNum `json:"price"`
	Size  flexNum `json:"size"`
}

func levels(in []gammaLevel) []Level {
	out := make([]Level, 0, len(in))
	for _, l := range in {
		out = append(out, Level{Price: num(l.Price), Size: num(l.Size)})
	}
	return out
}

type gammaEvent struct {
	ID      string        `json:"id"`
	Slug    string        `json:"slug"`
	Title   string        `json:"title"`
	EndDate string        `json:"endDate"`
	Volume  flexNum       `json:"volume"`
	Markets []gammaMarket `json:"markets"`
}

type gammaMarket struct {
	ID               string   `json:"id"`
	Slug             string   `json:"slug"`
	Question         string   `json:"question"`
	ConditionID      string   `json:"conditionId"`
	Description      string   `json:"description"`
	ResolutionSource string   `json:"resolutionSource"`
	GroupItemTitle   string   `json:"groupItemTitle"`
	EndDate          string   `json:"endDate"`
	Outcomes         jsonList `json:"outcomes"`
	OutcomePrices    jsonList `json:"outcomePrices"`
	ClobTokenIDs     jsonList `json:"clobTokenIds"`
	VolumeNum        flexNum  `json:"volumeNum"`
	Volume           flexNum  `json:"volume"`
	Volume24h        flexNum  `json:"volume24hr"`
	LiquidityNum     flexNum  `json:"liquidityNum"`
	BestBid          flexNum  `json:"bestBid"`
	BestAsk          flexNum  `json:"bestAsk"`
	LastTrade        flexNum  `json:"lastTradePrice"`
	Spread           flexNum  `json:"spread"`
	DayChange        flexNum  `json:"oneDayPriceChange"`
	Active           bool     `json:"active"`
	Closed           bool     `json:"closed"`
	AcceptingOrders  bool     `json:"acceptingOrders"`
	NegRisk          bool     `json:"negRisk"`
	Restricted       bool     `json:"restricted"`
	TickSize         flexNum  `json:"orderPriceMinTickSize"`
	MinOrderSize     flexNum  `json:"orderMinSize"`
	FeesEnabled      bool     `json:"feesEnabled"`
	FeeSchedule      *struct {
		Exponent  flexNum `json:"exponent"`
		Rate      flexNum `json:"rate"`
		TakerOnly bool    `json:"takerOnly"`
	} `json:"feeSchedule"`
	Events []struct {
		Slug  string `json:"slug"`
		Title string `json:"title"`
	} `json:"events"`
}

func (g gammaMarket) market() (Market, error) {
	m := Market{
		ID: g.ID, Slug: g.Slug, Question: g.Question, ConditionID: g.ConditionID,
		Description: g.Description, ResolutionSource: g.ResolutionSource, GroupItemTitle: g.GroupItemTitle,
		EndDate:   parseTime(g.EndDate),
		Volume:    num(g.VolumeNum),
		Volume24h: num(g.Volume24h), Liquidity: num(g.LiquidityNum),
		BestBid: num(g.BestBid), BestAsk: num(g.BestAsk), LastTrade: num(g.LastTrade),
		Spread: num(g.Spread), DayChange: num(g.DayChange),
		Active: g.Active, Closed: g.Closed, AcceptingOrders: g.AcceptingOrders, NegRisk: g.NegRisk, Restricted: g.Restricted,
		TickSize: num(g.TickSize), MinOrderSize: num(g.MinOrderSize),
	}
	if m.Volume == 0 {
		m.Volume = num(g.Volume)
	}
	if g.FeeSchedule != nil {
		m.Fees = FeeSchedule{Enabled: g.FeesEnabled, Rate: num(g.FeeSchedule.Rate), Exponent: num(g.FeeSchedule.Exponent), TakerOnly: g.FeeSchedule.TakerOnly}
	} else {
		m.Fees.Enabled = g.FeesEnabled
	}
	if len(g.Events) > 0 {
		m.EventSlug, m.EventTitle = g.Events[0].Slug, g.Events[0].Title
	}
	// Issues, prix et jetons vont par position : s'ils ne correspondent pas,
	// un prix serait attribué à la mauvaise issue — on refuse.
	if len(g.OutcomePrices) != 0 && len(g.OutcomePrices) != len(g.Outcomes) {
		return Market{}, fmt.Errorf("polymarket: marché %s : %d issues pour %d prix", g.Slug, len(g.Outcomes), len(g.OutcomePrices))
	}
	if len(g.ClobTokenIDs) != 0 && len(g.ClobTokenIDs) != len(g.Outcomes) {
		return Market{}, fmt.Errorf("polymarket: marché %s : %d issues pour %d jetons", g.Slug, len(g.Outcomes), len(g.ClobTokenIDs))
	}
	for i, name := range g.Outcomes {
		o := Outcome{Name: name}
		if i < len(g.OutcomePrices) {
			p, err := strconv.ParseFloat(g.OutcomePrices[i], 64)
			if err != nil {
				return Market{}, fmt.Errorf("polymarket: marché %s : prix illisible %q", g.Slug, g.OutcomePrices[i])
			}
			o.Price = p
		}
		if i < len(g.ClobTokenIDs) {
			o.TokenID = g.ClobTokenIDs[i]
		}
		m.Outcomes = append(m.Outcomes, o)
	}
	return m, nil
}

func parseTime(s string) time.Time {
	if s == "" {
		return time.Time{}
	}
	for _, layout := range []string{time.RFC3339Nano, "2006-01-02T15:04:05Z07:00", "2006-01-02"} {
		if t, err := time.Parse(layout, s); err == nil {
			return t.UTC()
		}
	}
	return time.Time{}
}
