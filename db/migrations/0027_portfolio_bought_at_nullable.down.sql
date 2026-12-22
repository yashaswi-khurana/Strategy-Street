UPDATE portfolio_holdings SET bought_at = CURRENT_DATE WHERE bought_at IS NULL;
ALTER TABLE portfolio_holdings ALTER COLUMN bought_at SET DEFAULT CURRENT_DATE;
ALTER TABLE portfolio_holdings ALTER COLUMN bought_at SET NOT NULL;
