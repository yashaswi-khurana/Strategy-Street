"""Parent-side ephemeral sandbox runner with local, docker, and nsjail backends."""

from __future__ import annotations

import json
import os
import resource
import shutil
import signal
import subprocess
import sys
import tempfile
import time
import uuid
from collections.abc import Callable, Mapping
from pathlib import Path
from typing import Any, Literal

from .protocol import (
    ErrorInfo,
    Limits,
    Result,
    UsageInfo,
    sanitize_traceback,
    validate_sandbox_result_schema,
)

BackendName = Literal["local", "docker", "nsjail"]

DEFAULT_DOCKER_IMAGE: str = os.environ.get(
    "SANDBOX_DOCKER_IMAGE", "strategy-street-sandbox:latest"
)
DEFAULT_NSJAIL_CONFIG: str = os.environ.get(
    "SANDBOX_NSJAIL_CONFIG", "/etc/nsjail/strategy.cfg"
)


class SandboxConfigError(RuntimeError):
    """Raised when sandbox configuration violates production safety invariants."""


def validate_sandbox_config(
    backend: str | None = None,
    env: Mapping[str, str] | None = None,
) -> BackendName:
    """Resolve and validate the sandbox backend against ENV safety rules."""
    environ = env if env is not None else os.environ
    env_mode = environ.get("ENV", "dev").strip().lower()
    allow_local = environ.get("ALLOW_LOCAL_SANDBOX", "").strip().lower() in (
        "1",
        "true",
        "yes",
    )

    if env_mode in ("prod", "production") and allow_local:
        raise SandboxConfigError(
            "Refusing to boot: ALLOW_LOCAL_SANDBOX=true is forbidden when ENV=prod"
        )

    chosen = (
        backend
        or environ.get("SANDBOX_BACKEND")
        or ("nsjail" if env_mode in ("prod", "production") else "local")
    ).strip().lower()

    if chosen not in ("local", "docker", "nsjail"):
        raise SandboxConfigError(f"Unsupported sandbox backend: {chosen!r}")

    if env_mode in ("prod", "production") and chosen == "local":
        raise SandboxConfigError(
            "Refusing to use 'local' sandbox backend when ENV=prod"
        )

    return chosen  # type: ignore[return-value]


def build_backend_command(
    backend: BackendName,
    job_dir: Path,
    limits: Limits,
    *,
    docker_image: str = DEFAULT_DOCKER_IMAGE,
    nsjail_config: str = DEFAULT_NSJAIL_CONFIG,
) -> list[str]:
    """Construct the process invocation command for the selected backend."""
    if backend == "local":
        return [sys.executable, "-m", "engine.sandbox.child", str(job_dir)]

    if backend == "docker":
        return [
            "docker",
            "run",
            "--rm",
            "--network",
            "none",
            "--read-only",
            "--memory",
            f"{limits.memory_mb}m",
            "--cpus",
            "1",
            "--pids-limit",
            str(limits.pids_limit),
            "--tmpfs",
            "/tmp:rw,noexec,nosuid,size=64m",
            "--user",
            "65534:65534",
            "-e",
            "PYTHONHASHSEED=0",
            "-e",
            "TZ=Asia/Kolkata",
            "-e",
            "LC_ALL=C.UTF-8",
            "-e",
            "LANG=C.UTF-8",
            "-v",
            f"{job_dir}:/job:rw",
            docker_image,
            "python",
            "-m",
            "engine.sandbox.child",
            "/job",
        ]

    # nsjail production default
    return [
        "nsjail",
        "--mode",
        "o",
        "--disable_clone_newnet",
        "--rlimit_as",
        str(limits.memory_mb),
        "--rlimit_cpu",
        str(limits.cpu_seconds),
        "--time_limit",
        str(limits.wall_seconds),
        "--max_cpus",
        "1",
        "--config",
        nsjail_config,
        "--bindmount",
        f"{job_dir}:/job",
        "--",
        sys.executable,
        "-m",
        "engine.sandbox.child",
        "/job",
    ]


def _make_preexec_rlimits(limits: Limits) -> Callable[[], None]:
    def _apply() -> None:
        cpu = limits.cpu_seconds
        resource.setrlimit(resource.RLIMIT_CPU, (cpu, cpu + 1))
        mem_bytes = limits.memory_mb * 1024 * 1024
        resource.setrlimit(resource.RLIMIT_AS, (mem_bytes, mem_bytes))

    return _apply


def _child_env(backend: BackendName) -> dict[str, str]:
    env = {
        "PATH": os.environ.get("PATH", "/usr/local/bin:/usr/bin:/bin"),
        "PYTHONHASHSEED": "0",
        "TZ": "Asia/Kolkata",
        "LC_ALL": "C.UTF-8",
        "LANG": "C.UTF-8",
        "OMP_NUM_THREADS": "1",
        "OPENBLAS_NUM_THREADS": "1",
        "MKL_NUM_THREADS": "1",
        "NUMEXPR_NUM_THREADS": "1",
    }
    if backend == "local":
        env["SANDBOX_LOCAL_ISOLATION"] = "1"
        package_root = str(Path(__file__).resolve().parents[1])
        existing = os.environ.get("PYTHONPATH", "")
        env["PYTHONPATH"] = (
            f"{package_root}{os.pathsep}{existing}"
            if existing
            else package_root
        )
    return env


def _tail_stdout(raw: bytes | str | None, max_bytes: int) -> str:
    if not raw:
        return ""
    data = raw.encode("utf-8", errors="replace") if isinstance(raw, str) else raw
    if len(data) > max_bytes:
        data = data[-max_bytes:]
    return data.decode("utf-8", errors="replace")


def _kill_process_group(proc: subprocess.Popen[bytes]) -> None:
    try:
        os.killpg(proc.pid, signal.SIGKILL)
    except ProcessLookupError:
        pass
    except PermissionError:
        proc.kill()
    try:
        proc.wait(timeout=2)
    except subprocess.TimeoutExpired:
        proc.kill()
        proc.wait(timeout=2)


def run_strategy(
    source: str,
    job: dict[str, Any],
    limits: Limits | None = None,
    *,
    backend: BackendName | None = None,
) -> Result:
    """Execute user strategy code in an isolated child process and return Result.

    Never imports or execs user code in the parent process, and never raises on
    user strategy failures.
    """
    active_limits = limits or Limits()
    active_backend = validate_sandbox_config(backend=backend)

    job_dir = Path(tempfile.mkdtemp(prefix=f"ss-job-{uuid.uuid4().hex[:12]}-"))
    os.chmod(job_dir, 0o700)

    start_wall = time.monotonic()
    stdout_tail = ""

    try:
        strategy_path = job_dir / "strategy.py"
        payload_path = job_dir / "payload.json"
        result_path = job_dir / "result.json"

        strategy_path.write_text(source, encoding="utf-8")
        payload_path.write_text(json.dumps(job), encoding="utf-8")

        cmd = build_backend_command(active_backend, job_dir, active_limits)
        preexec = (
            _make_preexec_rlimits(active_limits)
            if active_backend == "local"
            else None
        )

        proc = subprocess.Popen(
            cmd,
            stdout=subprocess.PIPE,
            stderr=subprocess.PIPE,
            env=_child_env(active_backend),
            cwd=str(job_dir),
            start_new_session=True,
            preexec_fn=preexec,
        )

        try:
            out_bytes, err_bytes = proc.communicate(timeout=active_limits.wall_seconds)
        except subprocess.TimeoutExpired:
            _kill_process_group(proc)
            wall_ms = int(round((time.monotonic() - start_wall) * 1000.0))
            return Result(
                status="timeout",
                result_json=None,
                error=ErrorInfo(
                    type="TimeoutError",
                    message=(
                        f"Strategy exceeded wall-clock limit "
                        f"({active_limits.wall_seconds}s)"
                    ),
                    traceback_sanitised="",
                ),
                stdout_tail="",
                usage=UsageInfo(cpu_ms=wall_ms, wall_ms=wall_ms, max_rss_kb=0),
            )

        wall_ms = max(0, int(round((time.monotonic() - start_wall) * 1000.0)))
        stdout_tail = _tail_stdout(out_bytes, active_limits.max_stdout_bytes)

        if result_path.is_file():
            size_bytes = result_path.stat().st_size
            if size_bytes > active_limits.max_result_bytes:
                return Result(
                    status="crashed",
                    result_json=None,
                    error=ErrorInfo(
                        type="ResultSizeExceeded",
                        message=(
                            f"Result size {size_bytes} bytes exceeds limit "
                            f"({active_limits.max_result_bytes} bytes)"
                        ),
                        traceback_sanitised="",
                    ),
                    stdout_tail=stdout_tail,
                    usage=UsageInfo(cpu_ms=wall_ms, wall_ms=wall_ms, max_rss_kb=0),
                )

            raw_res = json.loads(result_path.read_text(encoding="utf-8"))
            err_obj = (
                ErrorInfo(**raw_res["error"])
                if raw_res.get("error") is not None
                else None
            )
            usage_raw = raw_res.get("usage", {})
            usage = UsageInfo(
                cpu_ms=int(usage_raw.get("cpu_ms", wall_ms)),
                wall_ms=wall_ms,
                max_rss_kb=int(usage_raw.get("max_rss_kb", 0)),
            )
            res = Result(
                status=raw_res["status"],
                result_json=raw_res.get("result_json"),
                error=err_obj,
                stdout_tail=stdout_tail,
                usage=usage,
            )
            validate_sandbox_result_schema(res.to_dict())
            return res

        # No result.json: child was killed by signal (CPU/OOM) or crashed early
        rc = proc.returncode
        if rc in (-signal.SIGXCPU,):
            return Result(
                status="timeout",
                result_json=None,
                error=ErrorInfo(
                    type="CPUTimeLimitExceeded",
                    message=(
                        f"Strategy exceeded CPU limit ({active_limits.cpu_seconds}s)"
                    ),
                    traceback_sanitised="",
                ),
                stdout_tail=stdout_tail,
                usage=UsageInfo(
                    cpu_ms=active_limits.cpu_seconds * 1000,
                    wall_ms=wall_ms,
                    max_rss_kb=0,
                ),
            )

        if rc in (-signal.SIGKILL, 137):
            # SIGKILL can be either OOM killer or RLIMIT_CPU hard kill
            is_cpu_timeout = wall_ms >= active_limits.cpu_seconds * 900
            if is_cpu_timeout:
                return Result(
                    status="timeout",
                    result_json=None,
                    error=ErrorInfo(
                        type="CPUTimeLimitExceeded",
                        message=(
                            f"Strategy exceeded CPU limit "
                            f"({active_limits.cpu_seconds}s)"
                        ),
                        traceback_sanitised="",
                    ),
                    stdout_tail=stdout_tail,
                    usage=UsageInfo(
                        cpu_ms=active_limits.cpu_seconds * 1000,
                        wall_ms=wall_ms,
                        max_rss_kb=0,
                    ),
                )
            return Result(
                status="crashed",
                result_json=None,
                error=ErrorInfo(
                    type="OutOfMemoryError",
                    message=(
                        f"Process terminated with signal/exit {rc} (OOM / memory limit)"
                    ),
                    traceback_sanitised="",
                ),
                stdout_tail=stdout_tail,
                usage=UsageInfo(cpu_ms=wall_ms, wall_ms=wall_ms, max_rss_kb=0),
            )

        stderr_str = sanitize_traceback(
            _tail_stdout(err_bytes, 4096),
            strategy_path=str(strategy_path),
            extra_prefixes=(str(job_dir),),
        )
        return Result(
            status="crashed",
            result_json=None,
            error=ErrorInfo(
                type="SandboxProcessError",
                message=f"Sandbox child exited with code {rc}",
                traceback_sanitised=stderr_str,
            ),
            stdout_tail=stdout_tail,
            usage=UsageInfo(cpu_ms=wall_ms, wall_ms=wall_ms, max_rss_kb=0),
        )
    finally:
        shutil.rmtree(job_dir, ignore_errors=True)
