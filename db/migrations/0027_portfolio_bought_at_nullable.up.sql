-- Upstox holdings do not include a purchase date, so bought_at must allow NULL.
ALTER TABLE portfolio_holdings ALTER COLUMN bought_at DROP NOT NULL;
ALTER TABLE portfolio_holdings ALTER COLUMN bought_at DROP DEFAULT;
