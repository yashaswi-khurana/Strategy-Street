-- Store Upstox's last_price as a fallback when no local candles exist yet.
ALTER TABLE portfolio_holdings ADD COLUMN IF NOT EXISTS last_price NUMERIC(18,4);
