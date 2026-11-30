package strategies

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Store defines persistence operations for strategies and immutable versions.
type Store interface {
	CreateStrategy(ctx context.Context, in CreateStrategyInput) (CreateStrategyOutput, error)
	CreateVersion(ctx context.Context, in CreateVersionInput) (CreateVersionOutput, error)
	ListStrategies(ctx context.Context, userID string) ([]Strategy, error)
	GetStrategy(ctx context.Context, userID, strategyID string, includeVersions bool) (Strategy, error)
	UpdateStrategyMetadata(ctx context.Context, userID, strategyID string, name, description *string) (Strategy, error)
	DeleteStrategy(ctx context.Context, userID, strategyID string) error
	ListVersions(ctx context.Context, userID, strategyID string) ([]StrategyVersion, error)
	GetVersion(ctx context.Context, userID, versionID string) (StrategyVersion, error)
}

// PostgresStore implements Store on top of pgxpool.Pool.
type PostgresStore struct {
	pool *pgxpool.Pool
}

// NewPostgresStore constructs a PostgresStore.
func NewPostgresStore(pool *pgxpool.Pool) *PostgresStore {
	return &PostgresStore{pool: pool}
}

func isUniqueViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505"
}

func marshalParams(params map[string]any) ([]byte, error) {
	if params == nil {
		return []byte("{}"), nil
	}
	return json.Marshal(params)
}

func defaultJSON(raw json.RawMessage, fallback string) []byte {
	if len(raw) == 0 {
		return []byte(fallback)
	}
	return raw
}

func (s *PostgresStore) CreateStrategy(ctx context.Context, in CreateStrategyInput) (CreateStrategyOutput, error) {
	paramsBytes, err := marshalParams(in.Parameters)
	if err != nil {
		return CreateStrategyOutput{}, fmt.Errorf("marshal parameters: %w", err)
	}

	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return CreateStrategyOutput{}, fmt.Errorf("begin tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var strategyID string
	err = tx.QueryRow(ctx, `
		INSERT INTO strategies (user_id, name, description, current_version)
		VALUES ($1, $2, $3, 1)
		RETURNING id::text
	`, in.UserID, in.Name, in.Description).Scan(&strategyID)
	if err != nil {
		if isUniqueViolation(err) {
			return CreateStrategyOutput{}, ErrDuplicateStrategyName
		}
		return CreateStrategyOutput{}, fmt.Errorf("insert strategy: %w", err)
	}

	var versionID string
	err = tx.QueryRow(ctx, `
		INSERT INTO strategy_versions (
			strategy_id, version_number, python_code, parameters_json, ast_hash, rules_version
		)
		VALUES ($1::uuid, 1, $2, $3::jsonb, $4, $5)
		RETURNING id::text
	`, strategyID, in.PythonCode, paramsBytes, in.ASTHash, in.RulesVersion).Scan(&versionID)
	if err != nil {
		return CreateStrategyOutput{}, fmt.Errorf("insert version 1: %w", err)
	}

	_, err = tx.Exec(ctx, `
		INSERT INTO strategy_version_validations (
			strategy_version_id, rules_version, valid, diagnostics_json, stats_json
		)
		VALUES ($1::uuid, $2, true, $3::jsonb, $4::jsonb)
	`, versionID, in.RulesVersion, defaultJSON(in.DiagnosticsJSON, "[]"), defaultJSON(in.StatsJSON, "{}"))
	if err != nil {
		return CreateStrategyOutput{}, fmt.Errorf("insert validation snapshot: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return CreateStrategyOutput{}, fmt.Errorf("commit create strategy: %w", err)
	}

	return CreateStrategyOutput{
		StrategyID:    strategyID,
		VersionID:     versionID,
		VersionNumber: 1,
		ASTHash:       in.ASTHash,
	}, nil
}

func (s *PostgresStore) CreateVersion(ctx context.Context, in CreateVersionInput) (CreateVersionOutput, error) {
	paramsBytes, err := marshalParams(in.Parameters)
	if err != nil {
		return CreateVersionOutput{}, fmt.Errorf("marshal parameters: %w", err)
	}

	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return CreateVersionOutput{}, fmt.Errorf("begin tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// Lock parent strategy row to serialize concurrent version creations (gap-free numbering).
	var currentVer int
	err = tx.QueryRow(ctx, `
		SELECT current_version
		FROM strategies
		WHERE id = $1::uuid AND user_id = $2 AND deleted_at IS NULL
		FOR UPDATE
	`, in.StrategyID, in.UserID).Scan(&currentVer)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return CreateVersionOutput{}, ErrNotFound
		}
		return CreateVersionOutput{}, fmt.Errorf("lock strategy: %w", err)
	}

	// Idempotent check: if ast_hash already exists for this strategy, return existing version.
	var existingID string
	var existingVer int
	err = tx.QueryRow(ctx, `
		SELECT id::text, version_number
		FROM strategy_versions
		WHERE strategy_id = $1::uuid AND ast_hash = $2
	`, in.StrategyID, in.ASTHash).Scan(&existingID, &existingVer)
	if err == nil {
		return CreateVersionOutput{
			StrategyID:    in.StrategyID,
			VersionID:     existingID,
			VersionNumber: existingVer,
			ASTHash:       in.ASTHash,
			Idempotent:    true,
		}, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return CreateVersionOutput{}, fmt.Errorf("check ast_hash idempotency: %w", err)
	}

	nextVer := currentVer + 1
	var versionID string
	err = tx.QueryRow(ctx, `
		INSERT INTO strategy_versions (
			strategy_id, version_number, python_code, parameters_json, ast_hash, rules_version
		)
		VALUES ($1::uuid, $2, $3, $4::jsonb, $5, $6)
		RETURNING id::text
	`, in.StrategyID, nextVer, in.PythonCode, paramsBytes, in.ASTHash, in.RulesVersion).Scan(&versionID)
	if err != nil {
		return CreateVersionOutput{}, fmt.Errorf("insert strategy version: %w", err)
	}

	_, err = tx.Exec(ctx, `
		INSERT INTO strategy_version_validations (
			strategy_version_id, rules_version, valid, diagnostics_json, stats_json
		)
		VALUES ($1::uuid, $2, true, $3::jsonb, $4::jsonb)
	`, versionID, in.RulesVersion, defaultJSON(in.DiagnosticsJSON, "[]"), defaultJSON(in.StatsJSON, "{}"))
	if err != nil {
		return CreateVersionOutput{}, fmt.Errorf("insert validation snapshot: %w", err)
	}

	_, err = tx.Exec(ctx, `
		UPDATE strategies
		SET current_version = $1, updated_at = now()
		WHERE id = $2::uuid
	`, nextVer, in.StrategyID)
	if err != nil {
		return CreateVersionOutput{}, fmt.Errorf("update current_version: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return CreateVersionOutput{}, fmt.Errorf("commit create version: %w", err)
	}

	return CreateVersionOutput{
		StrategyID:    in.StrategyID,
		VersionID:     versionID,
		VersionNumber: nextVer,
		ASTHash:       in.ASTHash,
		Idempotent:    false,
	}, nil
}

func (s *PostgresStore) ListStrategies(ctx context.Context, userID string) ([]Strategy, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT s.id::text, s.user_id, s.name, s.description, s.current_version,
		       COALESCE(sv.id::text, ''), s.created_at, s.updated_at
		FROM strategies s
		LEFT JOIN strategy_versions sv
		  ON sv.strategy_id = s.id AND sv.version_number = s.current_version
		WHERE s.user_id = $1 AND s.deleted_at IS NULL
		ORDER BY s.created_at DESC, s.name ASC
	`, userID)
	if err != nil {
		return nil, fmt.Errorf("list strategies: %w", err)
	}
	defer rows.Close()

	out := make([]Strategy, 0)
	for rows.Next() {
		var st Strategy
		if err := rows.Scan(
			&st.ID, &st.UserID, &st.Name, &st.Description,
			&st.CurrentVersion, &st.LatestVersionID, &st.CreatedAt, &st.UpdatedAt,
		); err != nil {
			return nil, fmt.Errorf("scan strategy: %w", err)
		}
		out = append(out, st)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate strategies: %w", err)
	}
	return out, nil
}

func (s *PostgresStore) GetStrategy(ctx context.Context, userID, strategyID string, includeVersions bool) (Strategy, error) {
	var st Strategy
	err := s.pool.QueryRow(ctx, `
		SELECT id::text, user_id, name, description, current_version, created_at, updated_at
		FROM strategies
		WHERE id = $1::uuid AND user_id = $2 AND deleted_at IS NULL
	`, strategyID, userID).Scan(
		&st.ID, &st.UserID, &st.Name, &st.Description,
		&st.CurrentVersion, &st.CreatedAt, &st.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return Strategy{}, ErrNotFound
		}
		return Strategy{}, fmt.Errorf("get strategy: %w", err)
	}

	if includeVersions {
		vers, err := s.ListVersions(ctx, userID, strategyID)
		if err != nil {
			return Strategy{}, err
		}
		st.Versions = vers
	}
	return st, nil
}

func (s *PostgresStore) UpdateStrategyMetadata(
	ctx context.Context,
	userID, strategyID string,
	name, description *string,
) (Strategy, error) {
	var st Strategy
	err := s.pool.QueryRow(ctx, `
		UPDATE strategies
		SET
			name = COALESCE($3, name),
			description = COALESCE($4, description),
			updated_at = now()
		WHERE id = $1::uuid AND user_id = $2 AND deleted_at IS NULL
		RETURNING id::text, user_id, name, description, current_version, created_at, updated_at
	`, strategyID, userID, name, description).Scan(
		&st.ID, &st.UserID, &st.Name, &st.Description,
		&st.CurrentVersion, &st.CreatedAt, &st.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return Strategy{}, ErrNotFound
		}
		if isUniqueViolation(err) {
			return Strategy{}, ErrDuplicateStrategyName
		}
		return Strategy{}, fmt.Errorf("update strategy metadata: %w", err)
	}
	return st, nil
}

// DeleteStrategy soft-deletes a strategy so its immutable versions and any
// backtest/paper history remain intact. Returns ErrNotFound if it is already
// deleted or does not belong to the user.
func (s *PostgresStore) DeleteStrategy(ctx context.Context, userID, strategyID string) error {
	tag, err := s.pool.Exec(ctx, `
		UPDATE strategies
		SET deleted_at = now(), updated_at = now()
		WHERE id = $1::uuid AND user_id = $2 AND deleted_at IS NULL
	`, strategyID, userID)
	if err != nil {
		return fmt.Errorf("delete strategy: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	// Best-effort: drop the strategy from the best-strategies leaderboard now.
	// A failed refresh is non-fatal; the next backtest finalisation refreshes it.
	_, _ = s.pool.Exec(ctx, `REFRESH MATERIALIZED VIEW mv_best_strategy_per_stock`)
	return nil
}

func (s *PostgresStore) ListVersions(ctx context.Context, userID, strategyID string) ([]StrategyVersion, error) {
	var exists bool
	err := s.pool.QueryRow(ctx, `
		SELECT EXISTS(SELECT 1 FROM strategies WHERE id = $1::uuid AND user_id = $2 AND deleted_at IS NULL)
	`, strategyID, userID).Scan(&exists)
	if err != nil {
		return nil, fmt.Errorf("check strategy ownership: %w", err)
	}
	if !exists {
		return nil, ErrNotFound
	}

	rows, err := s.pool.Query(ctx, `
		SELECT id::text, strategy_id::text, version_number, python_code,
		       parameters_json, ast_hash, rules_version, created_at
		FROM strategy_versions
		WHERE strategy_id = $1::uuid
		ORDER BY version_number DESC
	`, strategyID)
	if err != nil {
		return nil, fmt.Errorf("list versions: %w", err)
	}
	defer rows.Close()

	out := make([]StrategyVersion, 0)
	for rows.Next() {
		var v StrategyVersion
		var paramsRaw []byte
		if err := rows.Scan(
			&v.ID, &v.StrategyID, &v.VersionNumber, &v.PythonCode,
			&paramsRaw, &v.ASTHash, &v.RulesVersion, &v.CreatedAt,
		); err != nil {
			return nil, fmt.Errorf("scan version: %w", err)
		}
		if len(paramsRaw) > 0 {
			if err := json.Unmarshal(paramsRaw, &v.Parameters); err != nil {
				return nil, fmt.Errorf("unmarshal version params: %w", err)
			}
		} else {
			v.Parameters = map[string]any{}
		}
		out = append(out, v)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate versions: %w", err)
	}
	return out, nil
}

func (s *PostgresStore) GetVersion(ctx context.Context, userID, versionID string) (StrategyVersion, error) {
	var v StrategyVersion
	var paramsRaw []byte
	err := s.pool.QueryRow(ctx, `
		SELECT v.id::text, v.strategy_id::text, v.version_number, v.python_code,
		       v.parameters_json, v.ast_hash, v.rules_version, v.created_at
		FROM strategy_versions v
		JOIN strategies s ON s.id = v.strategy_id
		WHERE v.id = $1::uuid AND s.user_id = $2 AND s.deleted_at IS NULL
	`, versionID, userID).Scan(
		&v.ID, &v.StrategyID, &v.VersionNumber, &v.PythonCode,
		&paramsRaw, &v.ASTHash, &v.RulesVersion, &v.CreatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return StrategyVersion{}, ErrNotFound
		}
		return StrategyVersion{}, fmt.Errorf("get version: %w", err)
	}
	if len(paramsRaw) > 0 {
		if err := json.Unmarshal(paramsRaw, &v.Parameters); err != nil {
			return StrategyVersion{}, fmt.Errorf("unmarshal version params: %w", err)
		}
	} else {
		v.Parameters = map[string]any{}
	}
	return v, nil
}
