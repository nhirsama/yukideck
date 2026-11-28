package assets

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"yukideck/internal/core/httpx"
	"yukideck/internal/modules/assets/sqlcgen"
)

// memStore is an in-memory Store implementation for fast, deterministic unit tests.
type memStore struct {
	mu         sync.Mutex
	nextID     int64
	settings   map[int64]sqlcgen.AssetsUserSetting
	categories map[int64]sqlcgen.AssetsCategory
	tags       map[int64]sqlcgen.AssetsTag
	channels   map[int64]sqlcgen.AssetsChannel
	locations  map[int64]sqlcgen.AssetsLocation
	items      map[int64]sqlcgen.AssetsItem
	itemTags   map[int64]map[int64]bool
	txs        map[int64]sqlcgen.AssetsTransaction
	rates      map[string]sqlcgen.AssetsExchangeRate
	histRates  map[string]sqlcgen.AssetsHistoricalExchangeRate
}

func newMemStore() *memStore {
	return &memStore{
		nextID:     1,
		settings:   make(map[int64]sqlcgen.AssetsUserSetting),
		categories: make(map[int64]sqlcgen.AssetsCategory),
		tags:       make(map[int64]sqlcgen.AssetsTag),
		channels:   make(map[int64]sqlcgen.AssetsChannel),
		locations:  make(map[int64]sqlcgen.AssetsLocation),
		items:      make(map[int64]sqlcgen.AssetsItem),
		itemTags:   make(map[int64]map[int64]bool),
		txs:        make(map[int64]sqlcgen.AssetsTransaction),
		rates:      make(map[string]sqlcgen.AssetsExchangeRate),
		histRates:  make(map[string]sqlcgen.AssetsHistoricalExchangeRate),
	}
}

func (m *memStore) allocID() int64 {
	id := m.nextID
	m.nextID++
	return id
}

func (m *memStore) EnsureUserSettings(_ context.Context, userID int64) (sqlcgen.AssetsUserSetting, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if s, ok := m.settings[userID]; ok {
		return s, nil
	}
	s := sqlcgen.AssetsUserSetting{
		UserID:          userID,
		DisplayCurrency: "CNY",
		CostPeriod:      "daily",
		DefaultView:     "card",
		UpdatedAt:       time.Now(),
	}
	m.settings[userID] = s
	return s, nil
}

func (m *memStore) SeedDefaultCategories(_ context.Context, userID int64, seeds []SeedCategory) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	s := m.settings[userID]
	if s.SeededCategories {
		return nil
	}
	now := time.Now()
	for i, cat := range seeds {
		pid := m.allocID()
		m.categories[pid] = sqlcgen.AssetsCategory{
			ID: pid, UserID: userID, Name: cat.Name, Icon: cat.Icon, SortOrder: int32(i), CreatedAt: now, UpdatedAt: now,
		}
		for j, child := range cat.Children {
			cid := m.allocID()
			parentCopy := pid
			m.categories[cid] = sqlcgen.AssetsCategory{
				ID: cid, UserID: userID, ParentID: &parentCopy, Name: child.Name, Icon: child.Icon, SortOrder: int32(j), CreatedAt: now, UpdatedAt: now,
			}
		}
	}
	s.SeededCategories = true
	m.settings[userID] = s
	return nil
}

func (m *memStore) UpsertUserSettings(_ context.Context, arg sqlcgen.UpsertUserSettingsParams) (sqlcgen.AssetsUserSetting, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s := m.settings[arg.UserID]
	s.UserID = arg.UserID
	s.DisplayCurrency = arg.DisplayCurrency
	s.CostPeriod = arg.CostPeriod
	s.ExcludeRetired = arg.ExcludeRetired
	s.HideAmounts = arg.HideAmounts
	s.DefaultView = arg.DefaultView
	s.UpdatedAt = time.Now()
	m.settings[arg.UserID] = s
	return s, nil
}

func (m *memStore) ListCategories(_ context.Context, userID int64) ([]sqlcgen.AssetsCategory, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]sqlcgen.AssetsCategory, 0)
	for _, c := range m.categories {
		if c.UserID == userID {
			out = append(out, c)
		}
	}
	return out, nil
}

func (m *memStore) GetCategory(_ context.Context, userID, id int64) (sqlcgen.AssetsCategory, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	c, ok := m.categories[id]
	if !ok || c.UserID != userID {
		return sqlcgen.AssetsCategory{}, httpx.NotFound("分类不存在")
	}
	return c, nil
}

func (m *memStore) CountChildCategories(_ context.Context, userID, parentID int64) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var n int64
	for _, c := range m.categories {
		if c.UserID == userID && c.ParentID != nil && *c.ParentID == parentID {
			n++
		}
	}
	return n, nil
}

func (m *memStore) CreateCategory(_ context.Context, userID int64, parentID *int64, name, icon string) (sqlcgen.AssetsCategory, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now()
	id := m.allocID()
	row := sqlcgen.AssetsCategory{ID: id, UserID: userID, ParentID: parentID, Name: name, Icon: icon, SortOrder: int32(id), CreatedAt: now, UpdatedAt: now}
	m.categories[id] = row
	return row, nil
}

func (m *memStore) UpdateCategory(_ context.Context, userID, id int64, parentID *int64, name, icon string) (sqlcgen.AssetsCategory, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	c, ok := m.categories[id]
	if !ok || c.UserID != userID {
		return sqlcgen.AssetsCategory{}, httpx.NotFound("分类不存在")
	}
	c.ParentID = parentID
	c.Name = name
	c.Icon = icon
	c.UpdatedAt = time.Now()
	m.categories[id] = c
	return c, nil
}

func (m *memStore) ReorderCategories(_ context.Context, userID int64, ids []int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i, id := range ids {
		if c, ok := m.categories[id]; ok && c.UserID == userID {
			c.SortOrder = int32(i)
			m.categories[id] = c
		}
	}
	return nil
}

func (m *memStore) DeleteCategory(_ context.Context, userID, id int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	c, ok := m.categories[id]
	if !ok || c.UserID != userID {
		return httpx.NotFound("分类不存在")
	}
	deleted := map[int64]bool{id: true}
	for cid, child := range m.categories {
		if child.UserID == userID && child.ParentID != nil && *child.ParentID == id {
			deleted[cid] = true
			delete(m.categories, cid)
		}
	}
	delete(m.categories, id)
	for iid, it := range m.items {
		if it.UserID == userID && it.CategoryID != nil && deleted[*it.CategoryID] {
			it.CategoryID = nil
			m.items[iid] = it
		}
	}
	return nil
}

func (m *memStore) ListTags(_ context.Context, userID int64) ([]sqlcgen.AssetsTag, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]sqlcgen.AssetsTag, 0)
	for _, t := range m.tags {
		if t.UserID == userID {
			out = append(out, t)
		}
	}
	return out, nil
}

func (m *memStore) ListTagsByIDs(_ context.Context, userID int64, ids []int64) ([]sqlcgen.AssetsTag, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]sqlcgen.AssetsTag, 0)
	for _, id := range ids {
		if t, ok := m.tags[id]; ok && t.UserID == userID {
			out = append(out, t)
		}
	}
	return out, nil
}

func (m *memStore) CreateTag(_ context.Context, userID int64, name, color string) (sqlcgen.AssetsTag, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, t := range m.tags {
		if t.UserID == userID && t.Name == name {
			return sqlcgen.AssetsTag{}, httpx.Conflict("同名标签已存在")
		}
	}
	id := m.allocID()
	row := sqlcgen.AssetsTag{ID: id, UserID: userID, Name: name, Color: color, CreatedAt: time.Now()}
	m.tags[id] = row
	return row, nil
}

func (m *memStore) UpdateTag(_ context.Context, userID, id int64, name, color string) (sqlcgen.AssetsTag, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.tags[id]
	if !ok || t.UserID != userID {
		return sqlcgen.AssetsTag{}, httpx.NotFound("标签不存在")
	}
	t.Name = name
	t.Color = color
	m.tags[id] = t
	return t, nil
}

func (m *memStore) DeleteTag(_ context.Context, userID, id int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.tags[id]
	if !ok || t.UserID != userID {
		return httpx.NotFound("标签不存在")
	}
	delete(m.tags, id)
	for _, ts := range m.itemTags {
		delete(ts, id)
	}
	return nil
}

func (m *memStore) ListChannels(_ context.Context, userID int64) ([]sqlcgen.AssetsChannel, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]sqlcgen.AssetsChannel, 0)
	for _, c := range m.channels {
		if c.UserID == userID {
			out = append(out, c)
		}
	}
	return out, nil
}

func (m *memStore) GetChannel(_ context.Context, userID, id int64) (sqlcgen.AssetsChannel, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	c, ok := m.channels[id]
	if !ok || c.UserID != userID {
		return sqlcgen.AssetsChannel{}, httpx.NotFound("购买渠道不存在")
	}
	return c, nil
}

func (m *memStore) CreateChannel(_ context.Context, userID int64, name string) (sqlcgen.AssetsChannel, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	id := m.allocID()
	row := sqlcgen.AssetsChannel{ID: id, UserID: userID, Name: name, CreatedAt: time.Now()}
	m.channels[id] = row
	return row, nil
}

func (m *memStore) UpdateChannel(_ context.Context, userID, id int64, name string) (sqlcgen.AssetsChannel, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	c, ok := m.channels[id]
	if !ok || c.UserID != userID {
		return sqlcgen.AssetsChannel{}, httpx.NotFound("购买渠道不存在")
	}
	c.Name = name
	m.channels[id] = c
	return c, nil
}

func (m *memStore) DeleteChannel(_ context.Context, userID, id int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	c, ok := m.channels[id]
	if !ok || c.UserID != userID {
		return httpx.NotFound("购买渠道不存在")
	}
	delete(m.channels, id)
	return nil
}

func (m *memStore) ListLocations(_ context.Context, userID int64) ([]sqlcgen.AssetsLocation, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]sqlcgen.AssetsLocation, 0)
	for _, l := range m.locations {
		if l.UserID == userID {
			out = append(out, l)
		}
	}
	return out, nil
}

func (m *memStore) GetLocation(_ context.Context, userID, id int64) (sqlcgen.AssetsLocation, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	l, ok := m.locations[id]
	if !ok || l.UserID != userID {
		return sqlcgen.AssetsLocation{}, httpx.NotFound("存放位置不存在")
	}
	return l, nil
}

func (m *memStore) CreateLocation(_ context.Context, userID int64, name string) (sqlcgen.AssetsLocation, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	id := m.allocID()
	row := sqlcgen.AssetsLocation{ID: id, UserID: userID, Name: name, CreatedAt: time.Now()}
	m.locations[id] = row
	return row, nil
}

func (m *memStore) UpdateLocation(_ context.Context, userID, id int64, name string) (sqlcgen.AssetsLocation, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	l, ok := m.locations[id]
	if !ok || l.UserID != userID {
		return sqlcgen.AssetsLocation{}, httpx.NotFound("存放位置不存在")
	}
	l.Name = name
	m.locations[id] = l
	return l, nil
}

func (m *memStore) DeleteLocation(_ context.Context, userID, id int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	l, ok := m.locations[id]
	if !ok || l.UserID != userID {
		return httpx.NotFound("存放位置不存在")
	}
	delete(m.locations, id)
	return nil
}

func (m *memStore) ListItems(_ context.Context, userID int64) ([]sqlcgen.AssetsItem, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]sqlcgen.AssetsItem, 0)
	for _, it := range m.items {
		if it.UserID == userID {
			out = append(out, it)
		}
	}
	return out, nil
}

func (m *memStore) GetItem(_ context.Context, userID, id int64) (sqlcgen.AssetsItem, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	it, ok := m.items[id]
	if !ok || it.UserID != userID {
		return sqlcgen.AssetsItem{}, httpx.NotFound("物品不存在")
	}
	return it, nil
}

func (m *memStore) CreateItemWithTags(_ context.Context, arg sqlcgen.CreateItemParams, tagIDs []int64, initialTxs []sqlcgen.CreateTransactionParams) (sqlcgen.AssetsItem, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now()
	id := m.allocID()
	it := sqlcgen.AssetsItem{
		ID: id, UserID: arg.UserID, ParentID: arg.ParentID, CategoryID: arg.CategoryID,
		ChannelID: arg.ChannelID, LocationID: arg.LocationID, Name: arg.Name, Icon: arg.Icon,
		ImageUrl: arg.ImageUrl, PriceCents: arg.PriceCents, Currency: arg.Currency, PurchasedAt: arg.PurchasedAt,
		PricingMode: arg.PricingMode, Status: arg.Status, ExpectedRetireAt: arg.ExpectedRetireAt,
		WarrantyUntil: arg.WarrantyUntil, UsageCount: arg.UsageCount,
		BillingInterval: arg.BillingInterval, BillingUnit: arg.BillingUnit,
		BillingAnchorDate: arg.BillingAnchorDate, AutoRenew: arg.AutoRenew, PaidUntil: arg.PaidUntil,
		SoldCurrency: "CNY", Note: arg.Note, SortOrder: int32(id), CreatedAt: now, UpdatedAt: now,
	}
	m.items[id] = it
	m.itemTags[id] = make(map[int64]bool)
	for _, tid := range tagIDs {
		m.itemTags[id][tid] = true
	}
	for _, txArg := range initialTxs {
		txID := m.allocID()
		m.txs[txID] = sqlcgen.AssetsTransaction{
			ID: txID, UserID: arg.UserID, ItemID: id, Type: txArg.Type,
			AmountCents: txArg.AmountCents, Currency: txArg.Currency, OccurredAt: txArg.OccurredAt,
			IncludeInCost: txArg.IncludeInCost, Note: txArg.Note, CreatedAt: now,
		}
	}
	return it, nil
}

func (m *memStore) UpdateItemWithTags(_ context.Context, arg sqlcgen.UpdateItemParams, tagIDs []int64) (sqlcgen.AssetsItem, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	it, ok := m.items[arg.ID]
	if !ok || it.UserID != arg.UserID {
		return sqlcgen.AssetsItem{}, httpx.NotFound("物品不存在")
	}
	it.ParentID = arg.ParentID
	it.CategoryID = arg.CategoryID
	it.ChannelID = arg.ChannelID
	it.LocationID = arg.LocationID
	it.Name = arg.Name
	it.Icon = arg.Icon
	it.ImageUrl = arg.ImageUrl
	it.PriceCents = arg.PriceCents
	it.Currency = arg.Currency
	it.PurchasedAt = arg.PurchasedAt
	it.PricingMode = arg.PricingMode
	it.Status = arg.Status
	it.ExpectedRetireAt = arg.ExpectedRetireAt
	it.WarrantyUntil = arg.WarrantyUntil
	it.UsageCount = arg.UsageCount
	it.BillingInterval = arg.BillingInterval
	it.BillingUnit = arg.BillingUnit
	it.BillingAnchorDate = arg.BillingAnchorDate
	it.AutoRenew = arg.AutoRenew
	it.PaidUntil = arg.PaidUntil
	it.Note = arg.Note
	it.UpdatedAt = time.Now()
	m.items[arg.ID] = it
	if tagIDs != nil {
		m.itemTags[arg.ID] = make(map[int64]bool)
		for _, tid := range tagIDs {
			m.itemTags[arg.ID][tid] = true
		}
	}
	return it, nil
}

func (m *memStore) UpdateItemPaidUntil(_ context.Context, userID, id int64, paidUntil *time.Time) (sqlcgen.AssetsItem, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	it, ok := m.items[id]
	if !ok || it.UserID != userID {
		return sqlcgen.AssetsItem{}, httpx.NotFound("物品不存在")
	}
	it.PaidUntil = paidUntil
	it.UpdatedAt = time.Now()
	m.items[id] = it
	return it, nil
}

func (m *memStore) DeleteItem(_ context.Context, userID, id int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	it, ok := m.items[id]
	if !ok || it.UserID != userID {
		return httpx.NotFound("物品不存在")
	}
	delete(m.items, id)
	delete(m.itemTags, id)
	for cid, child := range m.items {
		if child.UserID == userID && child.ParentID != nil && *child.ParentID == id {
			child.ParentID = nil
			m.items[cid] = child
		}
	}
	return nil
}

func (m *memStore) AdjustItemUsageCount(_ context.Context, userID, id int64, delta int32) (sqlcgen.AssetsItem, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	it, ok := m.items[id]
	if !ok || it.UserID != userID {
		return sqlcgen.AssetsItem{}, httpx.NotFound("物品不存在")
	}
	it.UsageCount += delta
	if it.UsageCount < 0 {
		it.UsageCount = 0
	}
	m.items[id] = it
	return it, nil
}

func (m *memStore) RetireItem(_ context.Context, arg sqlcgen.RetireItemParams) (sqlcgen.AssetsItem, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	it, ok := m.items[arg.ID]
	if !ok || it.UserID != arg.UserID {
		return sqlcgen.AssetsItem{}, httpx.NotFound("物品不存在")
	}
	it.Status = "retired"
	it.RetiredAt = arg.RetiredAt
	it.RetireReason = arg.RetireReason
	it.SoldPriceCents = arg.SoldPriceCents
	it.SoldCurrency = arg.SoldCurrency
	it.RetireNote = arg.RetireNote
	m.items[arg.ID] = it
	return it, nil
}

func (m *memStore) UnretireItem(_ context.Context, userID, id int64) (sqlcgen.AssetsItem, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	it, ok := m.items[id]
	if !ok || it.UserID != userID {
		return sqlcgen.AssetsItem{}, httpx.NotFound("物品不存在")
	}
	it.Status = "active"
	it.RetiredAt = nil
	it.RetireReason = ""
	it.SoldPriceCents = 0
	it.SoldCurrency = "CNY"
	it.RetireNote = ""
	m.items[id] = it
	return it, nil
}

func (m *memStore) ReorderItems(_ context.Context, userID int64, ids []int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i, id := range ids {
		if it, ok := m.items[id]; ok && it.UserID == userID {
			it.SortOrder = int32(i)
			m.items[id] = it
		}
	}
	return nil
}

func (m *memStore) BatchSetItemCategory(_ context.Context, userID int64, categoryID *int64, ids []int64) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var n int64
	for _, id := range ids {
		if it, ok := m.items[id]; ok && it.UserID == userID {
			it.CategoryID = categoryID
			m.items[id] = it
			n++
		}
	}
	return n, nil
}

func (m *memStore) BatchRetireItems(_ context.Context, arg sqlcgen.BatchRetireItemsParams) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var n int64
	for _, id := range arg.Column5 {
		if it, ok := m.items[id]; ok && it.UserID == arg.UserID {
			it.Status = "retired"
			it.RetiredAt = arg.RetiredAt
			it.RetireReason = arg.RetireReason
			it.RetireNote = arg.RetireNote
			m.items[id] = it
			n++
		}
	}
	return n, nil
}

func (m *memStore) BatchDeleteItems(_ context.Context, userID int64, ids []int64) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var n int64
	for _, id := range ids {
		if it, ok := m.items[id]; ok && it.UserID == userID {
			delete(m.items, id)
			n++
		}
	}
	return n, nil
}

func (m *memStore) ListItemTagsByUser(_ context.Context, userID int64) ([]sqlcgen.AssetsItemTag, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]sqlcgen.AssetsItemTag, 0)
	for itemID, tags := range m.itemTags {
		if it, ok := m.items[itemID]; ok && it.UserID == userID {
			for tid := range tags {
				out = append(out, sqlcgen.AssetsItemTag{ItemID: itemID, TagID: tid})
			}
		}
	}
	return out, nil
}

func (m *memStore) ListTransactionsByUser(_ context.Context, userID int64) ([]sqlcgen.AssetsTransaction, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]sqlcgen.AssetsTransaction, 0)
	for _, tx := range m.txs {
		if tx.UserID == userID {
			out = append(out, tx)
		}
	}
	return out, nil
}

func (m *memStore) ListTransactionsByItem(_ context.Context, userID, itemID int64) ([]sqlcgen.AssetsTransaction, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]sqlcgen.AssetsTransaction, 0)
	for _, tx := range m.txs {
		if tx.UserID == userID && tx.ItemID == itemID {
			out = append(out, tx)
		}
	}
	return out, nil
}

func (m *memStore) CreateTransaction(_ context.Context, arg sqlcgen.CreateTransactionParams) (sqlcgen.AssetsTransaction, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	id := m.allocID()
	row := sqlcgen.AssetsTransaction{
		ID: id, UserID: arg.UserID, ItemID: arg.ItemID, Type: arg.Type,
		AmountCents: arg.AmountCents, Currency: arg.Currency, OccurredAt: arg.OccurredAt,
		IncludeInCost: arg.IncludeInCost, Note: arg.Note, CreatedAt: time.Now(),
	}
	m.txs[id] = row
	return row, nil
}

func (m *memStore) UpdateTransaction(_ context.Context, arg sqlcgen.UpdateTransactionParams) (sqlcgen.AssetsTransaction, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	tx, ok := m.txs[arg.ID]
	if !ok || tx.UserID != arg.UserID || tx.ItemID != arg.ItemID {
		return sqlcgen.AssetsTransaction{}, httpx.NotFound("附加收支记录不存在")
	}
	tx.Type = arg.Type
	tx.AmountCents = arg.AmountCents
	tx.Currency = arg.Currency
	tx.OccurredAt = arg.OccurredAt
	tx.IncludeInCost = arg.IncludeInCost
	tx.Note = arg.Note
	m.txs[arg.ID] = tx
	return tx, nil
}

func (m *memStore) DeleteTransaction(_ context.Context, userID, itemID, id int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	tx, ok := m.txs[id]
	if !ok || tx.UserID != userID || tx.ItemID != itemID {
		return httpx.NotFound("附加收支记录不存在")
	}
	delete(m.txs, id)
	return nil
}

func (m *memStore) ListExchangeRates(_ context.Context, baseCurrency string) ([]sqlcgen.AssetsExchangeRate, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]sqlcgen.AssetsExchangeRate, 0)
	for _, r := range m.rates {
		if r.BaseCurrency == baseCurrency {
			out = append(out, r)
		}
	}
	return out, nil
}

func (m *memStore) UpsertExchangeRate(_ context.Context, arg sqlcgen.UpsertExchangeRateParams) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.rates[arg.BaseCurrency+"->"+arg.QuoteCurrency] = sqlcgen.AssetsExchangeRate{
		BaseCurrency:  arg.BaseCurrency,
		QuoteCurrency: arg.QuoteCurrency,
		Rate:          arg.Rate,
		Source:        arg.Source,
		FetchedAt:     arg.FetchedAt,
	}
	return nil
}

func (m *memStore) ListHistoricalExchangeRates(_ context.Context, baseCurrency string) ([]sqlcgen.AssetsHistoricalExchangeRate, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]sqlcgen.AssetsHistoricalExchangeRate, 0, len(m.histRates))
	for _, r := range m.histRates {
		if r.BaseCurrency == baseCurrency {
			out = append(out, r)
		}
	}
	return out, nil
}

func (m *memStore) UpsertHistoricalExchangeRates(_ context.Context, rows []sqlcgen.UpsertHistoricalExchangeRateParams) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, r := range rows {
		key := r.RateDate.Format(dateLayout) + ":" + r.BaseCurrency + "->" + r.QuoteCurrency
		m.histRates[key] = sqlcgen.AssetsHistoricalExchangeRate{
			RateDate:      r.RateDate,
			BaseCurrency:  r.BaseCurrency,
			QuoteCurrency: r.QuoteCurrency,
			Rate:          r.Rate,
			Source:        r.Source,
			FetchedAt:     r.FetchedAt,
		}
	}
	return nil
}

func newTestService(t *testing.T, usdPerCNY, eurPerCNY float64) (*Service, *memStore) {
	t.Helper()
	store := newMemStore()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"base": "CNY",
			"rates": map[string]float64{
				"USD": usdPerCNY,
				"EUR": eurPerCNY,
			},
		})
	}))
	t.Cleanup(srv.Close)

	rates := NewRatesProvider(store, 2*time.Second, nil)
	rates.endpoint = srv.URL
	return NewService(store, rates, nil), store
}

func TestSeedCategoriesIdempotentAndTwoLevelLimit(t *testing.T) {
	ctx := context.Background()
	svc, _ := newTestService(t, 0.14, 0.13)

	meta, err := svc.GetMeta(ctx, 1)
	if err != nil {
		t.Fatalf("GetMeta: %v", err)
	}
	if len(meta.Categories) == 0 {
		t.Fatalf("expected seeded categories on first visit")
	}

	// Find a level-1 and a level-2 category.
	var l1, l2 CategoryView
	for _, c := range meta.Categories {
		if c.ParentID == nil && l1.ID == 0 {
			l1 = c
		}
		if c.ParentID != nil && l2.ID == 0 {
			l2 = c
		}
	}
	if l1.ID == 0 || l2.ID == 0 {
		t.Fatalf("expected both level-1 and level-2 seeded categories")
	}

	// Creating level-3 under l2 must fail.
	if _, err := svc.CreateCategory(ctx, 1, UpsertCategoryInput{ParentID: &l2.ID, Name: "三级非法"}); err == nil {
		t.Fatalf("expected error creating level-3 category")
	}

	// Demoting l1 (which has children) under another level-1 must fail.
	otherL1, err := svc.CreateCategory(ctx, 1, UpsertCategoryInput{Name: "自定义一级"})
	if err != nil {
		t.Fatalf("CreateCategory: %v", err)
	}
	if _, err := svc.UpdateCategory(ctx, 1, l1.ID, UpsertCategoryInput{ParentID: &otherL1.ID, Name: l1.Name}); err == nil {
		t.Fatalf("expected error demoting category with children")
	}

	// Deleting all categories should NOT cause re-seeding on subsequent GetMeta.
	meta2, _ := svc.GetMeta(ctx, 1)
	for _, c := range meta2.Categories {
		if c.ParentID == nil {
			_ = svc.DeleteCategory(ctx, 1, c.ID)
		}
	}
	meta3, err := svc.GetMeta(ctx, 1)
	if err != nil {
		t.Fatalf("GetMeta after clear: %v", err)
	}
	if len(meta3.Categories) != 0 {
		t.Fatalf("expected 0 categories after user deleted all, got %d", len(meta3.Categories))
	}
}

func TestFinancialCalculationsMultiCurrencyAndPricingModes(t *testing.T) {
	ctx := context.Background()
	// Exact clean rates: 1 CNY = 0.1 USD (1 USD = 10 CNY), 1 CNY = 0.125 EUR (1 EUR = 8 CNY)
	svc, _ := newTestService(t, 0.1, 0.125)
	today := "2026-11-10"

	// 1. Time-based item in USD: $100 (= 1000 CNY), bought 2026-11-01 -> 10 holding days.
	//    Add extra expense 200 CNY (include_in_cost=true) and 50 CNY (include_in_cost=false), plus income 100 CNY.
	//    total_invested = 1200, total_recovered = 100, net_spent = 1100, daily_cost = 1100 / 10 = 110.
	wSoon := "2026-11-20"
	item1, err := svc.CreateItem(ctx, 1, UpsertItemInput{
		Name:          "相机机身",
		Price:         100,
		Currency:      "USD",
		PurchasedAt:   "2026-11-01",
		PricingMode:   "time",
		WarrantyUntil: &wSoon,
	}, today)
	if err != nil {
		t.Fatalf("CreateItem 1: %v", err)
	}
	incTrue := true
	incFalse := false
	if _, err := svc.CreateTransaction(ctx, 1, item1.ID, UpsertTransactionInput{
		Type: "expense", Amount: 200, Currency: "CNY", OccurredAt: "2026-11-02", IncludeInCost: &incTrue,
	}, today); err != nil {
		t.Fatalf("CreateTransaction 1: %v", err)
	}
	if _, err := svc.CreateTransaction(ctx, 1, item1.ID, UpsertTransactionInput{
		Type: "expense", Amount: 50, Currency: "CNY", OccurredAt: "2026-11-03", IncludeInCost: &incFalse,
	}, today); err != nil {
		t.Fatalf("CreateTransaction 2: %v", err)
	}
	if _, err := svc.CreateTransaction(ctx, 1, item1.ID, UpsertTransactionInput{
		Type: "income", Amount: 100, Currency: "CNY", OccurredAt: "2026-11-05",
	}, today); err != nil {
		t.Fatalf("CreateTransaction 3: %v", err)
	}

	// 2. Usage-based item in EUR: 50 EUR (= 400 CNY), used 4 times -> usage_cost = 100, excluded from summary daily cost.
	use4 := int32(4)
	item2, err := svc.CreateItem(ctx, 1, UpsertItemInput{
		Name:        "露营帐篷",
		Price:       50,
		Currency:    "EUR",
		PurchasedAt: "2026-11-01",
		PricingMode: "usage",
		UsageCount:  &use4,
	}, today)
	if err != nil {
		t.Fatalf("CreateItem 2: %v", err)
	}

	// 3. Non-priced item: 300 CNY -> included in total_asset, excluded from daily_cost.
	if _, err := svc.CreateItem(ctx, 1, UpsertItemInput{
		Name:        "纪念徽章",
		Price:       300,
		Currency:    "CNY",
		PurchasedAt: "2026-11-01",
		PricingMode: "none",
	}, today); err != nil {
		t.Fatalf("CreateItem 3: %v", err)
	}

	// 4. Retired time-based item: 500 CNY, bought 2026-10-01, retired 2026-10-10 (frozen at 10 days), sold for 200 CNY -> net = 300, daily = 30.
	item4, err := svc.CreateItem(ctx, 1, UpsertItemInput{
		Name:        "旧耳机",
		Price:       500,
		Currency:    "CNY",
		PurchasedAt: "2026-10-01",
		PricingMode: "time",
	}, today)
	if err != nil {
		t.Fatalf("CreateItem 4: %v", err)
	}
	if _, err := svc.RetireItem(ctx, 1, item4.ID, RetireItemInput{
		RetiredAt:    "2026-10-10",
		RetireReason: "sold",
		SoldPrice:    200,
		SoldCurrency: "CNY",
	}, today); err != nil {
		t.Fatalf("RetireItem: %v", err)
	}

	// List including retired (default)
	res, err := svc.ListItems(ctx, 1, ItemListFilter{Today: today})
	if err != nil {
		t.Fatalf("ListItems: %v", err)
	}

	byID := map[int64]ItemView{}
	for _, it := range res.Items {
		byID[it.ID] = it
	}

	got1 := byID[item1.ID]
	if got1.HoldingDays != 10 || got1.TotalInvested != 1200 || got1.TotalRecovered != 100 || got1.NetSpent != 1100 {
		t.Fatalf("item1 metrics mismatch: %+v", got1)
	}
	if got1.DailyCost == nil || math.Abs(*got1.DailyCost-110) > 0.01 {
		t.Fatalf("item1 daily_cost expected 110, got %v", got1.DailyCost)
	}
	if got1.WarrantyStatus != "expiring_soon" || got1.WarrantyDaysLeft == nil || *got1.WarrantyDaysLeft != 10 {
		t.Fatalf("item1 warranty mismatch: status=%s left=%v", got1.WarrantyStatus, got1.WarrantyDaysLeft)
	}

	got2 := byID[item2.ID]
	if got2.DailyCost != nil || got2.UsageCost == nil || math.Abs(*got2.UsageCost-100) > 0.01 {
		t.Fatalf("item2 usage cost mismatch: daily=%v usage=%v", got2.DailyCost, got2.UsageCost)
	}

	got4 := byID[item4.ID]
	if got4.HoldingDays != 10 || got4.NetSpent != 300 || got4.DailyCost == nil || math.Abs(*got4.DailyCost-30) > 0.01 {
		t.Fatalf("retired item4 metrics mismatch: %+v", got4)
	}

	// Summary including retired: total_asset = 1200 + 400 + 300 + 500 = 2400; recovered = 100 + 200 = 300; daily = 110 + 30 = 140
	if res.Summary.TotalCount != 4 || res.Summary.TotalAsset != 2400 || res.Summary.TotalRecovered != 300 || res.Summary.NetSpent != 2100 {
		t.Fatalf("summary (include retired) mismatch: %+v", res.Summary)
	}
	if res.Summary.TotalDailyCost != 140 || res.Summary.WarrantyExpiringCount != 1 {
		t.Fatalf("summary daily/warranty mismatch: %+v", res.Summary)
	}

	// Summary excluding retired: total_asset = 1200 + 400 + 300 = 1900; daily = 110
	excl := true
	resExcl, err := svc.ListItems(ctx, 1, ItemListFilter{Today: today, ExcludeRetired: &excl})
	if err != nil {
		t.Fatalf("ListItems exclude_retired: %v", err)
	}
	if resExcl.Summary.TotalCount != 3 || resExcl.Summary.TotalAsset != 1900 || resExcl.Summary.TotalDailyCost != 110 {
		t.Fatalf("summary (exclude retired) mismatch: %+v", resExcl.Summary)
	}
}

func TestSubItemsReassignCyclePreventionAndNoDoubleCounting(t *testing.T) {
	ctx := context.Background()
	svc, _ := newTestService(t, 0.14, 0.13)
	today := "2026-11-10"

	body, err := svc.CreateItem(ctx, 1, UpsertItemInput{Name: "相机机身", Price: 10000, Currency: "CNY"}, today)
	if err != nil {
		t.Fatalf("create body: %v", err)
	}
	lens, err := svc.CreateItem(ctx, 1, UpsertItemInput{Name: "定焦镜头", Price: 3000, Currency: "CNY", ParentID: &body.ID}, today)
	if err != nil {
		t.Fatalf("create lens: %v", err)
	}
	hood, err := svc.CreateItem(ctx, 1, UpsertItemInput{Name: "遮光罩", Price: 200, Currency: "CNY", ParentID: &lens.ID}, today)
	if err != nil {
		t.Fatalf("create hood: %v", err)
	}

	// Self-loop rejected
	if _, err := svc.UpdateItem(ctx, 1, body.ID, UpsertItemInput{Name: body.Name, Price: body.Price, ParentID: &body.ID}, today); err == nil {
		t.Fatalf("expected error on self parent")
	}
	// Multi-hop cycle (body -> hood -> lens -> body) rejected
	if _, err := svc.UpdateItem(ctx, 1, body.ID, UpsertItemInput{Name: body.Name, Price: body.Price, ParentID: &hood.ID}, today); err == nil {
		t.Fatalf("expected error on cyclic parent chain")
	}

	// Summary total_asset must be 10000 + 3000 + 200 = 13200 (never double-counted),
	// while body reports ChildrenCount=1, ChildrenTotalInvested=3000.
	list, err := svc.ListItems(ctx, 1, ItemListFilter{Today: today})
	if err != nil {
		t.Fatalf("ListItems: %v", err)
	}
	if list.Summary.TotalAsset != 13200 {
		t.Fatalf("expected total_asset 13200, got %v", list.Summary.TotalAsset)
	}
	detail, err := svc.GetItemDetail(ctx, 1, body.ID, today, "")
	if err != nil {
		t.Fatalf("GetItemDetail: %v", err)
	}
	if detail.Item.ChildrenCount != 1 || detail.Item.ChildrenTotalInvested != 3000 || len(detail.Children) != 1 {
		t.Fatalf("unexpected children summary: item=%+v children=%+v", detail.Item, detail.Children)
	}

	// Detach lens (parent_id = nil) works cleanly
	if _, err := svc.UpdateItem(ctx, 1, lens.ID, UpsertItemInput{Name: lens.Name, Price: lens.Price, ParentID: nil}, today); err != nil {
		t.Fatalf("detach lens: %v", err)
	}
	detail2, err := svc.GetItemDetail(ctx, 1, body.ID, today, "")
	if err != nil {
		t.Fatalf("GetItemDetail after detach: %v", err)
	}
	if detail2.Item.ChildrenCount != 0 || len(detail2.Children) != 0 {
		t.Fatalf("expected 0 children after detach, got %d", detail2.Item.ChildrenCount)
	}
}

func TestRatesFallbackWhenUpstreamUnavailable(t *testing.T) {
	ctx := context.Background()
	store := newMemStore()
	rates := NewRatesProvider(store, 200*time.Millisecond, nil)
	rates.endpoint = "http://127.0.0.1:1/unreachable"

	got := rates.GetRates(ctx, false)
	if got.Source != "fallback" {
		t.Fatalf("expected fallback source, got %s", got.Source)
	}
	if got.Rates["USD"] <= 0 || got.Rates["EUR"] <= 0 {
		t.Fatalf("invalid fallback rates: %+v", got.Rates)
	}
}

func TestRecurringProrationHistoricalFXInitialTxAndSummary(t *testing.T) {
	ctx := context.Background()
	store := newMemStore()

	var histRequests int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/latest" {
			// Live rate: 1 USD = 8.0 CNY (0.125), 1 EUR = 8.0 CNY (0.125)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"base": "CNY",
				"rates": map[string]float64{
					"USD": 0.125,
					"EUR": 0.125,
				},
			})
			return
		}
		// Historical range request
		histRequests++
		_ = json.NewEncoder(w).Encode(map[string]any{
			"base": "CNY",
			"rates": map[string]map[string]float64{
				// 2026-03-10: 1 USD = 7.0 CNY (1/7)
				"2026-03-10": {"USD": 1.0 / 7.0, "EUR": 0.125},
				// 2026-04-01: 1 USD = 7.5 CNY (1/7.5)
				"2026-04-01": {"USD": 1.0 / 7.5, "EUR": 0.125},
				// 2026-05-01 (Friday): 1 USD = 8.0 CNY (1/8) -> also covers weekend 2026-05-02/03
				"2026-05-01": {"USD": 1.0 / 8.0, "EUR": 0.125},
			},
		})
	}))
	t.Cleanup(srv.Close)

	rates := NewRatesProvider(store, 2*time.Second, nil)
	rates.endpoint = srv.URL + "/v1/latest?base=CNY&symbols=USD,EUR"
	svc := NewService(store, rates, nil)

	today := "2026-05-03"
	anchor := "2026-04-01"
	autoRenew := true
	iv1 := int32(1)
	incTrue := true

	// Subscribed on 2026-03-10 ($31/month), billing day = 2026-04-01:
	// - Period 0 (prorated 2026-03-10..2026-04-01): 22/31 days * $31 = $22.00 @ 7.0 = 154.00 CNY
	// - Period 1 (full 2026-04-01..2026-05-01): $31.00 @ 7.5 = 232.50 CNY
	// - Period 2 (full 2026-05-01..2026-06-01): $31.00 @ 8.0 = 248.00 CNY
	// - Initial setup fee: $10 on 2026-03-10 @ 7.0 = 70.00 CNY
	// TotalInvested = 154 + 232.5 + 248 + 70 = 704.50 CNY
	// Ongoing monthly cost (at live 8.0): $31 * 8.0 = 248.00 CNY, yearly = 2976.00 CNY
	sub, err := svc.CreateItem(ctx, 1, UpsertItemInput{
		Name:              "海外云主机",
		Price:             31,
		Currency:          "USD",
		PurchasedAt:       "2026-03-10",
		PricingMode:       "recurring",
		BillingInterval:   &iv1,
		BillingUnit:       "month",
		BillingAnchorDate: &anchor,
		AutoRenew:         &autoRenew,
		InitialTransactions: []UpsertTransactionInput{
			{
				Type:          "expense",
				Amount:        10,
				Currency:      "USD",
				OccurredAt:    "2026-03-10",
				IncludeInCost: &incTrue,
				Note:          "初装费",
			},
		},
	}, today)
	if err != nil {
		t.Fatalf("CreateItem recurring: %v", err)
	}

	if sub.BillingCycles != 3 {
		t.Fatalf("expected 3 billing cycles, got %d", sub.BillingCycles)
	}
	if math.Abs(sub.TotalInvested-704.5) > 0.02 {
		t.Fatalf("expected total_invested 704.50, got %.2f", sub.TotalInvested)
	}
	if sub.MonthlyCost == nil || math.Abs(*sub.MonthlyCost-248.0) > 0.02 {
		t.Fatalf("expected monthly_cost 248.00, got %v", sub.MonthlyCost)
	}
	if sub.YearlyCost == nil || math.Abs(*sub.YearlyCost-2976.0) > 0.02 {
		t.Fatalf("expected yearly_cost 2976.00, got %v", sub.YearlyCost)
	}
	if sub.NextBillingDate == nil || *sub.NextBillingDate != "2026-06-01" {
		t.Fatalf("expected next_billing_date 2026-06-01, got %v", sub.NextBillingDate)
	}

	detail, err := svc.GetItemDetail(ctx, 1, sub.ID, today, "")
	if err != nil {
		t.Fatalf("GetItemDetail: %v", err)
	}
	if len(detail.BillingRecords) != 3 {
		t.Fatalf("expected 3 billing records, got %d", len(detail.BillingRecords))
	}
	if len(detail.Transactions) != 1 || math.Abs(detail.Transactions[0].ConvertedAmount-70.0) > 0.02 {
		t.Fatalf("expected initial transaction converted to 70.00 CNY, got %+v", detail.Transactions)
	}
	// Historical range should have been fetched at most once (cached in memory + DB thereafter).
	if histRequests != 1 {
		t.Fatalf("expected exactly 1 historical FX HTTP request, got %d", histRequests)
	}

	// Verify summary excludes recurring item from TotalAsset while including it in TotalInvested & MonthlyCost.
	if _, err := svc.CreateItem(ctx, 1, UpsertItemInput{
		Name:        "机械键盘",
		Price:       1000,
		Currency:    "CNY",
		PurchasedAt: "2026-05-03",
		PricingMode: "none",
	}, today); err != nil {
		t.Fatalf("CreateItem normal: %v", err)
	}
	list, err := svc.ListItems(ctx, 1, ItemListFilter{Today: today})
	if err != nil {
		t.Fatalf("ListItems: %v", err)
	}
	if math.Abs(list.Summary.TotalAsset-1000.0) > 0.01 {
		t.Fatalf("expected total_asset 1000 (excluding recurring), got %.2f", list.Summary.TotalAsset)
	}
	if math.Abs(list.Summary.TotalInvested-1704.5) > 0.02 {
		t.Fatalf("expected total_invested 1704.50, got %.2f", list.Summary.TotalInvested)
	}
	if math.Abs(list.Summary.TotalMonthlyCost-248.0) > 0.02 || math.Abs(list.Summary.TotalYearlyCost-2976.0) > 0.02 {
		t.Fatalf("expected exact summary monthly=248 yearly=2976, got %+v", list.Summary)
	}
}

func TestRecurringNonAutoRenewFixedTermAndExpiry(t *testing.T) {
	ctx := context.Background()
	svc, _ := newTestService(t, 0.14, 0.13)

	noAuto := false
	paidUntil := "2026-01-31"
	// Fixed-term annual pass: 2025-01-31 ~ 2026-01-31, 120 CNY -> expired on 2026-02-10.
	card, err := svc.CreateItem(ctx, 1, UpsertItemInput{
		Name:        "年度会员卡",
		Price:       120,
		Currency:    "CNY",
		PurchasedAt: "2025-01-31",
		PricingMode: "recurring",
		AutoRenew:   &noAuto,
		PaidUntil:   &paidUntil,
	}, "2026-02-10")
	if err != nil {
		t.Fatalf("CreateItem annual card: %v", err)
	}
	if card.BillingStatus != "expired" {
		t.Fatalf("expected expired status on 2026-02-10, got %s", card.BillingStatus)
	}
	if card.DailyCost != nil || card.MonthlyCost != nil {
		t.Fatalf("expected nil ongoing cost for expired fixed-term card, got daily=%v monthly=%v", card.DailyCost, card.MonthlyCost)
	}
	if card.BillingCycles != 1 || math.Abs(card.TotalInvested-120) > 0.01 {
		t.Fatalf("expected 1 charge & 120 invested, got cycles=%d invested=%.2f", card.BillingCycles, card.TotalInvested)
	}

	// Active fixed-term pass: 2026-01-01 ~ 2027-01-01 (exact 1 year), 120 CNY -> active on 2026-02-10.
	activeEnd := "2027-01-01"
	activeCard, err := svc.CreateItem(ctx, 1, UpsertItemInput{
		Name:        "在期年卡",
		Price:       120,
		Currency:    "CNY",
		PurchasedAt: "2026-01-01",
		PricingMode: "recurring",
		AutoRenew:   &noAuto,
		PaidUntil:   &activeEnd,
	}, "2026-02-10")
	if err != nil {
		t.Fatalf("CreateItem active annual card: %v", err)
	}
	if activeCard.BillingStatus != "active" {
		t.Fatalf("expected active status, got %s", activeCard.BillingStatus)
	}
	if math.Abs(activeCard.TotalInvested-120) > 0.01 {
		t.Fatalf("expected 120 invested (no monthly overcharging), got %.2f", activeCard.TotalInvested)
	}
	if activeCard.YearlyCost == nil || math.Abs(*activeCard.YearlyCost-120) > 0.01 || activeCard.MonthlyCost == nil || math.Abs(*activeCard.MonthlyCost-10) > 0.01 {
		t.Fatalf("expected yearly=120 monthly=10, got y=%v m=%v", activeCard.YearlyCost, activeCard.MonthlyCost)
	}
	if activeCard.BillingInterval != 1 || activeCard.BillingUnit != "year" {
		t.Fatalf("expected inferred billing cycle 1 year, got %d %s", activeCard.BillingInterval, activeCard.BillingUnit)
	}

	// 3-month quarterly pass (inclusive end 2026-01-01 ~ 2026-03-31) -> infers 3 months, 90 CNY -> 30/mo.
	qEnd := "2026-03-31"
	qCard, err := svc.CreateItem(ctx, 1, UpsertItemInput{
		Name:        "季卡",
		Price:       90,
		Currency:    "CNY",
		PurchasedAt: "2026-01-01",
		PricingMode: "recurring",
		AutoRenew:   &noAuto,
		PaidUntil:   &qEnd,
	}, "2026-01-15")
	if err != nil {
		t.Fatalf("CreateItem quarterly card: %v", err)
	}
	if qCard.BillingInterval != 3 || qCard.BillingUnit != "month" {
		t.Fatalf("expected inferred billing cycle 3 month, got %d %s", qCard.BillingInterval, qCard.BillingUnit)
	}
	if qCard.MonthlyCost == nil || math.Abs(*qCard.MonthlyCost-30.0) > 0.01 {
		t.Fatalf("expected monthly=30 for 3-month 90 CNY pass, got %v", qCard.MonthlyCost)
	}

	// Arbitrary 45-day fixed-term pass: 2026-01-01 ~ 2026-02-15, 90 CNY -> daily = 2.00.
	shortEnd := "2026-02-15"
	shortCard, err := svc.CreateItem(ctx, 1, UpsertItemInput{
		Name:        "45天体验卡",
		Price:       90,
		Currency:    "CNY",
		PurchasedAt: "2026-01-01",
		PricingMode: "recurring",
		AutoRenew:   &noAuto,
		PaidUntil:   &shortEnd,
	}, "2026-01-10")
	if err != nil {
		t.Fatalf("CreateItem short pass: %v", err)
	}
	if shortCard.DailyCost == nil || math.Abs(*shortCard.DailyCost-2.0) > 0.01 {
		t.Fatalf("expected daily=2.00 for 45-day 90 CNY pass, got %v", shortCard.DailyCost)
	}
}

func TestFrankfurterV2RUBHistoricalAndUpcomingRecurring(t *testing.T) {
	ctx := context.Background()
	store := newMemStore()

	var histRequests int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("from") != "" {
			histRequests++
			// Frankfurter v2 historical array response (with RUB)
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{"date": "2026-03-01", "base": "CNY", "quote": "USD", "rate": 0.14},
				{"date": "2026-03-01", "base": "CNY", "quote": "EUR", "rate": 0.13},
				// 1 CNY = 10 RUB -> 1000 RUB = 100 CNY
				{"date": "2026-03-01", "base": "CNY", "quote": "RUB", "rate": 10.0},
				{"date": "2026-04-01", "base": "CNY", "quote": "USD", "rate": 0.14},
				{"date": "2026-04-01", "base": "CNY", "quote": "EUR", "rate": 0.13},
				// 1 CNY = 12.5 RUB -> 1000 RUB = 80 CNY
				{"date": "2026-04-01", "base": "CNY", "quote": "RUB", "rate": 12.5},
			})
			return
		}
		// Frankfurter v2 live array response: 1 CNY = 12.5 RUB (1000 RUB = 80 CNY)
		_ = json.NewEncoder(w).Encode([]map[string]any{
			{"date": "2026-04-15", "base": "CNY", "quote": "USD", "rate": 0.14},
			{"date": "2026-04-15", "base": "CNY", "quote": "EUR", "rate": 0.13},
			{"date": "2026-04-15", "base": "CNY", "quote": "RUB", "rate": 12.5},
		})
	}))
	t.Cleanup(srv.Close)

	rates := NewRatesProvider(store, 2*time.Second, nil)
	rates.endpoint = srv.URL + "/v2/rates?base=CNY&quotes=USD,EUR,RUB"
	svc := NewService(store, rates, nil)

	today := "2026-04-15"
	iv1 := int32(1)
	auto := true

	// 1000 RUB/month from 2026-03-01:
	// - 2026-03-01 @ 10 RUB/CNY = 100 CNY
	// - 2026-04-01 @ 12.5 RUB/CNY = 80 CNY
	// TotalInvested = 180 CNY; Ongoing MonthlyCost @ live 12.5 RUB/CNY = 80 CNY.
	rubSub, err := svc.CreateItem(ctx, 1, UpsertItemInput{
		Name:            "俄区订阅",
		Price:           1000,
		Currency:        "RUB",
		PurchasedAt:     "2026-03-01",
		PricingMode:     "recurring",
		BillingInterval: &iv1,
		BillingUnit:     "month",
		AutoRenew:       &auto,
	}, today)
	if err != nil {
		t.Fatalf("CreateItem RUB: %v", err)
	}
	if rubSub.BillingCycles != 2 || math.Abs(rubSub.TotalInvested-180.0) > 0.02 {
		t.Fatalf("expected 2 cycles & 180 CNY invested, got cycles=%d invested=%.2f", rubSub.BillingCycles, rubSub.TotalInvested)
	}
	if rubSub.MonthlyCost == nil || math.Abs(*rubSub.MonthlyCost-80.0) > 0.02 {
		t.Fatalf("expected live monthly_cost 80 CNY, got %v", rubSub.MonthlyCost)
	}
	if histRequests != 1 {
		t.Fatalf("expected 1 historical v2 request, got %d", histRequests)
	}

	// Future start date -> inferred status "upcoming", 0 billed cycles, nil ongoing cost.
	upcoming, err := svc.CreateItem(ctx, 1, UpsertItemInput{
		Name:            "下月生效订阅",
		Price:           500,
		Currency:        "RUB",
		PurchasedAt:     "2026-05-01",
		PricingMode:     "recurring",
		BillingInterval: &iv1,
		BillingUnit:     "month",
		AutoRenew:       &auto,
	}, today)
	if err != nil {
		t.Fatalf("CreateItem upcoming: %v", err)
	}
	if upcoming.BillingStatus != "upcoming" || upcoming.BillingCycles != 0 || upcoming.DailyCost != nil {
		t.Fatalf("expected upcoming with 0 cycles & nil ongoing cost, got status=%s cycles=%d daily=%v", upcoming.BillingStatus, upcoming.BillingCycles, upcoming.DailyCost)
	}
}
