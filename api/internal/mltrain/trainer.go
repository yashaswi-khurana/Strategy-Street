// Package mltrain runs offline multi-source training jobs for the ML/RL layer.
// It never trains during a backtest; it starts an explicit job from exported
// backtest/paper/actual datasets and records the outcome.
package mltrain

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
)

var (
	// ErrNoSources indicates the request selected no training source.
	ErrNoSources = errors.New("mltrain: at least one source is required")
	// ErrSourceUnavailable indicates a source has no configured dataset export.
	ErrSourceUnavailable = errors.New("mltrain: source dataset is not configured")
	// ErrNotConfigured indicates the trainer command is missing.
	ErrNotConfigured = errors.New("mltrain: trainer command is not configured")
	// ErrJobNotFound indicates an unknown job id.
	ErrJobNotFound = errors.New("mltrain: job not found")
)

var allowedSources = map[string]struct{}{
	"backtest": {},
	"paper":    {},
	"actual":   {},
}

// Config configures the trainer process and source dataset paths.
type Config struct {
	Command      string
	Args         []string
	WorkDir      string
	Env          []string
	Datasets     map[string]string
	ArtifactDir  string
	RegistryPath string
	MaxJobs      int
}

// Job is the observable state of one training run.
type Job struct {
	ID         string     `json:"job_id"`
	Status     string     `json:"status"`
	Sources    []string   `json:"sources"`
	Output     string     `json:"output,omitempty"`
	Error      string     `json:"error,omitempty"`
	Artifact   string     `json:"artifact_manifest,omitempty"`
	StartedAt  time.Time  `json:"started_at"`
	FinishedAt *time.Time `json:"finished_at,omitempty"`
}

// Trainer starts and tracks training jobs.
type Trainer struct {
	cfg  Config
	mu   sync.Mutex
	jobs map[string]*Job
}

// NewTrainer constructs a Trainer. An empty command is allowed; Start returns
// ErrNotConfigured so the API can report a clear 503.
func NewTrainer(cfg Config) *Trainer {
	if cfg.MaxJobs <= 0 {
		cfg.MaxJobs = 100
	}
	return &Trainer{cfg: cfg, jobs: make(map[string]*Job)}
}

// Start validates the request and launches the training subprocess.
func (t *Trainer) Start(ctx context.Context, sources []string, seed int, modelID, modelVersion string) (*Job, error) {
	if strings.TrimSpace(t.cfg.Command) == "" {
		return nil, ErrNotConfigured
	}
	if len(sources) == 0 {
		return nil, ErrNoSources
	}
	unique := make([]string, 0, len(sources))
	seen := make(map[string]struct{}, len(sources))
	for _, source := range sources {
		name := strings.ToLower(strings.TrimSpace(source))
		if _, ok := allowedSources[name]; !ok {
			return nil, fmt.Errorf("mltrain: unknown source %q", source)
		}
		if _, dup := seen[name]; dup {
			continue
		}
		seen[name] = struct{}{}
		if strings.TrimSpace(t.cfg.Datasets[name]) == "" {
			return nil, fmt.Errorf("%w: %s", ErrSourceUnavailable, name)
		}
		unique = append(unique, name)
	}

	id := uuid.NewString()
	job := &Job{
		ID:        id,
		Status:    "running",
		Sources:   unique,
		StartedAt: time.Now().UTC(),
	}
	t.mu.Lock()
	t.jobs[id] = job
	t.mu.Unlock()

	args := make([]string, 0, len(t.cfg.Args)+16)
	args = append(args, t.cfg.Args...)
	args = append(args, "-m", "rl.train_sources")
	for _, source := range unique {
		args = append(args, "--"+source, t.cfg.Datasets[source])
	}
	args = append(args, "--seed", fmt.Sprintf("%d", seed))
	args = append(args, "--model-id", modelID, "--model-version", modelVersion)
	if t.cfg.ArtifactDir != "" {
		args = append(args, "--artifact-dir", t.cfg.ArtifactDir)
	}
	if t.cfg.RegistryPath != "" {
		args = append(args, "--registry", t.cfg.RegistryPath)
	}
	manifestPath := ""
	if t.cfg.ArtifactDir != "" {
		manifestPath = filepath.Join(t.cfg.ArtifactDir, "train_jobs", id+".json")
		args = append(args, "--output", manifestPath)
	}
	job.Artifact = manifestPath

	runCtx, cancel := context.WithCancel(ctx)
	cmd := exec.CommandContext(runCtx, t.cfg.Command, args...)
	cmd.Dir = t.cfg.WorkDir
	cmd.Env = append(os.Environ(), t.cfg.Env...)
	var output bytes.Buffer
	cmd.Stdout = &output
	cmd.Stderr = &output
	if err := cmd.Start(); err != nil {
		cancel()
		t.finish(job, "failed", output.String(), err.Error())
		return job, nil
	}

	go func() {
		defer cancel()
		err := cmd.Wait()
		t.mu.Lock()
		job.Output = output.String()
		t.mu.Unlock()
		if err == nil {
			t.finish(job, "passed", "", "")
			return
		}
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) && exitErr.ExitCode() == 2 {
			t.finish(job, "rejected", "", "gate rejected the policy")
			return
		}
		t.finish(job, "failed", "", err.Error())
	}()
	return cloneJob(job), nil
}

// Get returns a snapshot of a job.
func (t *Trainer) Get(id string) (*Job, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	job, ok := t.jobs[id]
	if !ok {
		return nil, ErrJobNotFound
	}
	return cloneJob(job), nil
}

func (t *Trainer) finish(job *Job, status, output, errText string) {
	now := time.Now().UTC()
	t.mu.Lock()
	defer t.mu.Unlock()
	job.Status = status
	job.Error = errText
	job.FinishedAt = &now
	if output != "" && job.Output == "" {
		job.Output = output
	}
}

func cloneJob(job *Job) *Job {
	copyJob := *job
	return &copyJob
}
