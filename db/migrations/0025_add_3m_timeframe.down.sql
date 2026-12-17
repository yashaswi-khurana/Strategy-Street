-- Remove 3-minute intraday continuous aggregate

SELECT remove_continuous_aggregate_policy('candles_3m', if_exists => true);
SELECT remove_compression_policy('candles_3m', if_exists => true);
DROP MATERIALIZED VIEW IF EXISTS candles_3m;

-- Restore adjusted_candles without 3m routing
CREATE OR REPLACE FUNCTION adjusted_candles(
  p_stock INT,
  p_tf TEXT,
  p_from TIMESTAMPTZ,
  p_to TIMESTAMPTZ
)
RETURNS TABLE (
  bucket_time TIMESTAMPTZ,
  open NUMERIC,
  high NUMERIC,
  low NUMERIC,
  close NUMERIC,
  volume BIGINT
)
LANGUAGE plpgsql
STABLE
AS $$
DECLARE
  v_rel TEXT;
BEGIN
  CASE p_tf
    WHEN '1s'  THEN v_rel := 'candles_1s';
    WHEN '1m'  THEN v_rel := 'candles_1m';
    WHEN '5m'  THEN v_rel := 'candles_5m';
    WHEN '10m' THEN v_rel := 'candles_10m';
    WHEN '15m' THEN v_rel := 'candles_15m';
    WHEN '30m' THEN v_rel := 'candles_30m';
    WHEN '1h'  THEN v_rel := 'candles_1h';
    WHEN '3h'  THEN v_rel := 'candles_3h';
    WHEN '1d'  THEN v_rel := 'candles_1d';
    WHEN '15d' THEN v_rel := 'candles_15d';
    WHEN '1mo' THEN v_rel := 'candles_1mo';
    WHEN '6mo' THEN v_rel := 'candles_6mo';
    WHEN '1y'  THEN v_rel := 'candles_1y';
    ELSE
      RAISE EXCEPTION 'unsupported timeframe %', p_tf;
  END CASE;

  RETURN QUERY EXECUTE format(
    'SELECT
       c.bucket_time,
       ROUND((c.open * COALESCE(adj.factor, 1.0))::NUMERIC, 4) AS open,
       ROUND((c.high * COALESCE(adj.factor, 1.0))::NUMERIC, 4) AS high,
       ROUND((c.low * COALESCE(adj.factor, 1.0))::NUMERIC, 4) AS low,
       ROUND((c.close * COALESCE(adj.factor, 1.0))::NUMERIC, 4) AS close,
       c.volume
     FROM %I c
     LEFT JOIN LATERAL (
       SELECT af.factor
       FROM adjustment_factors af
       WHERE af.stock_id = $1
         AND af.ex_date > (c.bucket_time AT TIME ZONE ''Asia/Kolkata'')::DATE
       ORDER BY af.ex_date ASC
       LIMIT 1
     ) adj ON TRUE
     WHERE c.stock_id = $1
       AND c.bucket_time >= $2
       AND c.bucket_time <= $3
     ORDER BY c.bucket_time ASC',
    v_rel
  ) USING p_stock, p_from, p_to;
END;
$$;
