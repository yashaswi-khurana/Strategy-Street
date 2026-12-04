package mltrain

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestStartRequiresConfiguredSource(t *testing.T) {
	trainer := NewTrainer(Config{
		Command:  "true",
		Datasets: map[string]string{"backtest": "/tmp/backtest.parquet"},
	})
	if _, err := trainer.Start(context.Background(), nil, 7, "", ""); !errors.Is(err, ErrNoSources) {
		t.Fatalf("expected ErrNoSources, got %v", err)
	}
	if _, err := trainer.Start(context.Background(), []string{"paper"}, 7, "", ""); !errors.Is(err, ErrSourceUnavailable) {
		t.Fatalf("expected ErrSourceUnavailable, got %v", err)
	}
	if _, err := trainer.Start(context.Background(), []string{"options"}, 7, "", ""); err == nil {
		t.Fatal("expected unknown source error")
	}
}

func TestTrainerRunsAndReports(t *testing.T) {
	trainer := NewTrainer(Config{
		Command: "true",
		Datasets: map[string]string{
			"backtest": "/tmp/backtest.parquet",
			"paper":    "/tmp/paper.parquet",
		},
		ArtifactDir: t.TempDir(),
	})
	job, err := trainer.Start(context.Background(), []string{"backtest", "paper"}, 7, "rl_decision", "1")
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	if job.Status != "running" || len(job.Sources) != 2 {
		t.Fatalf("unexpected job: %+v", job)
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		current, err := trainer.Get(job.ID)
		if err != nil {
			t.Fatalf("get: %v", err)
		}
		if current.Status != "running" {
			if current.Status != "passed" {
				t.Fatalf("expected passed, got %+v", current)
			}
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("job did not finish")
}

func TestGetUnknownJob(t *testing.T) {
	trainer := NewTrainer(Config{Command: "true"})
	if _, err := trainer.Get("missing"); !errors.Is(err, ErrJobNotFound) {
		t.Fatalf("expected ErrJobNotFound, got %v", err)
	}
}
