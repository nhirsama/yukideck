package ai_usage

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"sort"
	"sync"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"yukideck/internal/config"
	"yukideck/internal/core/auth"
	"yukideck/internal/core/crypto"
	"yukideck/internal/core/db"
)

type memStore struct {
	mu      sync.Mutex
	nextID  int64
	slices  map[string]HourlySessionRecord
	devices map[string]Device
	aliases map[int64]struct {
		userID int64
		a      ModelAlias
	}
	prices map[int64]struct {
		userID int64
		p      ModelPrice
	}
}

func newMemStore() *memStore {
	return &memStore{
		slices:  map[string]HourlySessionRecord{},
		devices: map[string]Device{},
		aliases: map[int64]struct {
			userID int64
			a      ModelAlias
		}{},
		prices: map[int64]struct {
			userID int64
			p      ModelPrice
		}{},
	}
}

func sliceKey(userID int64, r HourlySessionRecord) string {
	sub := "0"
	if r.IsSubagent {
		sub = "1"
	}
	return r.DeviceID + "|" + r.Agent + "|" + r.SessionID + "|" + r.HourBucket.UTC().Format(time.RFC3339) + "|" + r.Model + "|" + sub + "|" + string(rune(userID+'0'))
}

func devKey(userID int64, deviceID string) string {
	return string(rune(userID+'0')) + "|" + deviceID
}

func (m *memStore) UpsertDeviceFromIngest(_ context.Context, userID int64, dev IngestDevice) (*Device, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	k := devKey(userID, dev.DeviceID)
	cur, ok := m.devices[k]
	now := time.Now().UTC()
	if !ok {
		m.nextID++
		cur = Device{
			ID:        m.nextID,
			DeviceID:  dev.DeviceID,
			Name:      dev.Name,
			CreatedAt: now,
		}
	}
	if cur.Name == "" {
		cur.Name = dev.Name
	}
	if dev.OS != "" {
		cur.OS = dev.OS
	}
	if dev.Arch != "" {
		cur.Arch = dev.Arch
	}
	if dev.Hostname != "" {
		cur.Hostname = dev.Hostname
	}
	if dev.CollectorVersion != "" {
		cur.CollectorVersion = dev.CollectorVersion
	}
	cur.LastSyncedAt = now
	cur.UpdatedAt = now
	m.devices[k] = cur
	cp := cur
	return &cp, nil
}

func (m *memStore) UpsertHourlySessions(_ context.Context, userID int64, rows []HourlySessionRecord, forceOverwrite bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	type slotKey struct {
		deviceID   string
		agent      string
		sessionID  string
		hourBucket time.Time
		isSubagent bool
	}
	slotKeep := map[slotKey]map[string]struct{}{}

	for _, r := range rows {
		r.UserID = userID
		k := sliceKey(userID, r)
		if cur, ok := m.slices[k]; ok {
			if !forceOverwrite && r.LastEventAt.Before(cur.LastEventAt) {
				continue
			}
			if r.ParentSessionID == "" {
				r.ParentSessionID = cur.ParentSessionID
			}
			if r.Provider == "" {
				r.Provider = cur.Provider
			}
			if r.Project == "" {
				r.Project = cur.Project
			}
			if cur.FirstEventAt.Before(r.FirstEventAt) {
				r.FirstEventAt = cur.FirstEventAt
			}
		}
		m.slices[k] = r
		if r.IsSubagent && r.ParentSessionID != "" && r.ParentSessionID != r.SessionID {
			nonSub := r
			nonSub.IsSubagent = false
			delete(m.slices, sliceKey(userID, nonSub))
		}
		if IsLegacyMergedAntigravitySurface(r.Agent) {
			for sk, existing := range m.slices {
				if existing.UserID == userID &&
					existing.DeviceID == r.DeviceID &&
					existing.Agent == "antigravity" &&
					existing.SessionID == r.SessionID &&
					existing.HourBucket.Equal(r.HourBucket) &&
					existing.IsSubagent == r.IsSubagent {
					delete(m.slices, sk)
				}
			}
		}
		if forceOverwrite {
			sk := slotKey{
				deviceID:   r.DeviceID,
				agent:      r.Agent,
				sessionID:  r.SessionID,
				hourBucket: r.HourBucket.UTC(),
				isSubagent: r.IsSubagent,
			}
			if slotKeep[sk] == nil {
				slotKeep[sk] = map[string]struct{}{}
			}
			slotKeep[sk][r.Model] = struct{}{}
		}
	}
	if forceOverwrite {
		for k, existing := range m.slices {
			if existing.UserID != userID {
				continue
			}
			sk := slotKey{
				deviceID:   existing.DeviceID,
				agent:      existing.Agent,
				sessionID:  existing.SessionID,
				hourBucket: existing.HourBucket.UTC(),
				isSubagent: existing.IsSubagent,
			}
			if keep, ok := slotKeep[sk]; ok {
				if _, kept := keep[existing.Model]; !kept {
					delete(m.slices, k)
				}
			}
		}
	}
	return nil
}

func (m *memStore) ListHourlySessions(_ context.Context, userID int64, start, end time.Time) ([]HourlySessionRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []HourlySessionRecord
	for _, r := range m.slices {
		if r.UserID != userID {
			continue
		}
		if !r.HourBucket.Before(start) && r.HourBucket.Before(end) {
			out = append(out, r)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].HourBucket.Before(out[j].HourBucket) })
	return out, nil
}

func (m *memStore) ListHourlySessionsBySession(_ context.Context, userID int64, sessionID, deviceID string) ([]HourlySessionRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []HourlySessionRecord
	for _, r := range m.slices {
		if r.UserID != userID {
			continue
		}
		if deviceID != "" && r.DeviceID != deviceID {
			continue
		}
		if r.SessionID == sessionID || r.ParentSessionID == sessionID {
			out = append(out, r)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].HourBucket.Before(out[j].HourBucket) })
	return out, nil
}

func (m *memStore) ListDistinctModelsInRange(_ context.Context, userID int64, start, end time.Time) ([]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	seen := map[string]struct{}{}
	for _, r := range m.slices {
		if r.UserID != userID || r.HourBucket.Before(start) || !r.HourBucket.Before(end) {
			continue
		}
		seen[r.Model] = struct{}{}
	}
	out := make([]string, 0, len(seen))
	for k := range seen {
		out = append(out, k)
	}
	sort.Strings(out)
	return out, nil
}

func (m *memStore) ListPagedSessionSlices(_ context.Context, userID int64, filter SessionPageFilter) ([]HourlySessionRecord, int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	modelSet := map[string]struct{}{}
	for _, mod := range filter.RawModels {
		modelSet[mod] = struct{}{}
	}

	type group struct {
		key      string
		rootID   string
		lastAt   time.Time
		tokens   int64
		records  []HourlySessionRecord
	}
	groups := map[string]*group{}
	for _, r := range m.slices {
		if r.UserID != userID || r.HourBucket.Before(filter.Start) || !r.HourBucket.Before(filter.End) {
			continue
		}
		if filter.Agent != "" && r.Agent != filter.Agent {
			continue
		}
		if filter.DeviceID != "" && r.DeviceID != filter.DeviceID {
			continue
		}
		if filter.Project != "" && r.Project != filter.Project {
			continue
		}
		if !filter.IncludeHidden && filter.DeviceID == "" {
			if dev, ok := m.devices[devKey(userID, r.DeviceID)]; ok && dev.Hidden {
				continue
			}
		}
		if len(modelSet) > 0 {
			if _, ok := modelSet[r.Model]; !ok {
				continue
			}
		}
		rootID := r.SessionID
		if r.IsSubagent && r.ParentSessionID != "" {
			rootID = r.ParentSessionID
		}
		k := r.DeviceID + "|" + r.Agent + "|" + rootID
		g, ok := groups[k]
		if !ok {
			g = &group{key: k, rootID: rootID, lastAt: r.LastEventAt}
			groups[k] = g
		}
		if r.LastEventAt.After(g.lastAt) {
			g.lastAt = r.LastEventAt
		}
		g.tokens += r.TotalTokens()
		g.records = append(g.records, r)
	}

	all := make([]*group, 0, len(groups))
	for _, g := range groups {
		all = append(all, g)
	}
	sort.Slice(all, func(i, j int) bool {
		if !all[i].lastAt.Equal(all[j].lastAt) {
			return all[i].lastAt.After(all[j].lastAt)
		}
		if all[i].tokens != all[j].tokens {
			return all[i].tokens > all[j].tokens
		}
		return all[i].rootID < all[j].rootID
	})

	total := len(all)
	startIdx := (filter.Page - 1) * filter.PageSize
	if startIdx < 0 {
		startIdx = 0
	}
	if startIdx >= total {
		return []HourlySessionRecord{}, total, nil
	}
	endIdx := startIdx + filter.PageSize
	if endIdx > total {
		endIdx = total
	}
	var out []HourlySessionRecord
	for _, g := range all[startIdx:endIdx] {
		out = append(out, g.records...)
	}
	return out, total, nil
}

func (m *memStore) ListDevices(_ context.Context, userID int64) ([]Device, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Device
	prefix := string(rune(userID+'0')) + "|"
	for k, d := range m.devices {
		if len(k) >= len(prefix) && k[:len(prefix)] == prefix {
			out = append(out, d)
		}
	}
	return out, nil
}

func (m *memStore) UpdateDevice(_ context.Context, userID int64, deviceID, name string, hidden bool) (*Device, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	k := devKey(userID, deviceID)
	d, ok := m.devices[k]
	if !ok {
		return nil, nil
	}
	d.Name = name
	d.Hidden = hidden
	m.devices[k] = d
	return &d, nil
}

func (m *memStore) DeleteDevice(_ context.Context, userID int64, deviceID string) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	k := devKey(userID, deviceID)
	if _, ok := m.devices[k]; !ok {
		return false, nil
	}
	delete(m.devices, k)
	return true, nil
}

func (m *memStore) ListModelAliases(_ context.Context, userID int64) ([]ModelAlias, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []ModelAlias
	for _, entry := range m.aliases {
		if entry.userID == userID {
			out = append(out, entry.a)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Priority != out[j].Priority {
			return out[i].Priority < out[j].Priority
		}
		return out[i].ID < out[j].ID
	})
	return out, nil
}

func (m *memStore) UpsertModelAlias(_ context.Context, userID int64, in UpsertModelAliasInput) (*ModelAlias, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for id, entry := range m.aliases {
		if entry.userID == userID && entry.a.MatchPattern == in.MatchPattern {
			entry.a.CanonicalModel = in.CanonicalModel
			entry.a.Priority = in.Priority
			m.aliases[id] = entry
			cp := entry.a
			return &cp, nil
		}
	}
	m.nextID++
	a := ModelAlias{ID: m.nextID, MatchPattern: in.MatchPattern, CanonicalModel: in.CanonicalModel, Priority: in.Priority}
	m.aliases[a.ID] = struct {
		userID int64
		a      ModelAlias
	}{userID: userID, a: a}
	return &a, nil
}

func (m *memStore) DeleteModelAlias(_ context.Context, userID, id int64) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	e, ok := m.aliases[id]
	if !ok || e.userID != userID {
		return false, nil
	}
	delete(m.aliases, id)
	return true, nil
}

func (m *memStore) ListModelPrices(_ context.Context, userID int64) ([]ModelPrice, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []ModelPrice
	for _, entry := range m.prices {
		if entry.userID == userID {
			out = append(out, entry.p)
		}
	}
	return out, nil
}

func (m *memStore) UpsertModelPrice(_ context.Context, userID int64, in UpsertModelPriceInput) (*ModelPrice, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for id, entry := range m.prices {
		if entry.userID == userID && entry.p.ModelPattern == in.ModelPattern {
			entry.p.InputPerM = in.InputPerM
			entry.p.OutputPerM = in.OutputPerM
			entry.p.CacheReadPerM = in.CacheReadPerM
			entry.p.CacheWritePerM = in.CacheWritePerM
			entry.p.CacheWrite1hPerM = in.CacheWrite1hPerM
			m.prices[id] = entry
			cp := entry.p
			return &cp, nil
		}
	}
	m.nextID++
	p := ModelPrice{
		ID:               m.nextID,
		ModelPattern:     in.ModelPattern,
		InputPerM:        in.InputPerM,
		OutputPerM:       in.OutputPerM,
		CacheReadPerM:    in.CacheReadPerM,
		CacheWritePerM:   in.CacheWritePerM,
		CacheWrite1hPerM: in.CacheWrite1hPerM,
	}
	m.prices[p.ID] = struct {
		userID int64
		p      ModelPrice
	}{userID: userID, p: p}
	return &p, nil
}

func (m *memStore) DeleteModelPrice(_ context.Context, userID, id int64) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	e, ok := m.prices[id]
	if !ok || e.userID != userID {
		return false, nil
	}
	delete(m.prices, id)
	return true, nil
}

func TestNormalizeModelAndPricing(t *testing.T) {
	aliases := []ModelAlias{
		{ID: 1, MatchPattern: "my-relay/sonnet*", CanonicalModel: "claude-sonnet-4.6", Priority: 10},
	}

	cases := map[string]string{
		"anthropic/claude-sonnet-4-6-20260514":                "claude-sonnet-4.6",
		"us.anthropic.claude-opus-4-5-20251101-v1:0":          "claude-opus-4.5",
		"openrouter/anthropic/claude-opus-5-5-20261001:free":  "claude-opus-5.5",
		"claude-opus-4.6-thinking":                            "claude-opus-4.6",
		"claude-opus-4-7":                                     "claude-opus-4.7",
		"my-relay/sonnet-pro-fast":                            "claude-sonnet-4.6",
		"openai/gpt-5.3-codex":                                "gpt-5.3-codex",
		"google-antigravity/gemini-4-neon-high":               "gemini-4-neon",
		"gemini-4-hydrogen-tiered-high":                       "gemini-4-hydrogen",
		"google-antigravity/gemini-helium-high":               "gemini-helium",
		"gemini-4-helium-tiered-low":                          "gemini-helium",
		"gemini-4-carbon-xhigh":                               "gemini-4-carbon",
		"gemini-4-argon-tiered-medium":                        "gemini-4-argon",
		"gemini-pro-orchestrator-neon":                        "gemini-4-neon",
		"gemini-pro-orchestrator":                             "gemini-4-carbon",
		"gemini-pro-orchestrator-argon":                       "gemini-4-argon",
		"gemini-flash-worker-agy":                             "gemini-4-hydrogen",
		"gemini-3.5-flash-high":                               "gemini-3.5-flash",
		"gemini-3.5-flash-extra-low":                          "gemini-3.5-flash",
		"gemini-3.5-flash-lite":                               "gemini-3.5-flash-lite",
		"gemini-3.8-flash-cyber":                              "gemini-3.8-flash-cyber",
		"gemini-3.1-pro-high":                                 "gemini-3.1-pro",
		"gemini-3.1-pro-high:ctx>200k":                        "gemini-3.1-pro",
		"models/gemini-4.0-carbon-preview":                    "gemini-4-carbon",
		"zai-org/glm-5.3":                                     "glm-5.3",
	}
	for raw, want := range cases {
		if got := NormalizeModel(raw, aliases); got != want {
			t.Fatalf("NormalizeModel(%q) = %q, want %q", raw, got, want)
		}
	}

	// Verify 2026 frontier models & arbitrary custom proxy prefixes resolve non-zero prices accurately.
	priceChecks := []struct {
		raw       string
		wantInput float64
		wantOut   float64
	}{
		{"openrouter/anthropic/claude-opus-5-5-20261001:thinking", 4.00, 20.00},
		{"claude-fable-5-2", 8.00, 40.00},
		{"claude-mythos-5-2", 8.00, 40.00},
		{"claude-opus-4-8", 5.00, 25.00},
		{"claude-sonnet-5-5", 2.00, 10.00},
		{"claude-haiku-5-5", 0.10, 0.50},
		{"claude-opus-4.6-thinking", 5.00, 25.00},
		{"claude-opus-4-7", 5.00, 25.00},
		{"gpt-6.2-sol", 2.00, 10.00},
		{"gpt-6.1-sol", 2.00, 10.00},
		{"my-relay/gpt-6.2-sol-20261117", 2.00, 10.00},
		{"gpt-6.2-astra", 8.00, 40.00},
		{"gpt-6.3-astra", 8.00, 40.00},
		{"global.openai.gpt-6.3-astra", 8.00, 40.00},
		{"gpt-6.3-astra-healthcare", 8.00, 40.00},
		{"gpt-6.1-terra", 1.00, 5.00},
		{"gpt-6-luna", 0.10, 0.50},
		{"gpt-5.6-sol", 4.00, 20.00},
		{"gpt-5.6", 4.00, 20.00},
		{"gpt-5.5", 5.00, 30.00},
		{"gpt-5.3-codex-spark", 1.75, 14.00},
		{"codex-auto-review", 0.20, 1.20},
		{"my-private-proxy/gpt-5.4-mini-20260601", 0.75, 4.50},
		{"gpt-5.4-nano", 0.20, 1.25},
		{"google-antigravity/gemini-4-neon-high", 3.00, 15.00},
		{"gemini-4-carbon", 4.00, 20.00},
		{"gemini-4-argon", 4.00, 20.00},
		{"gemini-4-hydrogen", 1.50, 7.50},
		{"gemini-4-hydrogen-tiered-high", 1.50, 7.50},
		{"gemini-flash-worker-agy", 1.50, 7.50},
		{"gemini-pro-orchestrator-neon", 3.00, 15.00},
		{"gemini-pro-orchestrator", 4.00, 20.00},
		{"gemini-pro-orchestrator-argon", 4.00, 20.00},
		{"gemini-helium", 1.50, 7.50},
		{"google-antigravity/gemini-helium-high", 1.50, 7.50},
		{"gemini-4-helium", 1.50, 7.50},
		{"gemini-3.8-flash", 0.75, 3.75},
		{"gemini-3-pro-preview", 2.00, 12.00},
		{"deepseek/deepseek-v4-pro", 0.66, 1.98},
		{"deepseek/deepseek-v4.1-flash-1214", 0.15, 0.60},
		{"fireworks_ai/accounts/fireworks/models/deepseek-v4p1-flash-1214", 0.15, 0.60},
		{"deepseek-v3.2", 0.28, 0.42},
		{"zai-org/glm-5.3", 1.40, 4.40},
		{"z-ai/glm-5.4", 1.40, 4.40},
		{"glm-5.1", 1.40, 4.40},
		{"moonshotai/kimi-k3.1-pro", 2.00, 10.00},
		{"qwen/qwen3.8-max-0902", 2.00, 6.00},
		{"qwen/qwen4-35b-a3b", 0.06, 0.36},
		{"minimax/MiniMax-M3", 0.30, 1.20},
		{"minimax/MiniMax-M4", 0.80, 3.10},
		{"minimax/MiniMax-M4-Highspeed", 1.60, 6.20},
		{"meta/muse-ember-1.1", 0.07, 0.35},
		{"bedrock/global.amazon.ergo-1.0", 1.00, 3.00},
		{"x-ai/grok-4.7", 2.00, 6.00},
		{"grok-4.5", 2.00, 6.00},
	}
	for _, tc := range priceChecks {
		canon := NormalizeModel(tc.raw, nil)
		p, ok := ResolvePrice(tc.raw, canon, nil)
		if !ok {
			t.Fatalf("ResolvePrice(%q -> %q) did not match any built-in price", tc.raw, canon)
		}
		if math.Abs(p.InputPerM-tc.wantInput) > 1e-6 || math.Abs(p.OutputPerM-tc.wantOut) > 1e-6 {
			t.Fatalf("ResolvePrice(%q -> %q) = (in=%.3f, out=%.3f), want (in=%.3f, out=%.3f)",
				tc.raw, canon, p.InputPerM, p.OutputPerM, tc.wantInput, tc.wantOut)
		}
	}

	row := HourlySessionRecord{
		Model:              "anthropic/claude-sonnet-4-6-20260514",
		InputTokens:        1_000_000,
		OutputTokens:       500_000,
		CacheReadTokens:    2_000_000,
		CacheWriteTokens:   1_000_000,
		CacheWrite1hTokens: 500_000,
	}
	canon := NormalizeModel(row.Model, aliases)
	cost, savings := ComputeCost(row, canon, nil)
	// 1*3 + 0.5*15 + 2*0.3 + 1*3.75 + 0.5*6 = 3 + 7.5 + 0.6 + 3.75 + 3 = 17.85
	if math.Abs(cost-17.85) > 1e-6 {
		t.Fatalf("expected cost 17.85, got %.6f", cost)
	}
	// savings = 2 * (3.0 - 0.3) = 5.4
	if math.Abs(savings-5.4) > 1e-6 {
		t.Fatalf("expected cache savings 5.4, got %.6f", savings)
	}

	// Custom price overrides built-in price
	custom := []ModelPrice{{ModelPattern: "claude-sonnet-4.6", InputPerM: 1.0, OutputPerM: 2.0, CacheReadPerM: 0.1, CacheWritePerM: 1.0, CacheWrite1hPerM: 2.0}}
	cost2, _ := ComputeCost(row, canon, custom)
	// 1*1 + 0.5*2 + 2*0.1 + 1*1 + 0.5*2 = 4.2
	if math.Abs(cost2-4.2) > 1e-6 {
		t.Fatalf("expected custom cost 4.2, got %.6f", cost2)
	}
}

func TestCrossDaySessionSubagentRollupAndTimezone(t *testing.T) {
	store := newMemStore()
	svc := NewService(store)
	ctx := context.Background()

	// 2026-11-24 23:40 Asia/Shanghai == 2026-11-24 15:40 UTC
	// 2026-11-25 00:15 Asia/Shanghai == 2026-11-24 16:15 UTC
	h1 := time.Date(2026, 11, 24, 15, 0, 0, 0, time.UTC)
	h2 := time.Date(2026, 11, 24, 16, 0, 0, 0, time.UTC)

	_, err := svc.Ingest(ctx, 1, IngestRequest{
		Device: IngestDevice{DeviceID: "mac-1", Name: "MacBook Pro", OS: "darwin", Arch: "arm64", CollectorVersion: "0.1.0"},
		Slices: []IngestSlice{
			{
				Agent:            "claude",
				SessionID:        "sess-root",
				HourBucket:       h1,
				Model:            "claude-sonnet-4-6-20260514",
				Provider:         "anthropic",
				Project:          "yukideck",
				InputTokens:      100_000,
				OutputTokens:     20_000,
				CacheReadTokens:  300_000,
				MaxContextTokens: 180_000,
				RequestCount:     5,
				ToolCallCount:    8,
				ToolCalls:        map[string]int32{"Read": 5, "Edit": 3},
				FirstEventAt:     h1.Add(40 * time.Minute),
				LastEventAt:      h1.Add(58 * time.Minute),
			},
			{
				Agent:            "claude",
				SessionID:        "sess-root",
				HourBucket:       h2,
				Model:            "claude-sonnet-4-6-20260514",
				Provider:         "anthropic",
				Project:          "yukideck",
				InputTokens:      50_000,
				OutputTokens:     10_000,
				MaxContextTokens: 120_000,
				RequestCount:     3,
				ToolCallCount:    2,
				ToolCalls:        map[string]int32{"Bash": 2},
				FirstEventAt:     h2.Add(2 * time.Minute),
				LastEventAt:      h2.Add(15 * time.Minute),
			},
			{
				Agent:           "claude",
				SessionID:       "sess-sub-1",
				IsSubagent:      true,
				ParentSessionID: "sess-root",
				HourBucket:      h2,
				Model:           "claude-haiku-4-5-20251001",
				Provider:        "anthropic",
				Project:         "yukideck",
				InputTokens:     40_000,
				OutputTokens:    5_000,
				RequestCount:    2,
				ToolCallCount:   1,
				ToolCalls:       map[string]int32{"Grep": 1},
				FirstEventAt:    h2.Add(5 * time.Minute),
				LastEventAt:     h2.Add(10 * time.Minute),
			},
		},
	})
	if err != nil {
		t.Fatalf("Ingest: %v", err)
	}

	filter := QueryFilter{
		Start:    h1.Add(-24 * time.Hour),
		End:      h2.Add(24 * time.Hour),
		Timezone: "Asia/Shanghai",
	}

	// Heatmap in Asia/Shanghai must split into 2026-11-24 and 2026-11-25!
	hm, err := svc.Heatmap(ctx, 1, filter)
	if err != nil {
		t.Fatalf("Heatmap: %v", err)
	}
	if len(hm.Days) != 2 || hm.Days[0].Date != "2026-11-24" || hm.Days[1].Date != "2026-11-25" {
		t.Fatalf("expected split across 2 Shanghai days, got %+v", hm.Days)
	}

	// Sessions list merges cross-day slices + subagent under sess-root
	sessResp, err := svc.Sessions(ctx, 1, filter, 1, 20)
	if err != nil {
		t.Fatalf("Sessions: %v", err)
	}
	if sessResp.Total != 1 || sessResp.Sessions[0].SessionID != "sess-root" {
		t.Fatalf("expected 1 merged root session, got %+v", sessResp)
	}
	s0 := sessResp.Sessions[0]
	if s0.SubagentCount != 1 || s0.SubagentTokens != 45_000 || s0.HourCount != 2 || s0.MaxContextTokens != 180_000 {
		t.Fatalf("unexpected merged session metrics: %+v", s0)
	}

	// Session detail returns all 3 slices (2 main + 1 subagent)
	detail, err := svc.SessionDetail(ctx, 1, "sess-root", "mac-1")
	if err != nil {
		t.Fatalf("SessionDetail: %v", err)
	}
	if len(detail.Slices) != 3 {
		t.Fatalf("expected 3 detail slices, got %d", len(detail.Slices))
	}

	// Tools ranking
	tools, err := svc.Tools(ctx, 1, filter)
	if err != nil {
		t.Fatalf("Tools: %v", err)
	}
	if tools.TotalCalls != 11 || len(tools.Tools) != 4 || tools.Tools[0].Name != "Read" {
		t.Fatalf("unexpected tool stats: %+v", tools)
	}

	// User 2 cannot see User 1's data
	sum2, err := svc.Summary(ctx, 2, filter)
	if err != nil {
		t.Fatalf("Summary user2: %v", err)
	}
	if sum2.Tokens.TotalTokens != 0 || sum2.SessionCount != 0 {
		t.Fatalf("expected strict user isolation, got %+v", sum2)
	}
}

func TestHeatmapLogLevel(t *testing.T) {
	if got := heatmapLevel(0, 100_000, 200_000_000); got != 0 {
		t.Fatalf("zero tokens should be level 0, got %d", got)
	}
	if got := heatmapLevel(5_000_000, 5_000_000, 5_000_000); got != 4 {
		t.Fatalf("single active day should be level 4, got %d", got)
	}
	// With a 200M outlier spike and 500-token minimum, regular 5M and 30M days
	// should remain clearly shaded (level 3 and level 4) instead of collapsing to level 1.
	const minPos = 500
	const maxTok = 200_000_000
	if got := heatmapLevel(100_000, minPos, maxTok); got != 1 {
		t.Fatalf("expected 100K -> level 1, got %d", got)
	}
	if got := heatmapLevel(1_000_000, minPos, maxTok); got != 2 {
		t.Fatalf("expected 1M -> level 2, got %d", got)
	}
	if got := heatmapLevel(5_000_000, minPos, maxTok); got != 3 {
		t.Fatalf("expected 5M -> level 3, got %d", got)
	}
	if got := heatmapLevel(30_000_000, minPos, maxTok); got != 4 {
		t.Fatalf("expected 30M -> level 4, got %d", got)
	}
}

func TestSessionsPaginationAndFilters(t *testing.T) {
	store := newMemStore()
	svc := NewService(store)
	ctx := context.Background()

	base := time.Date(2026, 11, 25, 10, 0, 0, 0, time.UTC)
	slices := make([]IngestSlice, 0, 5)
	for i := 1; i <= 5; i++ {
		model := "claude-opus-5-5-20261001"
		agent := "claude"
		if i%2 == 0 {
			model = "google-antigravity/gemini-4-neon"
			agent = "antigravity"
		}
		slices = append(slices, IngestSlice{
			Agent:        agent,
			SessionID:    "sess-" + string(rune('0'+i)),
			HourBucket:   base.Add(time.Duration(i) * time.Hour),
			Model:        model,
			Project:      "yukideck",
			InputTokens:  int64(i * 10_000),
			OutputTokens: int64(i * 2_000),
			RequestCount: 1,
			FirstEventAt: base.Add(time.Duration(i)*time.Hour + 5*time.Minute),
			LastEventAt:  base.Add(time.Duration(i)*time.Hour + 10*time.Minute),
		})
	}
	if _, err := svc.Ingest(ctx, 1, IngestRequest{
		Device: IngestDevice{DeviceID: "dev-1", Name: "DevBox"},
		Slices: slices,
	}); err != nil {
		t.Fatalf("Ingest: %v", err)
	}

	filter := QueryFilter{
		Start:    base.Add(-time.Hour),
		End:      base.Add(10 * time.Hour),
		Timezone: "UTC",
	}

	p1, err := svc.Sessions(ctx, 1, filter, 1, 2)
	if err != nil {
		t.Fatalf("Sessions page 1: %v", err)
	}
	if p1.Total != 5 || len(p1.Sessions) != 2 || p1.Sessions[0].SessionID != "sess-5" || p1.Sessions[1].SessionID != "sess-4" {
		t.Fatalf("unexpected page 1: %+v", p1)
	}

	p3, err := svc.Sessions(ctx, 1, filter, 3, 2)
	if err != nil {
		t.Fatalf("Sessions page 3: %v", err)
	}
	if p3.Total != 5 || len(p3.Sessions) != 1 || p3.Sessions[0].SessionID != "sess-1" {
		t.Fatalf("unexpected page 3: %+v", p3)
	}

	// Out-of-range page still reports accurate Total
	p4, err := svc.Sessions(ctx, 1, filter, 4, 2)
	if err != nil {
		t.Fatalf("Sessions page 4: %v", err)
	}
	if p4.Total != 5 || len(p4.Sessions) != 0 {
		t.Fatalf("unexpected page 4: %+v", p4)
	}

	// Model filter resolves canonical model name into SQL pagination
	modelFilter := filter
	modelFilter.Model = "claude-opus-5.5"
	pm, err := svc.Sessions(ctx, 1, modelFilter, 1, 2)
	if err != nil {
		t.Fatalf("Sessions model filter: %v", err)
	}
	if pm.Total != 3 || len(pm.Sessions) != 2 || pm.Sessions[0].SessionID != "sess-5" || pm.Sessions[1].SessionID != "sess-3" {
		t.Fatalf("unexpected model-filtered sessions: %+v", pm)
	}
}

type stubUserStore struct{}

func (stubUserStore) UpsertByOIDCSub(_ context.Context, sub, u, e, a string) (*auth.User, error) {
	return &auth.User{ID: 1, OIDCSub: sub, Username: u, Email: e, AvatarURL: a}, nil
}
func (stubUserStore) FindByID(_ context.Context, id int64) (*auth.User, error) {
	return &auth.User{ID: id, Username: "yuki", Timezone: auth.DefaultTimezone, DisabledModules: []string{}}, nil
}
func (stubUserStore) UpdatePreferences(_ context.Context, id int64, tz string, disabled []string) (*auth.User, error) {
	return &auth.User{ID: id, Username: "yuki", Timezone: tz, DisabledModules: disabled}, nil
}

type stubKeyStore struct {
	mu     sync.Mutex
	nextID int64
	keys   map[int64]auth.APIKeyRecord
}

func (s *stubKeyStore) List(_ context.Context, _ int64) ([]auth.APIKeyRecord, error) { return nil, nil }
func (s *stubKeyStore) Get(_ context.Context, _, _ int64) (*auth.APIKeyRecord, error) {
	return nil, nil
}
func (s *stubKeyStore) FindByHash(_ context.Context, hash string) (*auth.APIKeyRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, r := range s.keys {
		if r.KeyHash == hash {
			cp := r
			return &cp, nil
		}
	}
	return nil, nil
}
func (s *stubKeyStore) Create(_ context.Context, rec auth.APIKeyRecord) (*auth.APIKeyRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.nextID++
	rec.ID = s.nextID
	s.keys[rec.ID] = rec
	return &rec, nil
}
func (s *stubKeyStore) Update(_ context.Context, rec auth.APIKeyRecord) (*auth.APIKeyRecord, error) {
	return &rec, nil
}
func (s *stubKeyStore) Rotate(_ context.Context, _, _ int64, _, _ string) (*auth.APIKeyRecord, error) {
	return nil, nil
}
func (s *stubKeyStore) TouchUsed(_ context.Context, _ int64) error { return nil }
func (s *stubKeyStore) Delete(_ context.Context, _, _ int64) error { return nil }

func TestHTTPPermissionsAndGzipIngest(t *testing.T) {
	box, _ := crypto.NewBox(bytes.Repeat([]byte{0x44}, 32))
	cfg := &config.Config{RequestMaxBodyBytes: 1 << 20}
	keyStore := &stubKeyStore{keys: map[int64]auth.APIKeyRecord{}}
	authSvc := auth.NewTestService(cfg, box, stubUserStore{}, keyStore, nil)

	store := newMemStore()
	svc := NewService(store)
	handler := NewHandler(svc, 1<<20, nil)
	(&Module{}).RegisterPermissions(authSvc.Permissions())

	r := chi.NewRouter()
	r.Group(func(api chi.Router) {
		api.Use(authSvc.RequireAuth)
		api.Route("/api/v1/ai-usage", handler.RegisterRoutes)
	})

	// Create ingest-only API key
	ingestKey, err := authSvc.CreateAPIKey(context.Background(), 1, auth.UpsertAPIKeyInput{
		Name:     "Collector",
		Enabled:  true,
		Policies: []auth.PolicyRule{{Permission: PermissionIngest, Resources: []string{"*"}}},
	})
	if err != nil {
		t.Fatalf("CreateAPIKey: %v", err)
	}

	// Gzipped ingest succeeds with ingest-only API key
	payload, _ := json.Marshal(IngestRequest{
		Device: IngestDevice{DeviceID: "linux-dev", Name: "DevBox"},
		Slices: []IngestSlice{{
			Agent:        "codex",
			SessionID:    "s-1",
			HourBucket:   time.Now().UTC().Truncate(time.Hour),
			Model:        "gpt-5.3-codex",
			InputTokens:  1000,
			OutputTokens: 200,
			RequestCount: 1,
		}},
	})
	var gzBuf bytes.Buffer
	gzw := gzip.NewWriter(&gzBuf)
	_, _ = gzw.Write(payload)
	_ = gzw.Close()

	reqIngest := httptest.NewRequest(http.MethodPost, "/api/v1/ai-usage/ingest", &gzBuf)
	reqIngest.Header.Set("Authorization", "Bearer "+ingestKey.PlainKey)
	reqIngest.Header.Set("Content-Encoding", "gzip")
	recIngest := httptest.NewRecorder()
	r.ServeHTTP(recIngest, reqIngest)
	if recIngest.Code != http.StatusOK {
		t.Fatalf("expected 200 on gzip ingest, got %d %s", recIngest.Code, recIngest.Body.String())
	}

	// Ingest-only key is forbidden from reading summary and managing aliases
	for _, path := range []string{"/api/v1/ai-usage/summary", "/api/v1/ai-usage/aliases"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("Authorization", "Bearer "+ingestKey.PlainKey)
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("expected 403 for ingest-only key on %s, got %d", path, rec.Code)
		}
	}

	// OIDC session can read summary and manage aliases
	tok, _ := authSvc.IssueSessionToken(1)
	reqAlias := httptest.NewRequest(http.MethodPut, "/api/v1/ai-usage/aliases", bytes.NewBufferString(`{"match_pattern":"gpt-5.3*","canonical_model":"gpt-5.3-codex","priority":10}`))
	reqAlias.AddCookie(&http.Cookie{Name: "yukideck_session", Value: tok})
	recAlias := httptest.NewRecorder()
	r.ServeHTTP(recAlias, reqAlias)
	if recAlias.Code != http.StatusOK {
		t.Fatalf("expected 200 for OIDC session on PUT /aliases, got %d %s", recAlias.Code, recAlias.Body.String())
	}
}

func TestExactBeforeWildcardAndMultiLevelChannelStrip(t *testing.T) {
	// 1. Multi-level slash channel prefixes should all be stripped.
	if got := NormalizeModel("relay-a/v1/openai/gpt-6.1-sol-fast", nil); got != "gpt-6.1-sol-fast" {
		t.Fatalf("expected multi-level prefix stripped, got %q", got)
	}
	if got := NormalizeModel("corp/openrouter/anthropic/claude-opus-5-5-20261001", nil); got != "claude-opus-5.5" {
		t.Fatalf("expected multi-level claude prefix stripped, got %q", got)
	}

	// 2. Alias matching: exact always beats wildcard regardless of priority.
	aliases := []ModelAlias{
		{ID: 1, MatchPattern: "gpt-6.1-sol*", CanonicalModel: "gpt-6.1-sol", Priority: 1},
		{ID: 2, MatchPattern: "gpt-6.1-sol-turbo", CanonicalModel: "gpt-6.1-sol-turbo", Priority: 200},
	}
	if got := NormalizeModel("relay/openai/gpt-6.1-sol-turbo", aliases); got != "gpt-6.1-sol-turbo" {
		t.Fatalf("expected exact alias to beat lower-priority wildcard, got %q", got)
	}
	if got := NormalizeModel("relay/openai/gpt-6.1-sol-fast", aliases); got != "gpt-6.1-sol" {
		t.Fatalf("expected wildcard alias to group fast variant, got %q", got)
	}

	// 3. Pricing matching (Plan B): user exact > built-in exact > user wildcard > built-in wildcard,
	//    and raw exact beats canonical exact when raw was grouped under a wildcard alias.
	userPrices := []ModelPrice{
		{ModelPattern: "gpt-6.1-sol*", InputPerM: 1.0, OutputPerM: 5.0},
		{ModelPattern: "gpt-6.1-sol-fast", InputPerM: 4.5, OutputPerM: 22.5},
	}
	// Raw exact user override beats user wildcard and canonical model price.
	p, ok := ResolvePrice("relay/v1/gpt-6.1-sol-fast", "gpt-6.1-sol", userPrices)
	if !ok || p.InputPerM != 4.5 {
		t.Fatalf("expected raw exact user price 4.5, got %+v ok=%v", p, ok)
	}

	// Built-in exact price beats user wildcard price (Plan B).
	userWildcardOnly := []ModelPrice{
		{ModelPattern: "gpt-6.1*", InputPerM: 99.0, OutputPerM: 99.0},
	}
	pBuiltinExact, ok := ResolvePrice("proxy/v2/gpt-6.1-sol", "gpt-6.1-sol", userWildcardOnly)
	if !ok || pBuiltinExact.InputPerM == 99.0 {
		t.Fatalf("expected built-in exact price to beat user wildcard, got %+v ok=%v", pBuiltinExact, ok)
	}

	// Summary.ByModel.MergedRawModels & Sessions.ModelAliases record original raw model names.
	store := newMemStore()
	svc := NewService(store)
	ctx := context.Background()
	if _, err := svc.UpsertModelAlias(ctx, 1, UpsertModelAliasInput{
		MatchPattern:   "gpt-6.1-sol*",
		CanonicalModel: "gpt-6.1-sol",
		Priority:       10,
	}); err != nil {
		t.Fatalf("UpsertModelAlias: %v", err)
	}
	if _, err := svc.UpsertModelPrice(ctx, 1, UpsertModelPriceInput{
		ModelPattern: "gpt-6.1-sol-fast",
		InputPerM:    6.0,
		OutputPerM:   30.0,
	}); err != nil {
		t.Fatalf("UpsertModelPrice: %v", err)
	}
	h := time.Date(2026, 11, 25, 10, 0, 0, 0, time.UTC)
	if _, err := svc.Ingest(ctx, 1, IngestRequest{
		Device: IngestDevice{DeviceID: "d1", Name: "Dev"},
		Slices: []IngestSlice{
			{
				Agent:        "codex",
				SessionID:    "sess-fast",
				HourBucket:   h,
				Model:        "proxy/openai/gpt-6.1-sol-fast",
				Project:      "yukideck",
				InputTokens:  1_000_000,
				OutputTokens: 0,
				RequestCount: 1,
				FirstEventAt: h,
				LastEventAt:  h.Add(time.Minute),
			},
			{
				Agent:        "codex",
				SessionID:    "sess-std",
				HourBucket:   h,
				Model:        "gpt-6.1-sol",
				Project:      "yukideck",
				InputTokens:  1_000_000,
				OutputTokens: 0,
				RequestCount: 1,
				FirstEventAt: h,
				LastEventAt:  h.Add(time.Minute),
			},
		},
	}); err != nil {
		t.Fatalf("Ingest: %v", err)
	}

	filter := QueryFilter{Start: h.Add(-time.Hour), End: h.Add(2 * time.Hour), Timezone: "UTC"}
	sum, err := svc.Summary(ctx, 1, filter)
	if err != nil {
		t.Fatalf("Summary: %v", err)
	}
	if len(sum.ByModel) != 1 || sum.ByModel[0].Label != "gpt-6.1-sol" {
		t.Fatalf("expected merged single canonical model, got %+v", sum.ByModel)
	}
	if len(sum.ByModel[0].MergedRawModels) != 1 || sum.ByModel[0].MergedRawModels[0] != "proxy/openai/gpt-6.1-sol-fast" {
		t.Fatalf("expected MergedRawModels=[proxy/openai/gpt-6.1-sol-fast], got %+v", sum.ByModel[0].MergedRawModels)
	}
	// sess-fast billed at $6.0 + sess-std billed at built-in $2.0 = $8.0
	if math.Abs(sum.CostUSD-8.0) > 1e-6 {
		t.Fatalf("expected total cost $8.0 ($6 exact fast + $2 exact std), got %.6f", sum.CostUSD)
	}

	sessRes, err := svc.Sessions(ctx, 1, filter, 1, 10)
	if err != nil {
		t.Fatalf("Sessions: %v", err)
	}
	var fastSess, stdSess *SessionSummary
	for i := range sessRes.Sessions {
		if sessRes.Sessions[i].SessionID == "sess-fast" {
			fastSess = &sessRes.Sessions[i]
		}
		if sessRes.Sessions[i].SessionID == "sess-std" {
			stdSess = &sessRes.Sessions[i]
		}
	}
	if fastSess == nil || len(fastSess.ModelAliases["gpt-6.1-sol"]) != 1 || fastSess.ModelAliases["gpt-6.1-sol"][0] != "proxy/openai/gpt-6.1-sol-fast" {
		t.Fatalf("expected fastSess ModelAliases to carry original raw model, got %+v", fastSess)
	}
	if stdSess == nil || len(stdSess.ModelAliases) != 0 {
		t.Fatalf("expected stdSess to have empty ModelAliases, got %+v", stdSess)
	}
}

func TestIngestReplacesLegacyNonSubagentOrphanSlice(t *testing.T) {
	ctx := context.Background()
	st := newMemStore()
	svc := NewService(st)
	h := time.Date(2026, 9, 28, 9, 0, 0, 0, time.UTC)

	// 1. Simulate legacy collector sync (is_subagent=false, tool_call_count=0)
	if _, err := svc.Ingest(ctx, 1, IngestRequest{
		Device: IngestDevice{DeviceID: "dev-1", Name: "Ling"},
		Slices: []IngestSlice{
			{
				Agent:         "opencode",
				SessionID:     "ses_child",
				HourBucket:    h,
				Model:         "grok-4.7",
				IsSubagent:    false,
				InputTokens:   1000,
				OutputTokens:  200,
				RequestCount:  2,
				ToolCallCount: 0,
				FirstEventAt:  h,
				LastEventAt:   h.Add(time.Minute),
			},
		},
	}); err != nil {
		t.Fatalf("legacy Ingest: %v", err)
	}

	// 2. Simulate upgraded collector sync (is_subagent=true, parent_session_id set, tools extracted)
	if _, err := svc.Ingest(ctx, 1, IngestRequest{
		Device:         IngestDevice{DeviceID: "dev-1", Name: "Ling"},
		ForceOverwrite: true,
		Slices: []IngestSlice{
			{
				Agent:           "opencode",
				SessionID:       "ses_child",
				HourBucket:      h,
				Model:           "grok-4.7",
				IsSubagent:      true,
				ParentSessionID: "ses_root",
				InputTokens:     1000,
				OutputTokens:    200,
				RequestCount:    2,
				ToolCallCount:   5,
				ToolCalls:       map[string]int32{"bash": 3, "read": 2},
				FirstEventAt:    h,
				LastEventAt:     h.Add(time.Minute),
			},
		},
	}); err != nil {
		t.Fatalf("upgraded Ingest: %v", err)
	}

	filter := QueryFilter{Start: h.Add(-time.Hour), End: h.Add(2 * time.Hour), Timezone: "UTC"}
	sessRes, err := svc.Sessions(ctx, 1, filter, 1, 20)
	if err != nil {
		t.Fatalf("Sessions: %v", err)
	}
	if len(sessRes.Sessions) != 1 || sessRes.Sessions[0].SessionID != "ses_root" {
		t.Fatalf("expected legacy orphan removed leaving only ses_root, got %+v", sessRes.Sessions)
	}
	if sessRes.Sessions[0].ToolCallCount != 5 || sessRes.Sessions[0].Tokens.TotalTokens != 1200 {
		t.Fatalf("expected deduplicated tool_call_count=5 and total_tokens=1200, got %+v", sessRes.Sessions[0])
	}
}

func TestVersionedPricingAndTagMultipliers(t *testing.T) {
	holidays := map[string]struct{}{
		"2026-10-01": {}, // Thursday statutory holiday
	}
	specs := []BillingModelPricing{
		{
			BillingModel: "deepseek-v4",
			MatchPrefix:  true,
			Versions: []PriceVersion{
				// Intentionally out of order to verify compile-time sorting.
				{
					EffectiveFrom:  "2026-06-01T00:00:00+08:00",
					Base:           RateCard{InputPerM: 2.00, OutputPerM: 6.00, CacheReadPerM: 0.20},
					TagMultipliers: map[string]float64{TagOffpeak: 0.5},
				},
				{
					EffectiveFrom: "",
					Base:          RateCard{InputPerM: 1.00, OutputPerM: 4.00, CacheReadPerM: 0.10},
				},
			},
		},
		{
			BillingModel: "gpt-5.4",
			MatchPrefix:  true,
			Versions: []PriceVersion{
				{
					Base:           RateCard{InputPerM: 2.50, OutputPerM: 15.00, CacheReadPerM: 0.25},
					TagMultipliers: map[string]float64{TagFast: 2.0},
				},
			},
		},
		{
			BillingModel: "grok-code-fast",
			MatchPrefix:  true,
			Versions: []PriceVersion{
				{
					Base:           RateCard{InputPerM: 0.20, OutputPerM: 1.50, CacheReadPerM: 0.02},
					TagMultipliers: map[string]float64{TagFast: 2.0},
				},
			},
		},
	}
	timeTaggers := map[string]TimeTagger{
		"deepseek-v4": NewCNPeakOffpeakTagger(holidays),
	}
	catalog := compileCatalog(specs, timeTaggers, nil)

	aliases := []ModelAlias{
		{ID: 1, MatchPattern: "gpt-5.4-fast", CanonicalModel: "gpt-5.4-display", Priority: 10},
		{ID: 2, MatchPattern: "private-relay/secret-fast", CanonicalModel: "gpt-5.4-fast", Priority: 20},
	}
	book := newPriceBookWithCatalog(catalog, aliases, nil)

	// 1. Before 2026-06-01 CST: uses baseline version ($1/$4, no offpeak multiplier).
	tEarly := time.Date(2026, 5, 31, 15, 0, 0, 0, time.UTC) // 2026-05-31 23:00 CST (offpeak, but v1 has no TagMultipliers)
	cEarly, sEarly := book.ComputeSliceCost(HourlySessionRecord{
		Model:           "deepseek/deepseek-v4",
		HourBucket:      tEarly,
		InputTokens:     1_000_000,
		OutputTokens:    1_000_000,
		CacheReadTokens: 1_000_000,
	})
	// 1 + 4 + 0.1 = 5.1; savings = 1 - 0.1 = 0.9
	if math.Abs(cEarly-5.1) > 1e-6 || math.Abs(sEarly-0.9) > 1e-6 {
		t.Fatalf("early version cost=(%.6f, %.6f), want (5.1, 0.9)", cEarly, sEarly)
	}

	// 2. After 2026-06-01 CST during weekday peak (2026-06-01 Monday 10:00 CST == 02:00 UTC): full v2 price ($2/$6/$0.2).
	tPeak := time.Date(2026, 6, 1, 2, 0, 0, 0, time.UTC)
	cPeak, sPeak := book.ComputeSliceCost(HourlySessionRecord{
		Model:           "deepseek-v4",
		HourBucket:      tPeak,
		InputTokens:     1_000_000,
		OutputTokens:    1_000_000,
		CacheReadTokens: 1_000_000,
	})
	// 2 + 6 + 0.2 = 8.2; savings = 2 - 0.2 = 1.8
	if math.Abs(cPeak-8.2) > 1e-6 || math.Abs(sPeak-1.8) > 1e-6 {
		t.Fatalf("peak v2 cost=(%.6f, %.6f), want (8.2, 1.8)", cPeak, sPeak)
	}

	// 3. After 2026-06-01 CST during weekday lunch offpeak (12:00 CST == 04:00 UTC): half v2 price.
	tLunch := time.Date(2026, 6, 1, 4, 0, 0, 0, time.UTC)
	cLunch, sLunch := book.ComputeSliceCost(HourlySessionRecord{
		Model:           "deepseek-v4",
		HourBucket:      tLunch,
		InputTokens:     1_000_000,
		OutputTokens:    1_000_000,
		CacheReadTokens: 1_000_000,
	})
	if math.Abs(cLunch-4.1) > 1e-6 || math.Abs(sLunch-0.9) > 1e-6 {
		t.Fatalf("lunch offpeak v2 cost=(%.6f, %.6f), want (4.1, 0.9)", cLunch, sLunch)
	}

	// 4. Weekday statutory holiday (2026-10-01 Thursday 10:00 CST == 02:00 UTC): offpeak all day.
	tHoliday := time.Date(2026, 10, 1, 2, 0, 0, 0, time.UTC)
	cHol, _ := book.ComputeSliceCost(HourlySessionRecord{
		Model:        "deepseek-v4",
		HourBucket:   tHoliday,
		InputTokens:  1_000_000,
		OutputTokens: 1_000_000,
	})
	// (2 + 6) * 0.5 = 4.0
	if math.Abs(cHol-4.0) > 1e-6 {
		t.Fatalf("holiday offpeak cost=%.6f, want 4.0", cHol)
	}

	// 5. DisplayModel & BillingModel independence + static "fast" tag multiplier (2x).
	taggedFast := book.TagSlice("openai/gpt-5.4-fast", tPeak)
	if taggedFast.DisplayModel != "gpt-5.4-display" || taggedFast.BillingModel != "gpt-5.4" || len(taggedFast.Tags) != 1 || taggedFast.Tags[0] != TagFast {
		t.Fatalf("unexpected taggedFast: %+v", taggedFast)
	}
	cFast, _ := book.ComputeSliceCost(HourlySessionRecord{
		Model:       "openai/gpt-5.4-fast",
		HourBucket:  tPeak,
		InputTokens: 1_000_000,
	})
	// 2.50 * 2.0 = 5.0
	if math.Abs(cFast-5.0) > 1e-6 {
		t.Fatalf("gpt-5.4-fast cost=%.6f, want 5.0", cFast)
	}

	// 6. Private relay model aliased to gpt-5.4-fast also bills via gpt-5.4 + fast tag.
	cRelayFast, _ := book.ComputeSliceCost(HourlySessionRecord{
		Model:       "private-relay/secret-fast",
		HourBucket:  tPeak,
		InputTokens: 1_000_000,
	})
	if math.Abs(cRelayFast-5.0) > 1e-6 {
		t.Fatalf("aliased relay fast cost=%.6f, want 5.0", cRelayFast)
	}

	// 7. Native "-fast" model ("grok-code-fast") must NOT be mis-tagged as fast 2x.
	taggedGrok := book.TagSlice("x-ai/grok-code-fast", tPeak)
	if taggedGrok.BillingModel != "grok-code-fast" || len(taggedGrok.Tags) != 0 {
		t.Fatalf("grok-code-fast should not get fast tag: %+v", taggedGrok)
	}
	cGrok, _ := book.ComputeSliceCost(HourlySessionRecord{
		Model:       "x-ai/grok-code-fast",
		HourBucket:  tPeak,
		InputTokens: 1_000_000,
	})
	if math.Abs(cGrok-0.20) > 1e-6 {
		t.Fatalf("grok-code-fast cost=%.6f, want 0.20", cGrok)
	}

	// 8. User custom price override is flat and does NOT stack built-in tag multipliers.
	customBook := newPriceBookWithCatalog(catalog, aliases, []ModelPrice{
		{ModelPattern: "gpt-5.4-fast", InputPerM: 4.2, OutputPerM: 20.0},
	})
	cCustom, _ := customBook.ComputeSliceCost(HourlySessionRecord{
		Model:       "openai/gpt-5.4-fast",
		HourBucket:  tPeak,
		InputTokens: 1_000_000,
	})
	if math.Abs(cCustom-4.2) > 1e-6 {
		t.Fatalf("user custom override should be flat 4.2 (not multiplied by 2x), got %.6f", cCustom)
	}
}

func TestIsCNWorkdayPeakHour(t *testing.T) {
	cst := time.FixedZone("Asia/Shanghai", 8*3600)
	holidays := map[string]struct{}{
		"2026-05-01": {}, // Friday Labor Day
	}

	// 2026-05-04 is Monday (normal workday)
	workdayChecks := map[int]bool{
		0: false, 8: false,
		9: true, 10: true, 11: true,
		12: false, 13: false,
		14: true, 15: true, 16: true, 17: true,
		18: false, 23: false,
	}
	for hour, wantPeak := range workdayChecks {
		ts := time.Date(2026, 5, 4, hour, 0, 0, 0, cst).UTC()
		if got := IsCNWorkdayPeakHour(ts, holidays); got != wantPeak {
			t.Fatalf("workday CST %02d:00 peak=%v, want %v", hour, got, wantPeak)
		}
	}

	// Weekend (2026-05-02 Saturday, 2026-05-03 Sunday) -> always offpeak
	for _, day := range []int{2, 3} {
		for _, hour := range []int{9, 10, 15, 17} {
			ts := time.Date(2026, 5, day, hour, 0, 0, 0, cst).UTC()
			if IsCNWorkdayPeakHour(ts, holidays) {
				t.Fatalf("weekend 2026-05-%02d CST %02d:00 should be offpeak", day, hour)
			}
		}
	}

	// Statutory holiday on weekday (2026-05-01 Friday) -> always offpeak
	for _, hour := range []int{9, 10, 14, 17} {
		ts := time.Date(2026, 5, 1, hour, 0, 0, 0, cst).UTC()
		if IsCNWorkdayPeakHour(ts, holidays) {
			t.Fatalf("statutory holiday 2026-05-01 CST %02d:00 should be offpeak", hour)
		}
	}
}

func TestImportedOfficialCatalogHistoryAndMultipliers(t *testing.T) {
	cst := time.FixedZone("Asia/Shanghai", 8*3600)
	book := NewPriceBook(nil, nil)

	// 1. OpenAI gpt-4o DevDay price cut (2024-10-03): $5/$15 -> $2.50/$10
	cOld4o, _ := book.ComputeSliceCost(HourlySessionRecord{
		Model: "gpt-4o", HourBucket: time.Date(2024, 9, 1, 10, 0, 0, 0, time.UTC),
		InputTokens: 1_000_000, OutputTokens: 1_000_000,
	})
	cNew4o, _ := book.ComputeSliceCost(HourlySessionRecord{
		Model: "gpt-4o", HourBucket: time.Date(2024, 11, 1, 10, 0, 0, 0, time.UTC),
		InputTokens: 1_000_000, OutputTokens: 1_000_000,
	})
	if math.Abs(cOld4o-20.0) > 1e-6 || math.Abs(cNew4o-12.5) > 1e-6 {
		t.Fatalf("gpt-4o history cost=(%.4f, %.4f), want (20.0, 12.5)", cOld4o, cNew4o)
	}

	// 2. OpenAI gpt-5.6-sol price cut on 2026-08-22 ($5/$30 -> $4/$20) & gpt-5.6-luna spot fix ($0.20/$1.20)
	cOld56, _ := book.ComputeSliceCost(HourlySessionRecord{
		Model: "gpt-5.6-sol", HourBucket: time.Date(2026, 7, 1, 0, 0, 0, 0, time.UTC),
		InputTokens: 1_000_000, OutputTokens: 1_000_000,
	})
	cNew56, _ := book.ComputeSliceCost(HourlySessionRecord{
		Model: "gpt-5.6-sol", HourBucket: time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC),
		InputTokens: 1_000_000, OutputTokens: 1_000_000,
	})
	cLuna, _ := book.ComputeSliceCost(HourlySessionRecord{
		Model: "gpt-5.6-luna", HourBucket: time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC),
		InputTokens: 1_000_000, OutputTokens: 1_000_000,
	})
	if math.Abs(cOld56-35.0) > 1e-6 || math.Abs(cNew56-24.0) > 1e-6 || math.Abs(cLuna-1.4) > 1e-6 {
		t.Fatalf("gpt-5.6 costs=(%.4f, %.4f, %.4f), want (35.0, 24.0, 1.4)", cOld56, cNew56, cLuna)
	}

	// 3. Anthropic claude-3.5-haiku price cut & fixed cache_read (0.08, not 0.8)
	cHaiku, _ := book.ComputeSliceCost(HourlySessionRecord{
		Model: "claude-3-5-haiku-20241022", HourBucket: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
		InputTokens: 1_000_000, OutputTokens: 1_000_000, CacheReadTokens: 1_000_000,
	})
	// 0.8 + 4.0 + 0.08 = 4.88
	if math.Abs(cHaiku-4.88) > 1e-6 {
		t.Fatalf("claude-3.5-haiku cost=%.6f, want 4.88", cHaiku)
	}

	// 4. OpenAI gpt-6.2-sol fast (2x) and ultrafast (3x in 2026, 6x from 2027-03-01)
	cSolFast, _ := book.ComputeSliceCost(HourlySessionRecord{
		Model: "openai/gpt-6.2-sol-fast", HourBucket: time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC),
		InputTokens: 1_000_000, OutputTokens: 1_000_000,
	})
	cSolUltra2026, _ := book.ComputeSliceCost(HourlySessionRecord{
		Model: "openai/gpt-6.2-sol-ultrafast", HourBucket: time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC),
		InputTokens: 1_000_000, OutputTokens: 1_000_000,
	})
	cSolUltra2027, _ := book.ComputeSliceCost(HourlySessionRecord{
		Model: "openai/gpt-6.2-sol-ultrafast", HourBucket: time.Date(2027, 3, 2, 0, 0, 0, 0, time.UTC),
		InputTokens: 1_000_000, OutputTokens: 1_000_000,
	})
	if math.Abs(cSolFast-24.0) > 1e-6 || math.Abs(cSolUltra2026-36.0) > 1e-6 || math.Abs(cSolUltra2027-72.0) > 1e-6 {
		t.Fatalf("gpt-6.2-sol multipliers=(%.4f, %.4f, %.4f), want (24.0, 36.0, 72.0)", cSolFast, cSolUltra2026, cSolUltra2027)
	}

	// 5. Anthropic claude-opus-5.5 fast (2x): base $4/$20 -> $8/$40
	cOpusFast, _ := book.ComputeSliceCost(HourlySessionRecord{
		Model: "anthropic/claude-opus-5-5-fast", HourBucket: time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC),
		InputTokens: 1_000_000, OutputTokens: 1_000_000,
	})
	if math.Abs(cOpusFast-48.0) > 1e-6 {
		t.Fatalf("claude-opus-5.5-fast cost=%.4f, want 48.0", cOpusFast)
	}

	// 6. DeepSeek V4 Pro official China peak/off-peak + statutory holiday rules
	// 2026-10-08 Thursday 10:00 CST (post-holiday workday peak) -> 2x ($1.32 + $3.96 = $5.28)
	cDSPeak, _ := book.ComputeSliceCost(HourlySessionRecord{
		Model: "deepseek/deepseek-v4-pro", HourBucket: time.Date(2026, 10, 8, 10, 0, 0, 0, cst).UTC(),
		InputTokens: 1_000_000, OutputTokens: 1_000_000,
	})
	// 2026-10-08 Thursday 12:00 CST (lunch offpeak) -> 1x ($0.66 + $1.98 = $2.64)
	cDSLunch, _ := book.ComputeSliceCost(HourlySessionRecord{
		Model: "deepseek/deepseek-v4-pro", HourBucket: time.Date(2026, 10, 8, 12, 0, 0, 0, cst).UTC(),
		InputTokens: 1_000_000, OutputTokens: 1_000_000,
	})
	// 2026-10-05 Monday 10:00 CST (China National Day statutory holiday -> offpeak all day!) -> $2.64
	cDSHoliday, _ := book.ComputeSliceCost(HourlySessionRecord{
		Model: "deepseek/deepseek-v4-pro", HourBucket: time.Date(2026, 10, 5, 10, 0, 0, 0, cst).UTC(),
		InputTokens: 1_000_000, OutputTokens: 1_000_000,
	})
	// 2026-07-01 Wednesday 10:00 CST (v1 before 2026-10-03 -> $0.435 + $0.87 = $1.305)
	cDSV1, _ := book.ComputeSliceCost(HourlySessionRecord{
		Model: "deepseek/deepseek-v4-pro", HourBucket: time.Date(2026, 7, 1, 10, 0, 0, 0, cst).UTC(),
		InputTokens: 1_000_000, OutputTokens: 1_000_000,
	})
	if math.Abs(cDSPeak-5.28) > 1e-6 || math.Abs(cDSLunch-2.64) > 1e-6 || math.Abs(cDSHoliday-2.64) > 1e-6 || math.Abs(cDSV1-1.305) > 1e-6 {
		t.Fatalf("deepseek-v4-pro costs=(peak=%.4f, lunch=%.4f, holiday=%.4f, v1=%.4f), want (5.28, 2.64, 2.64, 1.305)", cDSPeak, cDSLunch, cDSHoliday, cDSV1)
	}

	// 7. Native "-fast" xAI models remain untouched (not multiplied by fast)
	cGrok4Fast, _ := book.ComputeSliceCost(HourlySessionRecord{
		Model: "x-ai/grok-4-fast", HourBucket: time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC),
		InputTokens: 1_000_000, OutputTokens: 1_000_000,
	})
	if math.Abs(cGrok4Fast-0.70) > 1e-6 {
		t.Fatalf("grok-4-fast cost=%.4f, want 0.70", cGrok4Fast)
	}

	// 8. DeepSeek V4.1 Flash 1214 peak (2x) vs off-peak (1x) vs 2027 CN statutory holiday (1x)
	// 2026-12-16 Wednesday 10:00 CST (workday peak) -> 2x ($0.30 + $1.20 + $0.006 = $1.506)
	cDS41Peak, _ := book.ComputeSliceCost(HourlySessionRecord{
		Model: "deepseek/deepseek-v4.1-flash-1214", HourBucket: time.Date(2026, 12, 16, 10, 0, 0, 0, cst).UTC(),
		InputTokens: 1_000_000, OutputTokens: 1_000_000, CacheReadTokens: 1_000_000,
	})
	// 2026-12-16 Wednesday 22:00 CST (off-peak) -> 1x ($0.15 + $0.60 + $0.003 = $0.753)
	cDS41Off, _ := book.ComputeSliceCost(HourlySessionRecord{
		Model: "deepseek/deepseek-v4.1-flash-1214", HourBucket: time.Date(2026, 12, 16, 22, 0, 0, 0, cst).UTC(),
		InputTokens: 1_000_000, OutputTokens: 1_000_000, CacheReadTokens: 1_000_000,
	})
	// 2027-02-08 Monday 10:00 CST (2027 Spring Festival holiday -> off-peak) -> 1x ($0.753)
	cDS41Hol2027, _ := book.ComputeSliceCost(HourlySessionRecord{
		Model: "deepseek-v4.1-flash-1214", HourBucket: time.Date(2027, 2, 8, 10, 0, 0, 0, cst).UTC(),
		InputTokens: 1_000_000, OutputTokens: 1_000_000, CacheReadTokens: 1_000_000,
	})
	if math.Abs(cDS41Peak-1.506) > 1e-6 || math.Abs(cDS41Off-0.753) > 1e-6 || math.Abs(cDS41Hol2027-0.753) > 1e-6 {
		t.Fatalf("deepseek-v4.1-flash-1214 costs=(peak=%.4f, off=%.4f, hol2027=%.4f), want (1.506, 0.753, 0.753)", cDS41Peak, cDS41Off, cDS41Hol2027)
	}

	// 9. OpenAI gpt-6.3-astra standard, long-context (>272k: 2x in / 1.5x out), fast (2x), and stacked fast+ctx
	dec15 := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	// Standard: $8 + $40 + $0.4 + $10 = $58.40
	cAstra63Base, _ := book.ComputeSliceCost(HourlySessionRecord{
		Model: "gpt-6.3-astra", HourBucket: dec15,
		InputTokens: 1_000_000, OutputTokens: 1_000_000, CacheReadTokens: 1_000_000, CacheWriteTokens: 1_000_000,
	})
	// Long-context >272k: $16 + $60 + $0.8 + $20 = $96.80
	cAstra63Long, _ := book.ComputeSliceCost(HourlySessionRecord{
		Model: "gpt-6.3-astra:ctx>272k", HourBucket: dec15,
		InputTokens: 1_000_000, OutputTokens: 1_000_000, CacheReadTokens: 1_000_000, CacheWriteTokens: 1_000_000,
	})
	// Stacked fast + >272k: 2x * $96.80 = $193.60
	cAstra63FastLong, _ := book.ComputeSliceCost(HourlySessionRecord{
		Model: "global.openai.gpt-6.3-astra:fast:ctx>272k", HourBucket: dec15,
		InputTokens: 1_000_000, OutputTokens: 1_000_000, CacheReadTokens: 1_000_000, CacheWriteTokens: 1_000_000,
	})
	if math.Abs(cAstra63Base-58.40) > 1e-6 || math.Abs(cAstra63Long-96.80) > 1e-6 || math.Abs(cAstra63FastLong-193.60) > 1e-6 {
		t.Fatalf("gpt-6.3-astra costs=(base=%.4f, long=%.4f, fastLong=%.4f), want (58.40, 96.80, 193.60)", cAstra63Base, cAstra63Long, cAstra63FastLong)
	}

	// 10. Gemini 4 Carbon Dec 2026 price step ($2/$10 -> $4/$20) & Gemini 3.8 Flash Jan 2027 step ($0.75/$3.75 -> $1.50/$7.50)
	cCarbonNov, _ := book.ComputeSliceCost(HourlySessionRecord{
		Model: "gemini-4-carbon", HourBucket: time.Date(2026, 11, 25, 0, 0, 0, 0, time.UTC),
		InputTokens: 1_000_000, OutputTokens: 1_000_000,
	})
	cCarbonDec, _ := book.ComputeSliceCost(HourlySessionRecord{
		Model: "gemini-4-carbon", HourBucket: time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC),
		InputTokens: 1_000_000, OutputTokens: 1_000_000,
	})
	cFlash38Dec, _ := book.ComputeSliceCost(HourlySessionRecord{
		Model: "gemini-3.8-flash", HourBucket: time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC),
		InputTokens: 1_000_000, OutputTokens: 1_000_000,
	})
	cFlash38Jan27, _ := book.ComputeSliceCost(HourlySessionRecord{
		Model: "gemini-3.8-flash", HourBucket: time.Date(2027, 1, 2, 0, 0, 0, 0, time.UTC),
		InputTokens: 1_000_000, OutputTokens: 1_000_000,
	})
	if math.Abs(cCarbonNov-12.00) > 1e-6 || math.Abs(cCarbonDec-24.00) > 1e-6 || math.Abs(cFlash38Dec-4.50) > 1e-6 || math.Abs(cFlash38Jan27-9.00) > 1e-6 {
		t.Fatalf("gemini versioned costs=(carbonNov=%.2f, carbonDec=%.2f, f38Dec=%.2f, f38Jan27=%.2f), want (12, 24, 4.5, 9)", cCarbonNov, cCarbonDec, cFlash38Dec, cFlash38Jan27)
	}

	// 11. Gemini Helium ($1.50/$7.50, cache read $0.075)
	cHelium, _ := book.ComputeSliceCost(HourlySessionRecord{
		Model: "google-antigravity/gemini-helium-high", HourBucket: time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC),
		InputTokens: 1_000_000, OutputTokens: 1_000_000, CacheReadTokens: 1_000_000,
	})
	if math.Abs(cHelium-9.075) > 1e-6 {
		t.Fatalf("gemini-helium cost=%.4f, want 9.075", cHelium)
	}
}

func TestIngestSkipsPiToolsSummariesBucket(t *testing.T) {
	store := newMemStore()
	svc := NewService(store)
	ctx := context.Background()
	bucket := time.Date(2026, 11, 26, 10, 0, 0, 0, time.UTC)

	resp, err := svc.Ingest(ctx, 1, IngestRequest{
		Device: IngestDevice{DeviceID: "dev-pi", Name: "laptop"},
		Slices: []IngestSlice{
			{
				Agent:        "pi",
				SessionID:    "pi-sess-1",
				HourBucket:   bucket,
				Model:        "tools/summaries",
				Provider:     "pi",
				InputTokens:  5000,
				OutputTokens: 200,
				RequestCount: 1,
				FirstEventAt: bucket.Add(5 * time.Minute),
				LastEventAt:  bucket.Add(5 * time.Minute),
			},
			{
				Agent:        "pi",
				SessionID:    "pi-sess-1",
				HourBucket:   bucket,
				Model:        "claude-sonnet-4-6",
				Provider:     "anthropic",
				InputTokens:  1000,
				OutputTokens: 300,
				RequestCount: 2,
				FirstEventAt: bucket.Add(1 * time.Minute),
				LastEventAt:  bucket.Add(10 * time.Minute),
			},
		},
	})
	if err != nil {
		t.Fatalf("Ingest failed: %v", err)
	}
	if resp.Accepted != 1 {
		t.Fatalf("Accepted=%d, want 1", resp.Accepted)
	}

	summary, err := svc.Summary(ctx, 1, QueryFilter{
		Start: bucket.Add(-time.Hour),
		End:   bucket.Add(2 * time.Hour),
	})
	if err != nil {
		t.Fatalf("Summary failed: %v", err)
	}
	if len(summary.ByModel) != 1 || summary.ByModel[0].Key != "claude-sonnet-4.6" {
		t.Fatalf("ByModel=%+v, want only claude-sonnet-4.6", summary.ByModel)
	}

	migs, err := db.ParseMigrations("ai-usage", migrationsFS)
	if err != nil {
		t.Fatalf("ParseMigrations failed: %v", err)
	}
	if len(migs) < 3 {
		t.Fatalf("expected at least 3 migrations, got %d", len(migs))
	}
}

func TestCodexFastMergesDisplayAndBillsAtFastMultiplier(t *testing.T) {
	store := newMemStore()
	svc := NewService(store)
	ctx := context.Background()
	bucket := time.Date(2026, 11, 27, 8, 0, 0, 0, time.UTC)

	// Both standard and fast (priority) slices for gpt-5.4 in the same session/hour,
	// plus a date-stamped fast variant and a native "-fast" model.
	_, err := svc.Ingest(ctx, 1, IngestRequest{
		Device: IngestDevice{DeviceID: "dev-codex", Name: "workstation"},
		Slices: []IngestSlice{
			{
				Agent:        "codex",
				SessionID:    "rollout-fast-1",
				HourBucket:   bucket,
				Model:        "gpt-5.4",
				Provider:     "openai",
				InputTokens:  1_000_000,
				RequestCount: 1,
				FirstEventAt: bucket.Add(1 * time.Minute),
				LastEventAt:  bucket.Add(2 * time.Minute),
			},
			{
				Agent:        "codex",
				SessionID:    "rollout-fast-1",
				HourBucket:   bucket,
				Model:        "gpt-5.4:fast",
				Provider:     "openai",
				InputTokens:  1_000_000,
				RequestCount: 1,
				FirstEventAt: bucket.Add(3 * time.Minute),
				LastEventAt:  bucket.Add(4 * time.Minute),
			},
			{
				Agent:        "codex",
				SessionID:    "rollout-fast-1",
				HourBucket:   bucket,
				Model:        "gpt-5.4-2026-03-05:fast",
				Provider:     "openai",
				InputTokens:  1_000_000,
				RequestCount: 1,
				FirstEventAt: bucket.Add(5 * time.Minute),
				LastEventAt:  bucket.Add(6 * time.Minute),
			},
			{
				Agent:        "opencode",
				SessionID:    "sess-grok",
				HourBucket:   bucket,
				Model:        "x-ai/grok-4-fast",
				Provider:     "xai",
				InputTokens:  1_000_000,
				RequestCount: 1,
				FirstEventAt: bucket.Add(7 * time.Minute),
				LastEventAt:  bucket.Add(8 * time.Minute),
			},
		},
	})
	if err != nil {
		t.Fatalf("Ingest failed: %v", err)
	}

	summary, err := svc.Summary(ctx, 1, QueryFilter{
		Start: bucket.Add(-time.Hour),
		End:   bucket.Add(2 * time.Hour),
	})
	if err != nil {
		t.Fatalf("Summary failed: %v", err)
	}

	// Filters.Models and ByModel must merge gpt-5.4:fast and gpt-5.4-2026-03-05:fast into gpt-5.4,
	// while preserving native grok-4-fast untouched.
	if len(summary.Filters.Models) != 2 || summary.Filters.Models[0] != "gpt-5.4" || summary.Filters.Models[1] != "grok-4-fast" {
		t.Fatalf("Filters.Models=%v, want [gpt-5.4 grok-4-fast]", summary.Filters.Models)
	}
	if len(summary.ByModel) != 2 {
		t.Fatalf("ByModel=%+v, want 2 merged models", summary.ByModel)
	}
	gpt := summary.ByModel[0]
	if gpt.Key != "gpt-5.4" || gpt.Label != "gpt-5.4" || gpt.TotalTokens != 3_000_000 {
		t.Fatalf("unexpected merged gpt-5.4 item: %+v", gpt)
	}
	// gpt-5.4 base input = $2.50/M; fast = 2x ($5.00/M). Total = 2.50 + 5.00 + 5.00 = 12.50.
	if math.Abs(gpt.CostUSD-12.50) > 1e-6 {
		t.Fatalf("gpt-5.4 merged CostUSD=%.6f, want 12.50", gpt.CostUSD)
	}

	grok := summary.ByModel[1]
	if grok.Key != "grok-4-fast" || math.Abs(grok.CostUSD-0.20) > 1e-6 {
		t.Fatalf("native grok-4-fast altered unexpectedly: %+v", grok)
	}

	// Filtering by "gpt-5.4" should still include both standard and fast slices.
	sessions, err := svc.Sessions(ctx, 1, QueryFilter{
		Start: bucket.Add(-time.Hour),
		End:   bucket.Add(2 * time.Hour),
		Model: "gpt-5.4",
	}, 1, 20)
	if err != nil {
		t.Fatalf("Sessions failed: %v", err)
	}
	if len(sessions.Sessions) != 1 {
		t.Fatalf("expected 1 session, got %d", len(sessions.Sessions))
	}
	if len(sessions.Sessions[0].Models) != 1 || sessions.Sessions[0].Models[0] != "gpt-5.4" {
		t.Fatalf("session Models=%v, want [gpt-5.4]", sessions.Sessions[0].Models)
	}
	if math.Abs(sessions.Sessions[0].CostUSD-12.50) > 1e-6 {
		t.Fatalf("session CostUSD=%.6f, want 12.50", sessions.Sessions[0].CostUSD)
	}
}

func TestLongContextTierPricingAndDisplayGrouping(t *testing.T) {
	ctx := context.Background()
	store := newMemStore()
	svc := NewService(store)

	bucket := time.Date(2026, 11, 28, 10, 0, 0, 0, time.UTC)
	_, err := svc.Ingest(ctx, 1, IngestRequest{
		Device: IngestDevice{DeviceID: "dev-ctx", Name: "MacBook"},
		Slices: []IngestSlice{
			// Standard gpt-5.4: 1M in ($2.5) + 1M out ($15) + 1M cache_read ($0.25) = $17.75
			{
				Agent:           "codex",
				SessionID:       "sess-ctx-1",
				HourBucket:      bucket,
				Model:           "gpt-5.4",
				Provider:        "openai",
				InputTokens:     1_000_000,
				OutputTokens:    1_000_000,
				CacheReadTokens: 1_000_000,
				RequestCount:    1,
				FirstEventAt:    bucket.Add(1 * time.Minute),
				LastEventAt:     bucket.Add(2 * time.Minute),
			},
			// Long-context gpt-5.4 (>272k): in 2x ($5.0) + out 1.5x ($22.5) + cache_read 2x ($0.5) = $28.00
			{
				Agent:           "codex",
				SessionID:       "sess-ctx-1",
				HourBucket:      bucket,
				Model:           "gpt-5.4:ctx>272k",
				Provider:        "openai",
				InputTokens:     1_000_000,
				OutputTokens:    1_000_000,
				CacheReadTokens: 1_000_000,
				RequestCount:    1,
				FirstEventAt:    bucket.Add(3 * time.Minute),
				LastEventAt:     bucket.Add(4 * time.Minute),
			},
			// Stacked fast + long-context gpt-5.4: fast 2x on top of ctx>272k => $56.00
			{
				Agent:           "codex",
				SessionID:       "sess-ctx-1",
				HourBucket:      bucket,
				Model:           "gpt-5.4:fast:ctx>272k",
				Provider:        "openai",
				InputTokens:     1_000_000,
				OutputTokens:    1_000_000,
				CacheReadTokens: 1_000_000,
				RequestCount:    1,
				FirstEventAt:    bucket.Add(5 * time.Minute),
				LastEventAt:     bucket.Add(6 * time.Minute),
			},
			// Claude Haiku 5.5 (>100k): 5x across all => 1M in ($0.5) + 1M out ($2.5) = $3.00
			{
				Agent:        "claude",
				SessionID:    "sess-haiku-1",
				HourBucket:   bucket,
				Model:        "claude-haiku-5-5-20260901:ctx>100k",
				Provider:     "anthropic",
				InputTokens:  1_000_000,
				OutputTokens: 1_000_000,
				RequestCount: 1,
				FirstEventAt: bucket.Add(7 * time.Minute),
				LastEventAt:  bucket.Add(8 * time.Minute),
			},
			// Qwen 3.7 Flash multi-tier: >32k ($0.1 in + $0.4 out = $0.50) and >256k ($0.2 in + $0.8 out = $1.00)
			{
				Agent:        "opencode",
				SessionID:    "sess-qwen-1",
				HourBucket:   bucket,
				Model:        "qwen3.7-flash:ctx>32k",
				Provider:     "alibaba",
				InputTokens:  1_000_000,
				OutputTokens: 1_000_000,
				RequestCount: 1,
				FirstEventAt: bucket.Add(9 * time.Minute),
				LastEventAt:  bucket.Add(10 * time.Minute),
			},
			{
				Agent:        "opencode",
				SessionID:    "sess-qwen-1",
				HourBucket:   bucket,
				Model:        "qwen3.7-flash:ctx>256k",
				Provider:     "alibaba",
				InputTokens:  1_000_000,
				OutputTokens: 1_000_000,
				RequestCount: 1,
				FirstEventAt: bucket.Add(11 * time.Minute),
				LastEventAt:  bucket.Add(12 * time.Minute),
			},
		},
	})
	if err != nil {
		t.Fatalf("Ingest failed: %v", err)
	}

	summary, err := svc.Summary(ctx, 1, QueryFilter{
		Start: bucket.Add(-time.Hour),
		End:   bucket.Add(2 * time.Hour),
	})
	if err != nil {
		t.Fatalf("Summary failed: %v", err)
	}

	// Display grouping must merge all `:ctx>...` and `:fast` variants back into canonical models.
	byModel := map[string]BreakdownItem{}
	for _, item := range summary.ByModel {
		byModel[item.Key] = item
	}
	if len(byModel) != 3 {
		t.Fatalf("expected 3 merged models, got %+v", summary.ByModel)
	}
	if math.Abs(byModel["gpt-5.4"].CostUSD-(17.75+28.00+56.00)) > 1e-6 {
		t.Fatalf("gpt-5.4 CostUSD=%.6f, want 101.75", byModel["gpt-5.4"].CostUSD)
	}
	if math.Abs(byModel["claude-haiku-5.5"].CostUSD-3.00) > 1e-6 {
		t.Fatalf("claude-haiku-5.5 CostUSD=%.6f, want 3.00", byModel["claude-haiku-5.5"].CostUSD)
	}
	if math.Abs(byModel["qwen3.7-flash"].CostUSD-1.50) > 1e-6 {
		t.Fatalf("qwen3.7-flash CostUSD=%.6f, want 1.50", byModel["qwen3.7-flash"].CostUSD)
	}

	// Force overwrite of sess-ctx-1 with ONLY `gpt-5.4:ctx>272k` must purge stale `gpt-5.4` & `gpt-5.4:fast:ctx>272k`.
	_, err = svc.Ingest(ctx, 1, IngestRequest{
		Device:         IngestDevice{DeviceID: "dev-ctx", Name: "MacBook"},
		ForceOverwrite: true,
		Slices: []IngestSlice{
			{
				Agent:           "codex",
				SessionID:       "sess-ctx-1",
				HourBucket:      bucket,
				Model:           "gpt-5.4:ctx>272k",
				Provider:        "openai",
				InputTokens:     1_000_000,
				OutputTokens:    1_000_000,
				CacheReadTokens: 1_000_000,
				RequestCount:    1,
				FirstEventAt:    bucket.Add(3 * time.Minute),
				LastEventAt:     bucket.Add(4 * time.Minute),
			},
		},
	})
	if err != nil {
		t.Fatalf("ForceOverwrite Ingest failed: %v", err)
	}
	detail, err := svc.SessionDetail(ctx, 1, "sess-ctx-1", "dev-ctx")
	if err != nil {
		t.Fatalf("SessionDetail failed: %v", err)
	}
	if len(detail.Slices) != 1 || detail.Slices[0].RawModel != "gpt-5.4:ctx>272k" {
		t.Fatalf("stale models were not cleaned on force_overwrite: %+v", detail.Slices)
	}
}

func TestAgentNamingPreservesSurfacesAndCleansLegacyAntigravity(t *testing.T) {
	ctx := context.Background()
	store := newMemStore()
	svc := NewService(store)

	bucket := time.Date(2026, 11, 29, 8, 0, 0, 0, time.UTC)

	// Simulate a legacy slice previously folded into `agent = "antigravity"`.
	_, err := svc.Ingest(ctx, 1, IngestRequest{
		Device: IngestDevice{DeviceID: "dev-ag", Name: "Workstation"},
		Slices: []IngestSlice{
			{
				Agent:        "antigravity",
				SessionID:    "ag-cli-uuid-1",
				HourBucket:   bucket,
				Model:        "gemini-3.1-pro",
				Provider:     "google",
				InputTokens:  500_000,
				OutputTokens: 100_000,
				RequestCount: 2,
				FirstEventAt: bucket.Add(1 * time.Minute),
				LastEventAt:  bucket.Add(5 * time.Minute),
			},
		},
	})
	if err != nil {
		t.Fatalf("legacy Ingest failed: %v", err)
	}

	// Re-sync with upgraded collector preserving distinct surfaces: antigravity-cli, antigravity-extension, claude_code, codex.
	_, err = svc.Ingest(ctx, 1, IngestRequest{
		Device:         IngestDevice{DeviceID: "dev-ag", Name: "Workstation"},
		ForceOverwrite: true,
		Slices: []IngestSlice{
			{
				Agent:        "antigravity-cli",
				SessionID:    "ag-cli-uuid-1",
				HourBucket:   bucket,
				Model:        "gemini-3.1-pro:ctx>200k",
				Provider:     "google",
				InputTokens:  500_000,
				OutputTokens: 100_000,
				RequestCount: 2,
				FirstEventAt: bucket.Add(1 * time.Minute),
				LastEventAt:  bucket.Add(5 * time.Minute),
			},
			{
				Agent:        "antigravity-extension",
				SessionID:    "ag-ext-uuid-2",
				HourBucket:   bucket,
				Model:        "gemini-3.1-pro",
				Provider:     "google",
				InputTokens:  200_000,
				OutputTokens: 50_000,
				RequestCount: 1,
				FirstEventAt: bucket.Add(10 * time.Minute),
				LastEventAt:  bucket.Add(12 * time.Minute),
			},
			{
				Agent:        "claude_code",
				SessionID:    "cc-uuid-3",
				HourBucket:   bucket,
				Model:        "claude-sonnet-4-6",
				Provider:     "anthropic",
				InputTokens:  100_000,
				OutputTokens: 20_000,
				RequestCount: 1,
				FirstEventAt: bucket.Add(15 * time.Minute),
				LastEventAt:  bucket.Add(16 * time.Minute),
			},
			{
				Agent:        "codex",
				SessionID:    "cdx-uuid-4",
				HourBucket:   bucket,
				Model:        "gpt-5.4",
				Provider:     "openai",
				InputTokens:  100_000,
				OutputTokens: 20_000,
				RequestCount: 1,
				FirstEventAt: bucket.Add(20 * time.Minute),
				LastEventAt:  bucket.Add(21 * time.Minute),
			},
		},
	})
	if err != nil {
		t.Fatalf("upgraded Ingest failed: %v", err)
	}

	summary, err := svc.Summary(ctx, 1, QueryFilter{
		Start: bucket.Add(-time.Hour),
		End:   bucket.Add(2 * time.Hour),
	})
	if err != nil {
		t.Fatalf("Summary failed: %v", err)
	}

	// Legacy folded `antigravity` row for `ag-cli-uuid-1` must be gone (no double counting).
	if summary.SessionCount != 4 {
		t.Fatalf("SessionCount=%d, want 4 (legacy antigravity row should be purged)", summary.SessionCount)
	}
	wantLabels := map[string]string{
		"antigravity-cli":       "Antigravity CLI",
		"antigravity-extension": "Antigravity IDE Extension",
		"claude":                "Claude Code",
		"codex":                 "Codex",
	}
	for k, want := range wantLabels {
		if got := summary.Filters.AgentLabels[k]; got != want {
			t.Fatalf("AgentLabels[%q]=%q, want %q", k, got, want)
		}
	}
	if _, leaked := summary.Filters.AgentLabels["antigravity"]; leaked {
		t.Fatalf("unexpected legacy antigravity entry remained: %+v", summary.Filters.AgentLabels)
	}

	// Filtering by display name ("Antigravity CLI") should resolve to canonical slug `antigravity-cli`.
	filtered, err := svc.Sessions(ctx, 1, QueryFilter{
		Start: bucket.Add(-time.Hour),
		End:   bucket.Add(2 * time.Hour),
		Agent: "Antigravity CLI",
	}, 1, 20)
	if err != nil {
		t.Fatalf("Sessions failed: %v", err)
	}
	if len(filtered.Sessions) != 1 || filtered.Sessions[0].Agent != "antigravity-cli" || filtered.Sessions[0].AgentLabel != "Antigravity CLI" {
		t.Fatalf("unexpected filtered session: %+v", filtered.Sessions)
	}

	// Trends grouped by agent should use canonical display names.
	trends, err := svc.Trends(ctx, 1, QueryFilter{
		Start: bucket.Add(-time.Hour),
		End:   bucket.Add(2 * time.Hour),
	}, "hour", "agent")
	if err != nil {
		t.Fatalf("Trends failed: %v", err)
	}
	seriesSet := map[string]bool{}
	for _, k := range trends.SeriesKeys {
		seriesSet[k] = true
	}
	for _, want := range []string{"Antigravity CLI", "Antigravity IDE Extension", "Claude Code", "Codex"} {
		if !seriesSet[want] {
			t.Fatalf("Trends SeriesKeys=%v missing %q", trends.SeriesKeys, want)
		}
	}
}

func BenchmarkPriceBook10kSlices(b *testing.B) {
	holidays := map[string]struct{}{"2026-10-01": {}}
	catalog := compileCatalog(builtinBillingCatalog, map[string]TimeTagger{
		"deepseek-v4": NewCNPeakOffpeakTagger(holidays),
	}, loadEmbeddedCatalogPrices(embeddedModelPricesJSON))

	models := []string{
		"anthropic/claude-opus-5-5-20261001",
		"openai/gpt-5.4-fast",
		"deepseek/deepseek-v4",
		"google-antigravity/gemini-4-neon-high",
		"x-ai/grok-code-fast",
		"zai-org/glm-5.3",
	}
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	rows := make([]HourlySessionRecord, 10_000)
	for i := range rows {
		rows[i] = HourlySessionRecord{
			Model:           models[i%len(models)],
			HourBucket:      base.Add(time.Duration(i) * time.Hour),
			InputTokens:     50_000,
			OutputTokens:    10_000,
			CacheReadTokens: 200_000,
		}
	}

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		book := newPriceBookWithCatalog(catalog, nil, nil)
		var total float64
		for _, r := range rows {
			c, _ := book.ComputeSliceCost(r)
			total += c
		}
		if total <= 0 {
			b.Fatal("expected positive total")
		}
	}
}
