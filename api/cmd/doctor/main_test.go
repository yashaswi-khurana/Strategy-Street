package main

import (
	"bytes"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestLatestMigrationVersion(t *testing.T) {
	v, err := latestMigrationVersion("../../../db/migrations")
	require.NoError(t, err)
	require.GreaterOrEqual(t, v, 16)
}

func TestExtractHostPort(t *testing.T) {
	require.Equal(t, "localhost:5433", extractHostPort("postgres://postgres:postgres@localhost:5433/strategystreet?sslmode=disable", "fallback"))
	require.Equal(t, "localhost:6379", extractHostPort("redis://localhost:6379/0", "fallback"))
}

func TestPrintTableCountsFailures(t *testing.T) {
	var buf bytes.Buffer
	failed := printTable(&buf, []checkResult{
		{Name: "config:.env", Status: statusPass, Detail: "ok"},
		{Name: "db:connect", Status: statusFail, Detail: "connection refused"},
	})
	require.Equal(t, 1, failed)
	require.Contains(t, buf.String(), "CHECK")
	require.Contains(t, buf.String(), "FAIL")
	require.Contains(t, buf.String(), "connection refused")
}
