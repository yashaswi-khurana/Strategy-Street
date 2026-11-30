package httpx_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/strategy-street/api/internal/httpx"
	"github.com/strategy-street/api/internal/store/strategies"
)

type memStrategyStore struct {
	mu         sync.Mutex
	strategies map[string]strategies.Strategy
	versions   map[string]strategies.StrategyVersion
	byUserName map[string]string
	deleted    map[string]bool
	seq        int
}

func newMemStrategyStore() *memStrategyStore {
	return &memStrategyStore{
		strategies: make(map[string]strategies.Strategy),
		versions:   make(map[string]strategies.StrategyVersion),
		byUserName: make(map[string]string),
		deleted:    make(map[string]bool),
	}
}

func (m *memStrategyStore) nextID(prefix string) string {
	m.seq++
	return prefix + "-" + string(rune('a'+m.seq))
}

func (m *memStrategyStore) CreateStrategy(ctx context.Context, in strategies.CreateStrategyInput) (strategies.CreateStrategyOutput, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	key := in.UserID + "|" + in.Name
	if _, ok := m.byUserName[key]; ok {
		return strategies.CreateStrategyOutput{}, strategies.ErrDuplicateStrategyName
	}
	sid := m.nextID("strat")
	vid := m.nextID("ver")
	now := time.Now().UTC()
	m.byUserName[key] = sid
	m.strategies[sid] = strategies.Strategy{
		ID: sid, UserID: in.UserID, Name: in.Name, Description: in.Description,
		CurrentVersion: 1, CreatedAt: now, UpdatedAt: now,
	}
	m.versions[vid] = strategies.StrategyVersion{
		ID: vid, StrategyID: sid, VersionNumber: 1, PythonCode: in.PythonCode,
		Parameters: in.Parameters, ASTHash: in.ASTHash, RulesVersion: in.RulesVersion, CreatedAt: now,
	}
	return strategies.CreateStrategyOutput{
		StrategyID: sid, VersionID: vid, VersionNumber: 1, ASTHash: in.ASTHash,
	}, nil
}

func (m *memStrategyStore) CreateVersion(ctx context.Context, in strategies.CreateVersionInput) (strategies.CreateVersionOutput, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	st, ok := m.strategies[in.StrategyID]
	if !ok || st.UserID != in.UserID || m.deleted[in.StrategyID] {
		return strategies.CreateVersionOutput{}, strategies.ErrNotFound
	}
	for _, v := range m.versions {
		if v.StrategyID == in.StrategyID && v.ASTHash == in.ASTHash {
			return strategies.CreateVersionOutput{
				StrategyID: in.StrategyID, VersionID: v.ID, VersionNumber: v.VersionNumber,
				ASTHash: v.ASTHash, Idempotent: true,
			}, nil
		}
	}
	st.CurrentVersion++
	st.UpdatedAt = time.Now().UTC()
	m.strategies[in.StrategyID] = st
	vid := m.nextID("ver")
	m.versions[vid] = strategies.StrategyVersion{
		ID: vid, StrategyID: in.StrategyID, VersionNumber: st.CurrentVersion,
		PythonCode: in.PythonCode, Parameters: in.Parameters, ASTHash: in.ASTHash,
		RulesVersion: in.RulesVersion, CreatedAt: st.UpdatedAt,
	}
	return strategies.CreateVersionOutput{
		StrategyID: in.StrategyID, VersionID: vid, VersionNumber: st.CurrentVersion,
		ASTHash: in.ASTHash, Idempotent: false,
	}, nil
}

func (m *memStrategyStore) ListStrategies(ctx context.Context, userID string) ([]strategies.Strategy, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]strategies.Strategy, 0)
	for id, st := range m.strategies {
		if st.UserID == userID && !m.deleted[id] {
			out = append(out, st)
		}
	}
	return out, nil
}

func (m *memStrategyStore) GetStrategy(ctx context.Context, userID, strategyID string, includeVersions bool) (strategies.Strategy, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	st, ok := m.strategies[strategyID]
	if !ok || st.UserID != userID || m.deleted[strategyID] {
		return strategies.Strategy{}, strategies.ErrNotFound
	}
	if includeVersions {
		for _, v := range m.versions {
			if v.StrategyID == strategyID {
				st.Versions = append(st.Versions, v)
			}
		}
	}
	return st, nil
}

func (m *memStrategyStore) UpdateStrategyMetadata(ctx context.Context, userID, strategyID string, name, description *string) (strategies.Strategy, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	st, ok := m.strategies[strategyID]
	if !ok || st.UserID != userID || m.deleted[strategyID] {
		return strategies.Strategy{}, strategies.ErrNotFound
	}
	if name != nil && *name != st.Name {
		if _, dup := m.byUserName[userID+"|"+*name]; dup {
			return strategies.Strategy{}, strategies.ErrDuplicateStrategyName
		}
		delete(m.byUserName, userID+"|"+st.Name)
		st.Name = *name
		m.byUserName[userID+"|"+*name] = st.ID
	}
	if description != nil {
		st.Description = *description
	}
	m.strategies[strategyID] = st
	return st, nil
}

// DeleteStrategy marks a strategy deleted and frees its name for reuse.
func (m *memStrategyStore) DeleteStrategy(ctx context.Context, userID, strategyID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	st, ok := m.strategies[strategyID]
	if !ok || st.UserID != userID || m.deleted[strategyID] {
		return strategies.ErrNotFound
	}
	m.deleted[strategyID] = true
	delete(m.byUserName, userID+"|"+st.Name)
	return nil
}

func (m *memStrategyStore) ListVersions(ctx context.Context, userID, strategyID string) ([]strategies.StrategyVersion, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	st, ok := m.strategies[strategyID]
	if !ok || st.UserID != userID || m.deleted[strategyID] {
		return nil, strategies.ErrNotFound
	}
	out := make([]strategies.StrategyVersion, 0)
	for _, v := range m.versions {
		if v.StrategyID == strategyID {
			out = append(out, v)
		}
	}
	return out, nil
}

func (m *memStrategyStore) GetVersion(ctx context.Context, userID, versionID string) (strategies.StrategyVersion, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	v, ok := m.versions[versionID]
	if !ok {
		return strategies.StrategyVersion{}, strategies.ErrNotFound
	}
	st, ok := m.strategies[v.StrategyID]
	if !ok || st.UserID != userID || m.deleted[v.StrategyID] {
		return strategies.StrategyVersion{}, strategies.ErrNotFound
	}
	return v, nil
}

type fakeValidator struct{}

func (f fakeValidator) ValidateCode(ctx context.Context, code string) (httpx.ValidationResult, error) {
	if bytes.Contains([]byte(code), []byte("import os")) {
		return httpx.ValidationResult{
			RulesVersion: "1.0.0",
			Valid:        false,
			Diagnostics: []httpx.Diagnostic{{
				RuleID: "IMPORT_FORBIDDEN", Severity: "error", Line: 1, Col: 0,
				Message: "import os is forbidden", Suggestion: "remove import os",
			}},
		}, nil
	}
	sum := sha256.Sum256([]byte(code))
	return httpx.ValidationResult{
		RulesVersion: "1.0.0",
		Valid:        true,
		Diagnostics:  []httpx.Diagnostic{},
		ASTHash:      hex.EncodeToString(sum[:]),
	}, nil
}

func TestStrategyHandlersCRUDValidationAndErrors(t *testing.T) {
	store := newMemStrategyStore()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	router := httpx.NewRouter(logger, nil, httpx.WithStrategies(store, fakeValidator{}))

	doReq := func(method, path string, body any) *httptest.ResponseRecorder {
		var rdr io.Reader
		if body != nil {
			b, _ := json.Marshal(body)
			rdr = bytes.NewReader(b)
		}
		req := httptest.NewRequest(method, path, rdr)
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}

	// 1. Template endpoint
	tRec := doReq(http.MethodGet, "/api/v1/strategies/template", nil)
	require.Equal(t, http.StatusOK, tRec.Code)
	require.Contains(t, tRec.Body.String(), "UserStrategy")

	// 2. Invalid code (import os) -> 422 with IMPORT_FORBIDDEN and nothing persisted
	badRec := doReq(http.MethodPost, "/api/v1/strategies", map[string]any{
		"name":        "Bad",
		"python_code": "import os\n",
	})
	require.Equal(t, http.StatusUnprocessableEntity, badRec.Code)
	require.Contains(t, badRec.Body.String(), "IMPORT_FORBIDDEN")
	listRec := doReq(http.MethodGet, "/api/v1/strategies", nil)
	require.JSONEq(t, `{"strategies":[]}`, listRec.Body.String())

	// 3. Bad parameters (>32 keys and nested object) -> 400
	tooMany := map[string]any{}
	for i := 0; i < 33; i++ {
		tooMany[string(rune('a'+i%26))+string(rune('0'+i/26))] = i
	}
	pRec := doReq(http.MethodPost, "/api/v1/strategies", map[string]any{
		"name": "BadParams", "python_code": "x = 1", "parameters": tooMany,
	})
	require.Equal(t, http.StatusBadRequest, pRec.Code)

	nestedRec := doReq(http.MethodPost, "/api/v1/strategies", map[string]any{
		"name": "Nested", "python_code": "x = 1", "parameters": map[string]any{"a": map[string]any{"b": 1}},
	})
	require.Equal(t, http.StatusBadRequest, nestedRec.Code)

	// 4. Create strategy -> 201, duplicate name -> 409
	okRec := doReq(http.MethodPost, "/api/v1/strategies", map[string]any{
		"name":        "Momentum",
		"description": "v1 desc",
		"python_code": "class S: pass",
		"parameters":  map[string]any{"fast": 9, "enabled": true},
	})
	require.Equal(t, http.StatusCreated, okRec.Code)
	var created map[string]any
	require.NoError(t, json.Unmarshal(okRec.Body.Bytes(), &created))
	sid := created["strategy_id"].(string)
	v1id := created["version_id"].(string)
	require.Equal(t, float64(1), created["version_number"])

	dupRec := doReq(http.MethodPost, "/api/v1/strategies", map[string]any{
		"name": "Momentum", "python_code": "class S: pass",
	})
	require.Equal(t, http.StatusConflict, dupRec.Code)

	// 5. Idempotent version -> 200, new code -> 201 v2
	idemRec := doReq(http.MethodPost, "/api/v1/strategies/"+sid+"/versions", map[string]any{
		"python_code": "class S: pass",
	})
	require.Equal(t, http.StatusOK, idemRec.Code)

	v2Rec := doReq(http.MethodPost, "/api/v1/strategies/"+sid+"/versions", map[string]any{
		"python_code": "class S: x = 2",
	})
	require.Equal(t, http.StatusCreated, v2Rec.Code)

	// 6. PATCH metadata only, GET strategy, GET versions, GET version by vid
	patchRec := doReq(http.MethodPatch, "/api/v1/strategies/"+sid, map[string]any{
		"description": "updated desc",
	})
	require.Equal(t, http.StatusOK, patchRec.Code)

	getRec := doReq(http.MethodGet, "/api/v1/strategies/"+sid+"?include_versions=true", nil)
	require.Equal(t, http.StatusOK, getRec.Code)
	require.Contains(t, getRec.Body.String(), "updated desc")

	versRec := doReq(http.MethodGet, "/api/v1/strategies/"+sid+"/versions", nil)
	require.Equal(t, http.StatusOK, versRec.Code)

	v1Get := doReq(http.MethodGet, "/api/v1/strategy-versions/"+v1id, nil)
	require.Equal(t, http.StatusOK, v1Get.Code)

	// 7. Lint-only validate endpoint
	valRec := doReq(http.MethodPost, "/api/v1/strategies/validate", map[string]any{
		"python_code": "import os\n",
	})
	require.Equal(t, http.StatusOK, valRec.Code)
	require.Contains(t, valRec.Body.String(), "IMPORT_FORBIDDEN")
}

func TestStrategyDeleteAndNameReuse(t *testing.T) {
	store := newMemStrategyStore()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	router := httpx.NewRouter(logger, nil, httpx.WithStrategies(store, fakeValidator{}))

	doReq := func(method, path string, body any) *httptest.ResponseRecorder {
		var rdr io.Reader
		if body != nil {
			raw, _ := json.Marshal(body)
			rdr = bytes.NewReader(raw)
		}
		req := httptest.NewRequest(method, path, rdr)
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}

	created := doReq(http.MethodPost, "/api/v1/strategies", map[string]any{
		"name":        "Reusable Name",
		"description": "before",
		"python_code": "from sdk.base_strategy import BaseStrategy\n",
	})
	require.Equal(t, http.StatusCreated, created.Code)
	var out struct {
		StrategyID string `json:"strategy_id"`
	}
	require.NoError(t, json.Unmarshal(created.Body.Bytes(), &out))
	require.NotEmpty(t, out.StrategyID)

	edited := doReq(http.MethodPatch, "/api/v1/strategies/"+out.StrategyID, map[string]any{
		"name":        "Edited Name",
		"description": "after",
	})
	require.Equal(t, http.StatusOK, edited.Code)
	require.Contains(t, edited.Body.String(), "Edited Name")
	require.Contains(t, edited.Body.String(), "after")

	deleted := doReq(http.MethodDelete, "/api/v1/strategies/"+out.StrategyID, nil)
	require.Equal(t, http.StatusNoContent, deleted.Code)

	list := doReq(http.MethodGet, "/api/v1/strategies", nil)
	require.JSONEq(t, `{"strategies":[]}`, list.Body.String())

	missing := doReq(http.MethodGet, "/api/v1/strategies/"+out.StrategyID, nil)
	require.Equal(t, http.StatusNotFound, missing.Code)

	again := doReq(http.MethodDelete, "/api/v1/strategies/"+out.StrategyID, nil)
	require.Equal(t, http.StatusNotFound, again.Code)

	reused := doReq(http.MethodPost, "/api/v1/strategies", map[string]any{
		"name":        "Reusable Name",
		"python_code": "from sdk.base_strategy import BaseStrategy\n",
	})
	require.Equal(t, http.StatusCreated, reused.Code)
}

func TestLocalValidatorClientIntegration(t *testing.T) {
	engineDir, err := filepath.Abs(filepath.Join("..", "..", "..", "engine"))
	require.NoError(t, err)
	pyBin := filepath.Join(engineDir, ".venv", "bin", "python")

	client := &httpx.LocalValidatorClient{
		PythonBin: pyBin,
		EngineDir: engineDir,
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	// Invalid code: import os -> Valid=false, IMPORT_FORBIDDEN with line & col
	bad, err := client.ValidateCode(ctx, "import os\n")
	require.NoError(t, err)
	require.False(t, bad.Valid)
	require.NotEmpty(t, bad.Diagnostics)
	require.Equal(t, "IMPORT_FORBIDDEN", bad.Diagnostics[0].RuleID)
	require.GreaterOrEqual(t, bad.Diagnostics[0].Line, 1)

	// Normalized ast_hash: different comments/docstrings produce identical ast_hash
	c1, err := client.ValidateCode(ctx, httpx.DefaultStrategyTemplate)
	require.NoError(t, err)
	require.True(t, c1.Valid)
	require.NotEmpty(t, c1.ASTHash)

	c2, err := client.ValidateCode(ctx, "# extra comment\n"+httpx.DefaultStrategyTemplate)
	require.NoError(t, err)
	require.True(t, c2.Valid)
	require.Equal(t, c1.ASTHash, c2.ASTHash)
}
