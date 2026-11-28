package assets

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	"yukideck/internal/modules/assets/sqlcgen"
)

const (
	// Frankfurter v2 supports 200+ currencies including RUB with historical data back to 1998.
	defaultRatesURL     = "https://api.frankfurter.dev/v2/rates?base=CNY&quotes=USD,EUR,RUB"
	ratesTTL            = 24 * time.Hour
	refreshCooldown     = 5 * time.Minute
	histCoveredMaxGap   = 10 // covers central-bank holiday + weekend gaps while catching real missing ranges
	histLookupMaxGap    = 14
	histLookbackPadDays = 10
)

var trackedQuoteCurrencies = []string{"USD", "EUR", "RUB"}

// Earliest reliable historical date across tracked currencies.
var earliestHistoricalDate = time.Date(1999, 1, 4, 0, 0, 0, 0, time.UTC)

// Static fallback rates (1 CNY -> quote currency) used only when neither
// upstream nor persisted DB cache is available.
var fallbackCNYRates = map[string]float64{
	"CNY": 1.0,
	"USD": 1.0 / 7.20,
	"EUR": 1.0 / 7.80,
	"RUB": 13.0,
}

type singleRateEntry struct {
	DateStr string    // YYYY-MM-DD
	Date    time.Time // UTC midnight
	Rate    float64   // 1 CNY -> quote currency
}

type historicalRatePoint struct {
	Date  time.Time
	Quote string
	Rate  float64
}

type dateSpan struct {
	Start time.Time
	End   time.Time
}

type RatesProvider struct {
	store      Store
	endpoint   string
	httpClient *http.Client
	logger     *slog.Logger

	mu               sync.Mutex
	memCache         *ExchangeRatesView
	lastFetchAttempt time.Time
	nowFn            func() time.Time

	histMu               sync.Mutex
	histLoaded           bool
	histByQuote          map[string][]singleRateEntry
	histIdxByQuote       map[string]map[string]int
	histFetchedSpans     []dateSpan
	histLastFetchAttempt time.Time
}

func NewRatesProvider(store Store, timeout time.Duration, logger *slog.Logger) *RatesProvider {
	if timeout <= 0 || timeout > 8*time.Second {
		timeout = 5 * time.Second
	}
	endpoint := strings.TrimSpace(os.Getenv("ASSETS_RATES_URL"))
	if endpoint == "" {
		endpoint = defaultRatesURL
	}
	return &RatesProvider{
		store:          store,
		endpoint:       endpoint,
		httpClient:     &http.Client{Timeout: timeout},
		logger:         logger,
		nowFn:          time.Now,
		histByQuote:    make(map[string][]singleRateEntry),
		histIdxByQuote: make(map[string]map[string]int),
	}
}

func (p *RatesProvider) now() time.Time {
	if p.nowFn != nil {
		return p.nowFn()
	}
	return time.Now()
}

// GetRates returns CNY-based exchange rates for CNY/USD/EUR/RUB using a 3-tier
// strategy: fresh memory/DB cache -> live upstream fetch -> cached/static fallback.
func (p *RatesProvider) GetRates(ctx context.Context, forceRefresh bool) ExchangeRatesView {
	p.mu.Lock()
	defer p.mu.Unlock()

	now := p.now().UTC()

	// 1. Check in-memory cache first.
	if p.memCache != nil {
		age := now.Sub(p.memCache.FetchedAt)
		if !forceRefresh && p.memCache.Source != "fallback" && age < ratesTTL {
			return cloneRatesView(*p.memCache)
		}
		if forceRefresh && p.memCache.Source != "fallback" && now.Sub(p.lastFetchAttempt) < refreshCooldown {
			return cloneRatesView(*p.memCache)
		}
	}

	// 2. Load persisted rates from DB when memory cache is absent or stale.
	var dbCached *ExchangeRatesView
	if p.store != nil {
		if rows, err := p.store.ListExchangeRates(ctx, "CNY"); err == nil && len(rows) > 0 {
			if parsed, ok := buildRatesFromRows(rows); ok {
				dbCached = &parsed
				if !forceRefresh && now.Sub(parsed.FetchedAt) < ratesTTL {
					p.memCache = &parsed
					return cloneRatesView(parsed)
				}
			}
		}
	}

	// 3. Avoid hammering upstream if a recent attempt failed within cooldown.
	if !forceRefresh && !p.lastFetchAttempt.IsZero() && now.Sub(p.lastFetchAttempt) < refreshCooldown {
		if dbCached != nil {
			p.memCache = dbCached
			return cloneRatesView(*dbCached)
		}
		if p.memCache != nil {
			return cloneRatesView(*p.memCache)
		}
		return staticFallbackRates(now)
	}

	// 4. Fetch live rates from upstream.
	p.lastFetchAttempt = now
	if live, err := p.fetchLive(ctx, now); err == nil {
		if p.store != nil {
			for _, quote := range trackedQuoteCurrencies {
				if rate, ok := live.Rates[quote]; ok && isValidRate(rate) {
					_ = p.store.UpsertExchangeRate(ctx, sqlcgen.UpsertExchangeRateParams{
						BaseCurrency:  "CNY",
						QuoteCurrency: quote,
						Rate:          rate,
						Source:        "live",
						FetchedAt:     live.FetchedAt,
					})
				}
			}
		}
		p.memCache = &live
		return cloneRatesView(live)
	} else if p.logger != nil {
		p.logger.Warn("assets exchange rate fetch failed, using fallback", "err", err)
	}

	// 5. Fallback to DB cache, then memory cache, then static reference rates.
	if dbCached != nil {
		cached := *dbCached
		cached.Source = "cached"
		p.memCache = &cached
		return cloneRatesView(cached)
	}
	if p.memCache != nil {
		cached := *p.memCache
		if cached.Source == "live" {
			cached.Source = "cached"
		}
		return cloneRatesView(cached)
	}
	fb := staticFallbackRates(now)
	p.memCache = &fb
	return cloneRatesView(fb)
}

// EnsureHistoricalRates ensures historical daily exchange rates covering the
// requested dates are cached locally, fetching at most ONE range request from
// upstream when gaps exist.
func (p *RatesProvider) EnsureHistoricalRates(ctx context.Context, dates []time.Time, today time.Time) {
	if len(dates) == 0 {
		return
	}
	today = truncateDate(today)

	p.histMu.Lock()
	defer p.histMu.Unlock()

	p.loadHistoricalFromDBLocked(ctx)

	var minMissing, maxMissing time.Time
	hasMissing := false

	for _, raw := range dates {
		d := truncateDate(raw)
		if d.After(today) {
			continue
		}
		if d.Before(earliestHistoricalDate) {
			d = earliestHistoricalDate
		}
		if p.isDateCoveredLocked(d) || p.isInFetchedSpanLocked(d) {
			continue
		}
		if !hasMissing {
			minMissing, maxMissing = d, d
			hasMissing = true
		} else {
			if d.Before(minMissing) {
				minMissing = d
			}
			if d.After(maxMissing) {
				maxMissing = d
			}
		}
	}

	if !hasMissing {
		return
	}

	now := p.now().UTC()
	if !p.histLastFetchAttempt.IsZero() && now.Sub(p.histLastFetchAttempt) < refreshCooldown {
		return
	}
	p.histLastFetchAttempt = now

	fetchStart := minMissing.AddDate(0, 0, -histLookbackPadDays)
	if fetchStart.Before(earliestHistoricalDate) {
		fetchStart = earliestHistoricalDate
	}
	fetchEnd := maxMissing
	if fetchEnd.After(today) {
		fetchEnd = today
	}
	if fetchStart.Equal(fetchEnd) && fetchStart.After(earliestHistoricalDate) {
		fetchStart = fetchStart.AddDate(0, 0, -histLookbackPadDays)
		if fetchStart.Before(earliestHistoricalDate) {
			fetchStart = earliestHistoricalDate
		}
	}

	fetched, err := p.fetchHistoricalRange(ctx, fetchStart, fetchEnd)
	if err != nil {
		if p.logger != nil {
			p.logger.Warn("assets historical exchange rate fetch failed, using fallback",
				"start", fetchStart.Format(dateLayout),
				"end", fetchEnd.Format(dateLayout),
				"err", err,
			)
		}
		return
	}

	if len(fetched) > 0 {
		p.mergeHistoricalPointsLocked(fetched)
		if p.store != nil {
			dbRows := make([]sqlcgen.UpsertHistoricalExchangeRateParams, 0, len(fetched))
			for _, pt := range fetched {
				dbRows = append(dbRows, sqlcgen.UpsertHistoricalExchangeRateParams{
					RateDate:      pt.Date,
					BaseCurrency:  "CNY",
					QuoteCurrency: pt.Quote,
					Rate:          pt.Rate,
					Source:        "live",
					FetchedAt:     now,
				})
			}
			if err := p.store.UpsertHistoricalExchangeRates(ctx, dbRows); err != nil && p.logger != nil {
				p.logger.Warn("failed to persist historical exchange rates", "err", err)
			}
		}
	}

	// Record fetched range up to yesterday (today's closing rate may publish later).
	recordEnd := fetchEnd
	yesterday := today.AddDate(0, 0, -1)
	if recordEnd.After(yesterday) {
		recordEnd = yesterday
	}
	if !fetchStart.After(recordEnd) {
		p.histFetchedSpans = append(p.histFetchedSpans, dateSpan{Start: fetchStart, End: recordEnd})
	}
}

// ConvertAmountOnDate converts `amount` from `from` currency to `to` currency
// using historical per-currency rates on `date` (falling back to the last known
// business day <= date per currency, or `latest` for today/future/offline).
// Returns (convertedAmount, unitRate where 1 from = unitRate to, rateDateLabel).
func (p *RatesProvider) ConvertAmountOnDate(
	amount float64,
	from, to string,
	date, today time.Time,
	latest ExchangeRatesView,
) (float64, float64, string) {
	date = truncateDate(date)
	today = truncateDate(today)
	if from == to {
		return amount, 1.0, date.Format(dateLayout)
	}

	fallbackDate := latest.Source
	if fallbackDate == "" {
		fallbackDate = "latest"
	}

	fromRate := rateOrFallback(from, latest)
	toRate := rateOrFallback(to, latest)
	rateDate := fallbackDate

	if !date.After(today) {
		p.histMu.Lock()
		var fromDate, toDate string
		if from != "CNY" {
			if e, ok := p.lookupQuoteHistoricalLocked(from, date, today); ok {
				fromRate = e.Rate
				fromDate = e.DateStr
			}
		}
		if to != "CNY" {
			if e, ok := p.lookupQuoteHistoricalLocked(to, date, today); ok {
				toRate = e.Rate
				toDate = e.DateStr
			}
		}
		p.histMu.Unlock()

		if fromDate != "" {
			rateDate = fromDate
		} else if toDate != "" {
			rateDate = toDate
		}
	}

	unitRate := toRate / fromRate
	return amount * unitRate, unitRate, rateDate
}

func (p *RatesProvider) loadHistoricalFromDBLocked(ctx context.Context) {
	if p.histLoaded {
		return
	}
	p.histLoaded = true
	if p.store == nil {
		return
	}
	rows, err := p.store.ListHistoricalExchangeRates(ctx, "CNY")
	if err != nil || len(rows) == 0 {
		return
	}
	points := make([]historicalRatePoint, 0, len(rows))
	for _, r := range rows {
		if !isValidRate(r.Rate) || !isTrackedQuote(r.QuoteCurrency) {
			continue
		}
		points = append(points, historicalRatePoint{
			Date:  truncateDate(r.RateDate),
			Quote: r.QuoteCurrency,
			Rate:  r.Rate,
		})
	}
	p.mergeHistoricalPointsLocked(points)
}

func (p *RatesProvider) mergeHistoricalPointsLocked(points []historicalRatePoint) {
	if len(points) == 0 {
		return
	}
	byQuoteMap := make(map[string]map[string]singleRateEntry)
	for _, pt := range points {
		if !isTrackedQuote(pt.Quote) || !isValidRate(pt.Rate) {
			continue
		}
		m, ok := byQuoteMap[pt.Quote]
		if !ok {
			m = make(map[string]singleRateEntry, len(p.histByQuote[pt.Quote])+16)
			for _, existing := range p.histByQuote[pt.Quote] {
				m[existing.DateStr] = existing
			}
			byQuoteMap[pt.Quote] = m
		}
		d := truncateDate(pt.Date)
		ds := d.Format(dateLayout)
		m[ds] = singleRateEntry{DateStr: ds, Date: d, Rate: pt.Rate}
	}

	for quote, m := range byQuoteMap {
		list := make([]singleRateEntry, 0, len(m))
		for _, e := range m {
			list = append(list, e)
		}
		sort.Slice(list, func(i, j int) bool {
			return list[i].DateStr < list[j].DateStr
		})
		idx := make(map[string]int, len(list))
		for i, e := range list {
			idx[e.DateStr] = i
		}
		p.histByQuote[quote] = list
		p.histIdxByQuote[quote] = idx
	}
}

func (p *RatesProvider) isDateCoveredLocked(d time.Time) bool {
	ds := d.Format(dateLayout)
	for _, quote := range trackedQuoteCurrencies {
		list := p.histByQuote[quote]
		if len(list) == 0 {
			return false
		}
		i := sort.Search(len(list), func(i int) bool {
			return list[i].DateStr > ds
		}) - 1
		if i < 0 {
			return false
		}
		gapDays := int(d.Sub(list[i].Date).Hours() / 24)
		if gapDays < 0 || gapDays > histCoveredMaxGap {
			return false
		}
	}
	return true
}

func (p *RatesProvider) isInFetchedSpanLocked(d time.Time) bool {
	for _, sp := range p.histFetchedSpans {
		if !d.Before(sp.Start) && !d.After(sp.End) {
			return true
		}
	}
	return false
}

func (p *RatesProvider) lookupQuoteHistoricalLocked(quote string, d, today time.Time) (singleRateEntry, bool) {
	list := p.histByQuote[quote]
	if len(list) == 0 {
		return singleRateEntry{}, false
	}
	ds := d.Format(dateLayout)
	if idx, ok := p.histIdxByQuote[quote][ds]; ok {
		return list[idx], true
	}
	// For today itself, if today's closing rate isn't published in history yet, prefer fresher `latest`.
	if d.Equal(today) {
		return singleRateEntry{}, false
	}
	i := sort.Search(len(list), func(i int) bool {
		return list[i].DateStr > ds
	}) - 1
	if i < 0 {
		return singleRateEntry{}, false
	}
	gapDays := int(d.Sub(list[i].Date).Hours() / 24)
	if gapDays < 0 || gapDays > histLookupMaxGap {
		return singleRateEntry{}, false
	}
	return list[i], true
}

func (p *RatesProvider) buildHistoryRangeURL(start, end time.Time) (string, error) {
	u, err := url.Parse(p.endpoint)
	if err != nil {
		return "", err
	}
	q := u.Query()
	if strings.Contains(u.Path, "/v2/") {
		// Frankfurter v2: /v2/rates?base=CNY&quotes=USD,EUR,RUB&from=YYYY-MM-DD&to=YYYY-MM-DD
		if q.Get("base") == "" {
			q.Set("base", "CNY")
		}
		if q.Get("quotes") == "" {
			q.Set("quotes", strings.Join(trackedQuoteCurrencies, ","))
		}
		q.Set("from", start.Format(dateLayout))
		q.Set("to", end.Format(dateLayout))
		u.RawQuery = q.Encode()
		return u.String(), nil
	}

	// Legacy Frankfurter v1: /v1/{start}..{end}?base=CNY&symbols=USD,EUR,RUB
	rangeSeg := start.Format(dateLayout) + ".." + end.Format(dateLayout)
	if strings.HasSuffix(u.Path, "/latest") {
		u.Path = strings.TrimSuffix(u.Path, "/latest") + "/" + rangeSeg
	} else {
		u.Path = strings.TrimRight(u.Path, "/") + "/" + rangeSeg
	}
	if q.Get("base") == "" {
		q.Set("base", "CNY")
	}
	if q.Get("symbols") == "" {
		q.Set("symbols", strings.Join(trackedQuoteCurrencies, ","))
	}
	u.RawQuery = q.Encode()
	return u.String(), nil
}

type frankfurterV2RateRow struct {
	Date  string  `json:"date"`
	Base  string  `json:"base"`
	Quote string  `json:"quote"`
	Rate  float64 `json:"rate"`
}

type frankfurterPayload struct {
	Base  string             `json:"base"`
	Date  string             `json:"date"`
	Rates map[string]float64 `json:"rates"`
}

type frankfurterRangePayload struct {
	Base  string                        `json:"base"`
	Rates map[string]map[string]float64 `json:"rates"`
}

func (p *RatesProvider) fetchHistoricalRange(ctx context.Context, start, end time.Time) ([]historicalRatePoint, error) {
	targetURL, err := p.buildHistoryRangeURL(start, end)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")

	resp, err := p.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("unexpected status %d", resp.StatusCode)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, err
	}
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 {
		return nil, nil
	}

	// Frankfurter v2 array format: [{"date":"2026-03-10","base":"CNY","quote":"RUB","rate":12.5}, ...]
	if trimmed[0] == '[' {
		var rows []frankfurterV2RateRow
		if err := json.Unmarshal(trimmed, &rows); err != nil {
			return nil, err
		}
		points := make([]historicalRatePoint, 0, len(rows))
		for _, r := range rows {
			q := strings.ToUpper(strings.TrimSpace(r.Quote))
			if !isTrackedQuote(q) || !isValidRate(r.Rate) {
				continue
			}
			d, err := parseDate(r.Date)
			if err != nil {
				continue
			}
			points = append(points, historicalRatePoint{Date: d, Quote: q, Rate: r.Rate})
		}
		return points, nil
	}

	// Legacy Frankfurter v1 range map format: {"base":"CNY","rates":{"2026-03-10":{"USD":...,"EUR":...}}}
	var payload frankfurterRangePayload
	if err := json.Unmarshal(trimmed, &payload); err != nil {
		return nil, err
	}
	points := make([]historicalRatePoint, 0, len(payload.Rates)*3)
	for dateStr, rmap := range payload.Rates {
		d, err := parseDate(dateStr)
		if err != nil {
			continue
		}
		for quote, rate := range rmap {
			q := strings.ToUpper(strings.TrimSpace(quote))
			if !isTrackedQuote(q) || !isValidRate(rate) {
				continue
			}
			points = append(points, historicalRatePoint{Date: d, Quote: q, Rate: rate})
		}
	}
	return points, nil
}

func (p *RatesProvider) fetchLive(ctx context.Context, now time.Time) (ExchangeRatesView, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, p.endpoint, nil)
	if err != nil {
		return ExchangeRatesView{}, err
	}
	req.Header.Set("Accept", "application/json")

	resp, err := p.httpClient.Do(req)
	if err != nil {
		return ExchangeRatesView{}, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return ExchangeRatesView{}, fmt.Errorf("unexpected status %d", resp.StatusCode)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return ExchangeRatesView{}, err
	}
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 {
		return ExchangeRatesView{}, fmt.Errorf("empty rates payload")
	}

	rates := map[string]float64{"CNY": 1.0}
	if trimmed[0] == '[' {
		var rows []frankfurterV2RateRow
		if err := json.Unmarshal(trimmed, &rows); err != nil {
			return ExchangeRatesView{}, err
		}
		for _, r := range rows {
			q := strings.ToUpper(strings.TrimSpace(r.Quote))
			if isTrackedQuote(q) && isValidRate(r.Rate) {
				rates[q] = r.Rate
			}
		}
	} else {
		var payload frankfurterPayload
		if err := json.Unmarshal(trimmed, &payload); err != nil {
			return ExchangeRatesView{}, err
		}
		for quote, rate := range payload.Rates {
			q := strings.ToUpper(strings.TrimSpace(quote))
			if isTrackedQuote(q) && isValidRate(rate) {
				rates[q] = rate
			}
		}
	}

	if !isValidRate(rates["USD"]) || !isValidRate(rates["EUR"]) {
		return ExchangeRatesView{}, fmt.Errorf("invalid rates payload: usd=%v eur=%v rub=%v", rates["USD"], rates["EUR"], rates["RUB"])
	}
	// If a custom v1 upstream omits RUB, fill from static reference rather than failing all currencies.
	if !isValidRate(rates["RUB"]) {
		rates["RUB"] = fallbackCNYRates["RUB"]
	}

	return ExchangeRatesView{
		Base:      "CNY",
		Rates:     rates,
		Source:    "live",
		FetchedAt: now,
	}, nil
}

func isTrackedQuote(q string) bool {
	return q == "USD" || q == "EUR" || q == "RUB"
}

func isValidRate(v float64) bool {
	return v > 0 && !math.IsNaN(v) && !math.IsInf(v, 0)
}

func buildRatesFromRows(rows []sqlcgen.AssetsExchangeRate) (ExchangeRatesView, bool) {
	rates := map[string]float64{"CNY": 1.0}
	var latest time.Time
	for _, r := range rows {
		if r.Rate <= 0 {
			continue
		}
		rates[r.QuoteCurrency] = r.Rate
		if r.FetchedAt.After(latest) {
			latest = r.FetchedAt
		}
	}
	if rates["USD"] <= 0 || rates["EUR"] <= 0 || rates["RUB"] <= 0 {
		return ExchangeRatesView{}, false
	}
	return ExchangeRatesView{
		Base:      "CNY",
		Rates:     rates,
		Source:    "cached",
		FetchedAt: latest.UTC(),
	}, true
}

func staticFallbackRates(now time.Time) ExchangeRatesView {
	return ExchangeRatesView{
		Base: "CNY",
		Rates: map[string]float64{
			"CNY": fallbackCNYRates["CNY"],
			"USD": fallbackCNYRates["USD"],
			"EUR": fallbackCNYRates["EUR"],
			"RUB": fallbackCNYRates["RUB"],
		},
		Source:    "fallback",
		FetchedAt: now,
	}
}

func cloneRatesView(v ExchangeRatesView) ExchangeRatesView {
	out := ExchangeRatesView{
		Base:      v.Base,
		Rates:     make(map[string]float64, len(v.Rates)),
		Source:    v.Source,
		FetchedAt: v.FetchedAt,
	}
	for k, val := range v.Rates {
		out.Rates[k] = val
	}
	return out
}

// ConvertAmount converts an amount in `from` currency into `to` currency using CNY-based rates.
func ConvertAmount(amount float64, from, to string, rates ExchangeRatesView) float64 {
	if amount == 0 || from == to {
		return amount
	}
	fromRate := rateOrFallback(from, rates)
	toRate := rateOrFallback(to, rates)
	inCNY := amount / fromRate
	return inCNY * toRate
}

func rateOrFallback(currency string, rates ExchangeRatesView) float64 {
	return rateOrFallbackMap(currency, rates.Rates)
}

func rateOrFallbackMap(currency string, m map[string]float64) float64 {
	if r, ok := m[currency]; ok && r > 0 {
		return r
	}
	if r, ok := fallbackCNYRates[currency]; ok && r > 0 {
		return r
	}
	return 1.0
}
