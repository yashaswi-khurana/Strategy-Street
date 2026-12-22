-- Manual and Upstox-imported portfolio holdings per user.
CREATE TABLE IF NOT EXISTS portfolio_holdings (
  id         BIGSERIAL PRIMARY KEY,
  user_id    TEXT NOT NULL,
  stock_id   INT NOT NULL REFERENCES stocks(id),
  quantity   NUMERIC(18,4) NOT NULL CHECK (quantity > 0),
  buy_price  NUMERIC(18,4) NOT NULL CHECK (buy_price > 0),
  bought_at  DATE NOT NULL DEFAULT CURRENT_DATE,
  source     TEXT NOT NULL DEFAULT 'manual' CHECK (source IN ('manual', 'upstox')),
  created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS portfolio_holdings_user_idx ON portfolio_holdings(user_id);
