ALTER TABLE usage_records ADD COLUMN price_search bigint NOT NULL DEFAULT 0;
ALTER TABLE usage_records ADD COLUMN price_tiers text NOT NULL DEFAULT '';
ALTER TABLE usage_records ADD COLUMN searches bigint NOT NULL DEFAULT 0;
