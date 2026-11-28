-- 1. Extend assets_items for recurring billing (subscriptions / periodic fees).
ALTER TABLE assets_items
    DROP CONSTRAINT IF EXISTS assets_items_pricing_mode_check;

ALTER TABLE assets_items
    ADD CONSTRAINT assets_items_pricing_mode_check
    CHECK (pricing_mode IN ('time', 'usage', 'none', 'recurring'));

ALTER TABLE assets_items
    ADD COLUMN IF NOT EXISTS billing_interval    INT NOT NULL DEFAULT 1 CHECK (billing_interval > 0),
    ADD COLUMN IF NOT EXISTS billing_unit        TEXT NOT NULL DEFAULT 'month' CHECK (billing_unit IN ('day', 'week', 'month', 'year')),
    ADD COLUMN IF NOT EXISTS billing_anchor_date DATE,
    ADD COLUMN IF NOT EXISTS auto_renew          BOOLEAN NOT NULL DEFAULT TRUE,
    ADD COLUMN IF NOT EXISTS paid_until          DATE;

-- 2. Global historical exchange rates cache (immutable market data, shared across users).
CREATE TABLE IF NOT EXISTS assets_historical_exchange_rates (
    rate_date       DATE NOT NULL,
    base_currency   TEXT NOT NULL DEFAULT 'CNY' CHECK (base_currency IN ('CNY', 'USD', 'EUR')),
    quote_currency  TEXT NOT NULL CHECK (quote_currency IN ('CNY', 'USD', 'EUR')),
    rate            DOUBLE PRECISION NOT NULL CHECK (rate > 0),
    source          TEXT NOT NULL DEFAULT 'live',
    fetched_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (rate_date, base_currency, quote_currency)
);

CREATE INDEX IF NOT EXISTS idx_assets_hist_rates_base_date
    ON assets_historical_exchange_rates (base_currency, rate_date DESC);
