# ADR 0015: Ephemeral Strategy Sandbox Isolation & Threat Model

## Status
Accepted

## Context
Strategy Street executes user-submitted Python trading strategies (`generate_signals`) on historical and live OHLCV frames. Even after static AST validation (SS-014), static analysis alone cannot defend against runtime resource exhaustion, dynamic Python escapes, or host filesystem/network probing.

## Decisions

### 1. Process-Level Separation (Never In-Process `exec`)
- The parent runner (`engine/sandbox/runner.py`) **never** imports or `exec`s user strategy code.
- Each job writes `strategy.py` and `payload.json` to an isolated `0700` temporary directory and spawns a short-lived child process (`engine.sandbox.child`), communicating exclusively via files (`payload.json` / `result.json`) so user `stdout` can never corrupt the JSON result envelope.

### 2. Backend Hierarchy (`nsjail` vs Docker/gVisor vs `local`)
- **Production default: `nsjail`** (`deploy/sandbox/nsjail.cfg`):
  - Enforces Linux namespaces (`newnet`, `newuser`, `newpid`, `newipc`, `newuts`), unprivileged UID/GID `65534`, read-only bind mounts, `tmpfs` `/tmp` (64 MB, `noexec,nosuid`), `RLIMIT_CPU=5s`, `RLIMIT_AS=512MB`, `RLIMIT_NPROC=64`, wall `time_limit=30s`, and a strict `seccomp_string` syscall allowlist.
- **Container fallback: `docker` (with gVisor `runsc` runtime where available)**:
  - Runs `engine/Dockerfile.sandbox` as `65534:65534` with `--network none --read-only --memory 512m --cpus 1 --pids-limit 64 --tmpfs /tmp:rw,noexec,nosuid,size=64m`.
  - Preserves the identical `run_strategy(source, job, limits)` interface.
- **Development/Test only: `local`**:
  - Applies `RLIMIT_CPU`, `RLIMIT_AS`, process-group `SIGKILL` on timeout, single-threaded BLAS env vars, and a Python `sys.addaudithook` blocking sockets, subprocesses, writes outside `/tmp`, and sensitive reads (`/etc/*`).
  - **Hard boot guard**: `ENV=prod` with `ALLOW_LOCAL_SANDBOX=true` or `backend="local"` raises `SandboxConfigError` and refuses to boot.

### 3. Threat Model & Mitigations
| Threat | Mitigation |
| --- | --- |
| Infinite loop / CPU DoS | `RLIMIT_CPU=5s` + wall timeout `30s` + `os.killpg(..., SIGKILL)` |
| Memory bomb (OOM) | `RLIMIT_AS=512MB` / cgroup `--memory 512m` |
| Fork bomb | `--pids-limit 64` / `rlimit_nproc: 64` |
| Data exfiltration / SSRF | `--network none` / `clone_newnet` + audit hook |
| Host FS read/write | `--read-only` rootfs + unprivileged UID `65534` + audit hook |
| Traceback path leakage | `sanitize_traceback()` strips host paths before returning errors |
| Output/stdout flooding | `stdout_tail` capped at 8 KB; `result.json` capped at 20 MB |

## Consequences

### Positive
- User failures (`SyntaxError`, `StrategyContractError`, `MemoryError`, timeouts) always normalize into schema-validated `Result` objects.
- Determinism is enforced via `PYTHONHASHSEED=0`, `TZ=Asia/Kolkata`, `random.seed(0)`, and `numpy.random.seed(0)`.

### Negative / Trade-offs
- Cold-starting Python + `pandas` per job consumes ~200–400 ms of CPU; SS-020 can introduce a pre-warmed worker pool without relaxing sandbox limits.
