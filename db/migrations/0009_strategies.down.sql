DROP TRIGGER IF EXISTS trg_strategy_versions_immutable ON strategy_versions;
DROP FUNCTION IF EXISTS prevent_strategy_version_mutation();
DROP TABLE IF EXISTS strategy_version_validations;
DROP TABLE IF EXISTS strategy_versions;
DROP TABLE IF EXISTS strategies;
