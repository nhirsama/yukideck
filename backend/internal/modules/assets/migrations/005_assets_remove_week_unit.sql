-- Remove 'week' from assets_items.billing_unit (converting any existing week rows to days * 7).

UPDATE assets_items
SET
    billing_interval = billing_interval * 7,
    billing_unit     = 'day'
WHERE billing_unit = 'week';

ALTER TABLE assets_items
    DROP CONSTRAINT IF EXISTS assets_items_billing_unit_check;

ALTER TABLE assets_items
    ADD CONSTRAINT assets_items_billing_unit_check
    CHECK (billing_unit IN ('day', 'month', 'year'));
