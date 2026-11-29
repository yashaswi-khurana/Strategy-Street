package httpx

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
)

// Diagnostic matches the SS-014 AST validator diagnostic contract.
type Diagnostic struct {
	RuleID     string `json:"rule_id"`
	Severity   string `json:"severity"`
	Line       int    `json:"line"`
	Col        int    `json:"col"`
	Message    string `json:"message"`
	Suggestion string `json:"suggestion"`
	DocsURL    string `json:"docs_url,omitempty"`
}

// ValidationResult is returned by ValidatorClient.ValidateCode.
type ValidationResult struct {
	RulesVersion string         `json:"rules_version"`
	Valid        bool           `json:"valid"`
	Diagnostics  []Diagnostic   `json:"diagnostics"`
	Stats        map[string]int `json:"stats,omitempty"`
	ASTHash      string         `json:"ast_hash"`
}

// ValidatorClient validates Python strategy code without executing it in Go.
type ValidatorClient interface {
	ValidateCode(ctx context.Context, pythonCode string) (ValidationResult, error)
}

// LocalValidatorClient shells out to the Python AST validator in dev environments.
type LocalValidatorClient struct {
	PythonBin string
	EngineDir string
}

// ValidateCode runs `python -m engine.sandbox.ast_validator --json --with-hash` on a temp file.
func (c *LocalValidatorClient) ValidateCode(ctx context.Context, pythonCode string) (ValidationResult, error) {
	py := c.PythonBin
	if py == "" {
		py = "python3"
	}
	tmp, err := os.CreateTemp("", "ss-validate-*.py")
	if err != nil {
		return ValidationResult{}, fmt.Errorf("create temp file: %w", err)
	}
	tmpPath := tmp.Name()
	defer func() { _ = os.Remove(tmpPath) }()

	if _, err := tmp.WriteString(pythonCode); err != nil {
		_ = tmp.Close()
		return ValidationResult{}, fmt.Errorf("write temp file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return ValidationResult{}, fmt.Errorf("close temp file: %w", err)
	}

	cmd := exec.CommandContext(ctx, py, "-m", "engine.sandbox.ast_validator", "--json", "--with-hash", tmpPath)
	if c.EngineDir != "" {
		cmd.Dir = c.EngineDir
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	runErr := cmd.Run()
	// ast_validator exits 1 when code is invalid (still emits valid JSON on stdout).
	var exitErr *exec.ExitError
	if runErr != nil && (!errors.As(runErr, &exitErr) || exitErr.ExitCode() != 1) {
		return ValidationResult{}, fmt.Errorf("validator execution failed: %w: %s", runErr, stderr.String())
	}

	var res ValidationResult
	if err := json.Unmarshal(stdout.Bytes(), &res); err != nil {
		return ValidationResult{}, fmt.Errorf("parse validator output: %w", err)
	}
	if res.Diagnostics == nil {
		res.Diagnostics = []Diagnostic{}
	}
	return res, nil
}
