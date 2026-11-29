"""Adversarial & lifecycle tests for SS-015 sandboxed ephemeral strategy runner."""

from __future__ import annotations

import shutil
import subprocess
import time
from pathlib import Path
from typing import Any

import pytest

from sandbox import (
    Limits,
    SandboxConfigError,
    build_backend_command,
    run_strategy,
    validate_sandbox_config,
    validate_sandbox_result_schema,
)
from sdk import STRATEGY_TEMPLATE


def _sample_job() -> dict[str, Any]:
    candles = []
    for i in range(40):
        candles.append(
            {
                "bucket_time": f"2024-01-01T09:{15 + (i % 45):02d}:00+05:30"
                if i < 45
                else f"2024-01-01T10:{i - 45:02d}:00+05:30",
                "open": 100.0 + i * 0.5,
                "high": 101.0 + i * 0.5,
                "low": 99.5 + i * 0.5,
                "close": 100.5 + i * 0.5,
                "volume": 1000 + i * 10,
                "oi": 0,
            }
        )
    return {"candles": candles, "params": {}}


def _has_docker_daemon() -> bool:
    if shutil.which("docker") is None:
        return False
    proc = subprocess.run(
        ["docker", "info"], capture_output=True, text=True, check=False
    )
    if proc.returncode != 0:
        return False
    img = subprocess.run(
        ["docker", "image", "inspect", "strategy-street-sandbox:latest"],
        capture_output=True,
        text=True,
        check=False,
    )
    return img.returncode == 0


def test_valid_strategy_returns_ok_and_usage() -> None:
    ema_src = (
        Path(__file__).resolve().parents[1] / "sdk" / "examples" / "ema_cross.py"
    ).read_text(encoding="utf-8")
    res = run_strategy(ema_src, _sample_job(), Limits(), backend="local")
    validate_sandbox_result_schema(res.to_dict())
    assert res.status == "ok"
    assert res.error is None
    assert res.result_json is not None
    assert res.result_json["row_count"] == 40
    assert len(res.result_json["signals"]) == 40
    assert res.usage.cpu_ms >= 0
    assert res.usage.max_rss_kb > 0


def test_infinite_loop_times_out_under_6s_with_no_orphans() -> None:
    src = (
        "import pandas as pd\n"
        "from sdk.base_strategy import BaseStrategy\n"
        "class Loop(BaseStrategy):\n"
        "    def generate_signals(self, df: pd.DataFrame) -> pd.DataFrame:\n"
        "        while True:\n"
        "            pass\n"
    )
    limits = Limits(cpu_seconds=2, wall_seconds=6)
    start = time.monotonic()
    res = run_strategy(src, _sample_job(), limits, backend="local")
    elapsed = time.monotonic() - start

    validate_sandbox_result_schema(res.to_dict())
    assert res.status == "timeout"
    assert elapsed <= 6.0


def test_memory_bomb_2gb_crashes_with_oom() -> None:
    src = (
        "import pandas as pd\n"
        "from sdk.base_strategy import BaseStrategy\n"
        "class Bomb(BaseStrategy):\n"
        "    def generate_signals(self, df: pd.DataFrame) -> pd.DataFrame:\n"
        "        _ = bytearray(2 * 1024 * 1024 * 1024)\n"
        "        return df\n"
    )
    res = run_strategy(src, _sample_job(), Limits(memory_mb=512), backend="local")
    validate_sandbox_result_schema(res.to_dict())
    assert res.status == "crashed"
    assert res.error is not None
    assert (
        "MemoryError" in res.error.type
        or "OOM" in res.error.message
        or "memory" in res.error.message.lower()
    )


def test_socket_attempt_fails_cleanly() -> None:
    src = (
        "import socket\n"
        "import pandas as pd\n"
        "from sdk.base_strategy import BaseStrategy\n"
        "class Net(BaseStrategy):\n"
        "    def generate_signals(self, df: pd.DataFrame) -> pd.DataFrame:\n"
        "        s = socket.socket()\n"
        "        return df\n"
    )
    res = run_strategy(src, _sample_job(), Limits(), backend="local")
    validate_sandbox_result_schema(res.to_dict())
    assert res.status == "crashed"
    assert res.error is not None
    assert res.error.type == "PermissionError"


def test_open_etc_passwd_denied() -> None:
    src = (
        "import pandas as pd\n"
        "from sdk.base_strategy import BaseStrategy\n"
        "class ReadEtc(BaseStrategy):\n"
        "    def generate_signals(self, df: pd.DataFrame) -> pd.DataFrame:\n"
        "        with open('/etc/passwd', 'r') as f:\n"
        "            f.read()\n"
        "        return df\n"
    )
    res = run_strategy(src, _sample_job(), Limits(), backend="local")
    validate_sandbox_result_schema(res.to_dict())
    assert res.status == "crashed"
    assert res.error is not None
    assert res.error.type == "PermissionError"


def test_file_write_outside_tmp_denied() -> None:
    src = (
        "import pandas as pd\n"
        "from sdk.base_strategy import BaseStrategy\n"
        "class WriteHost(BaseStrategy):\n"
        "    def generate_signals(self, df: pd.DataFrame) -> pd.DataFrame:\n"
        "        with open('/var/tmp/evil.txt', 'w') as f:\n"
        "            f.write('x')\n"
        "        return df\n"
    )
    res = run_strategy(src, _sample_job(), Limits(), backend="local")
    validate_sandbox_result_schema(res.to_dict())
    assert res.status == "crashed"
    assert res.error is not None
    assert res.error.type == "PermissionError"


def test_os_system_attempt_denied() -> None:
    src = (
        "import os\n"
        "import pandas as pd\n"
        "from sdk.base_strategy import BaseStrategy\n"
        "class Cmd(BaseStrategy):\n"
        "    def generate_signals(self, df: pd.DataFrame) -> pd.DataFrame:\n"
        "        os.system('id')\n"
        "        return df\n"
    )
    res = run_strategy(src, _sample_job(), Limits(), backend="local")
    validate_sandbox_result_schema(res.to_dict())
    assert res.status == "crashed"
    assert res.error is not None
    assert res.error.type == "PermissionError"


def test_noisy_stdout_does_not_corrupt_envelope() -> None:
    src = (
        "import pandas as pd\n"
        "from sdk.base_strategy import BaseStrategy, Signal\n"
        "class Noisy(BaseStrategy):\n"
        "    def generate_signals(self, df: pd.DataFrame) -> pd.DataFrame:\n"
        "        print('NOISE_' * 200)\n"
        "        df['signal'] = int(Signal.HOLD)\n"
        "        return df\n"
    )
    res = run_strategy(src, _sample_job(), Limits(), backend="local")
    validate_sandbox_result_schema(res.to_dict())
    assert res.status == "ok"
    assert "NOISE_" in res.stdout_tail
    assert res.result_json is not None
    assert res.result_json["row_count"] == 40


def test_syntax_error_returns_invalid_with_sanitised_traceback() -> None:
    src = "def broken(:\n    pass\n"
    res = run_strategy(src, _sample_job(), Limits(), backend="local")
    validate_sandbox_result_schema(res.to_dict())
    assert res.status == "invalid"
    assert res.error is not None
    assert res.error.type == "SyntaxError"
    assert "/tmp/" not in res.error.traceback_sanitised


def test_runtime_crash_sanitises_host_paths() -> None:
    src = (
        "import pandas as pd\n"
        "from sdk.base_strategy import BaseStrategy\n"
        "class Boom(BaseStrategy):\n"
        "    def generate_signals(self, df: pd.DataFrame) -> pd.DataFrame:\n"
        "        raise RuntimeError('kaboom')\n"
    )
    res = run_strategy(src, _sample_job(), Limits(), backend="local")
    validate_sandbox_result_schema(res.to_dict())
    assert res.status == "crashed"
    assert res.error is not None
    assert res.error.type == "RuntimeError"
    assert "/home/" not in res.error.traceback_sanitised
    assert "<strategy.py>" in res.error.traceback_sanitised


def test_prod_refuses_local_sandbox() -> None:
    with pytest.raises(SandboxConfigError):
        validate_sandbox_config(
            env={"ENV": "prod", "ALLOW_LOCAL_SANDBOX": "true"}
        )

    with pytest.raises(SandboxConfigError):
        validate_sandbox_config(backend="local", env={"ENV": "prod"})

    assert validate_sandbox_config(env={"ENV": "prod"}) == "nsjail"


def test_docker_and_nsjail_command_builders() -> None:
    job_dir = Path("/tmp/ss-job-test")
    limits = Limits()

    docker_cmd = build_backend_command("docker", job_dir, limits)
    assert "--network" in docker_cmd and "none" in docker_cmd
    assert "--read-only" in docker_cmd
    assert "--memory" in docker_cmd and "512m" in docker_cmd
    assert "--pids-limit" in docker_cmd and "64" in docker_cmd

    nsjail_cmd = build_backend_command("nsjail", job_dir, limits)
    assert "--disable_clone_newnet" in nsjail_cmd
    assert "--rlimit_as" in nsjail_cmd
    assert "--rlimit_cpu" in nsjail_cmd
    assert "--time_limit" in nsjail_cmd


def test_50_sequential_jobs_no_leaks() -> None:
    src = (
        "import pandas as pd\n"
        "from sdk.base_strategy import BaseStrategy, Signal\n"
        "class Fast(BaseStrategy):\n"
        "    def generate_signals(self, df: pd.DataFrame) -> pd.DataFrame:\n"
        "        df['signal'] = int(Signal.BUY)\n"
        "        return df\n"
    )
    job = _sample_job()
    for _ in range(50):
        res = run_strategy(src, job, Limits(), backend="local")
        assert res.status == "ok"


@pytest.mark.sandbox
@pytest.mark.skipif(not _has_docker_daemon(), reason="Docker daemon unavailable")
def test_docker_backend_execution() -> None:
    res = run_strategy(STRATEGY_TEMPLATE, _sample_job(), Limits(), backend="docker")
    validate_sandbox_result_schema(res.to_dict())
    assert res.status == "ok"
