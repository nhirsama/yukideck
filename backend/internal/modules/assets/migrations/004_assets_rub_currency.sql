-- Add RUB (Russian Ruble) to all currency CHECK constraints in the assets module.

ALTER TABLE assets_user_settings
    DROP CONSTRAINT IF EXISTS assets_user_settings_display_currency_check;
ALTER TABLE assets_user_settings
    ADD CONSTRAINT assets_user_settings_display_currency_check
    CHECK (display_currency IN ('CNY', 'USD', 'EUR', 'RUB'));

ALTER TABLE assets_items
    DROP CONSTRAINT IF EXISTS assets_items_currency_check,
    DROP CONSTRAINT IF EXISTS assets_items_sold_currency_check;
ALTER TABLE assets_items
    ADD CONSTRAINT assets_items_currency_check
    CHECK (currency IN ('CNY', 'USD', 'EUR', 'RUB')),
    ADD CONSTRAINT assets_items_sold_currency_check
    CHECK (sold_currency IN ('CNY', 'USD', 'EUR', 'RUB'));

ALTER TABLE assets_transactions
    DROP CONSTRAINT IF EXISTS assets_transactions_currency_check;
ALTER TABLE assets_transactions
    ADD CONSTRAINT assets_transactions_currency_check
    CHECK (currency IN ('CNY', 'USD', 'EUR', 'RUB'));

ALTER TABLE assets_exchange_rates
    DROP CONSTRAINT IF EXISTS assets_exchange_rates_base_currency_check,
    DROP CONSTRAINT IF EXISTS assets_exchange_rates_quote_currency_check;
ALTER TABLE assets_exchange_rates
    ADD CONSTRAINT assets_exchange_rates_base_currency_check
    CHECK (base_currency IN ('CNY', 'USD', 'EUR', 'RUB')),
    ADD CONSTRAINT assets_exchange_rates_quote_currency_check
    CHECK (quote_currency IN ('CNY', 'USD', 'EUR', 'RUB'));

ALTER TABLE assets_historical_exchange_rates
    DROP CONSTRAINT IF EXISTS assets_historical_exchange_rates_base_currency_check,
    DROP CONSTRAINT IF EXISTS assets_historical_exchange_rates_quote_currency_check;
ALTER TABLE assets_historical_exchange_rates
    ADD CONSTRAINT assets_historical_exchange_rates_base_currency_check
    CHECK (base_currency IN ('CNY', 'USD', 'EUR', 'RUB')),
    ADD CONSTRAINT assets_historical_exchange_rates_quote_currency_check
    CHECK (quote_currency IN ('CNY', 'USD', 'EUR', 'RUB'));
