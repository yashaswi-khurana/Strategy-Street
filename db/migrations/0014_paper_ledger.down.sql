DROP TRIGGER IF EXISTS trg_paper_ledger_immutable ON paper_ledger_events;
DROP FUNCTION IF EXISTS prevent_paper_ledger_mutation();
DROP TABLE IF EXISTS paper_ledger_events;
DROP TABLE IF EXISTS paper_trades;
DROP INDEX IF EXISTS idx_paper_orders_resting;
DROP TABLE IF EXISTS paper_orders;
DROP TABLE IF EXISTS paper_bar_evaluations;
