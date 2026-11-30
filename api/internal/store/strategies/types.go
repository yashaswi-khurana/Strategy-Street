package strategies

import (
	"encoding/json"
	"errors"
	"time"
)

var (
	ErrNotFound              = errors.New("strategy or version not found")
	ErrDuplicateStrategyName = errors.New("strategy with this name already exists")
)

// Strategy represents a user-owned trading strategy metadata record.
type Strategy struct {
	ID             string            `json:"id"`
	UserID         string            `json:"user_id"`
	Name           string            `json:"name"`
	Description    string            `json:"description"`
	CurrentVersion  int               `json:"current_version"`
	LatestVersionID string            `json:"latest_version_id,omitempty"`
	CreatedAt       time.Time         `json:"created_at"`
	UpdatedAt      time.Time         `json:"updated_at"`
	Versions       []StrategyVersion `json:"versions,omitempty"`
}

// StrategyVersion represents an immutable version snapshot of Python strategy code.
type StrategyVersion struct {
	ID            string         `json:"id"`
	StrategyID    string         `json:"strategy_id"`
	VersionNumber int            `json:"version_number"`
	PythonCode    string         `json:"python_code"`
	Parameters    map[string]any `json:"parameters"`
	ASTHash       string         `json:"ast_hash"`
	RulesVersion  string         `json:"rules_version"`
	CreatedAt     time.Time      `json:"created_at"`
}

// CreateStrategyInput holds validated inputs to create a strategy and version 1.
type CreateStrategyInput struct {
	UserID          string
	Name            string
	Description     string
	PythonCode      string
	Parameters      map[string]any
	ASTHash         string
	RulesVersion    string
	DiagnosticsJSON json.RawMessage
	StatsJSON       json.RawMessage
}

// CreateStrategyOutput returns the created strategy and version 1 identifiers.
type CreateStrategyOutput struct {
	StrategyID    string `json:"strategy_id"`
	VersionID     string `json:"version_id"`
	VersionNumber int    `json:"version_number"`
	ASTHash       string `json:"ast_hash"`
}

// CreateVersionInput holds validated inputs to append a new immutable version.
type CreateVersionInput struct {
	UserID          string
	StrategyID      string
	PythonCode      string
	Parameters      map[string]any
	ASTHash         string
	RulesVersion    string
	DiagnosticsJSON json.RawMessage
	StatsJSON       json.RawMessage
}

// CreateVersionOutput returns the created (or idempotently matched) version.
type CreateVersionOutput struct {
	StrategyID    string `json:"strategy_id"`
	VersionID     string `json:"version_id"`
	VersionNumber int    `json:"version_number"`
	ASTHash       string `json:"ast_hash"`
	Idempotent    bool   `json:"idempotent"`
}
