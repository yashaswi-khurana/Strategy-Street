-- Rollback SS-009: Drop backfill_jobs table (and its dependent indexes)
DROP TABLE IF EXISTS backfill_jobs;
