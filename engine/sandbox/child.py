"""Isolated child entrypoint executed inside the sandbox."""

from __future__ import annotations

import importlib.util
import json
import os
import random
import resource
import sys
import time
import traceback
from pathlib import Path
from typing import Any

import numpy as np
import pandas as pd

from sdk import BaseStrategy, StrategyContractError, execute_strategy

from .protocol import ErrorInfo, UsageInfo, sanitize_traceback


def _setup_determinism() -> None:
    os.environ["TZ"] = "Asia/Kolkata"
    if hasattr(time, "tzset"):
        time.tzset()
    random.seed(0)
    np.random.seed(0)


def _install_local_audit_hook(job_dir: Path) -> None:
    """Install defense-in-depth audit hook for the dev `local` backend."""
    resolved_job = str(job_dir.resolve())
    allowed_write_prefixes = (resolved_job, "/tmp")
    blocked_read_prefixes = ("/etc/", "/proc/self/environ", "/root/")

    def _audit(event: str, args: tuple[Any, ...]) -> None:
        if event in (
            "socket.__new__",
            "socket.connect",
            "socket.bind",
            "socket.getaddrinfo",
        ):
            raise PermissionError(f"Network operation '{event}' is disabled in sandbox")
        if event in ("os.system", "subprocess.Popen", "os.posix_spawn", "os.exec"):
            raise PermissionError(f"Process spawn '{event}' is disabled in sandbox")
        if event == "open" and len(args) >= 2:
            raw_path = args[0]
            if isinstance(raw_path, (str, bytes, os.PathLike)):
                path_str = os.fspath(raw_path)
                if isinstance(path_str, bytes):
                    path_str = path_str.decode("utf-8", errors="replace")
                abs_path = os.path.abspath(path_str)
                mode = str(args[1]) if args[1] is not None else "r"
                is_write = any(ch in mode for ch in ("w", "a", "x", "+"))
                if is_write and not abs_path.startswith(allowed_write_prefixes):
                    raise PermissionError(
                        f"Write access outside /tmp denied: {abs_path}"
                    )
                if not is_write and abs_path.startswith(blocked_read_prefixes):
                    raise PermissionError(f"Read access denied: {abs_path}")

    sys.addaudithook(_audit)


def _collect_usage(start_wall: float) -> UsageInfo:
    ru = resource.getrusage(resource.RUSAGE_SELF)
    cpu_ms = int(round((ru.ru_utime + ru.ru_stime) * 1000.0))
    wall_ms = max(0, int(round((time.monotonic() - start_wall) * 1000.0)))
    max_rss_kb = max(0, int(ru.ru_maxrss))
    return UsageInfo(cpu_ms=cpu_ms, wall_ms=wall_ms, max_rss_kb=max_rss_kb)


def _write_result(job_dir: Path, payload: dict[str, Any]) -> None:
    tmp_path = job_dir / "result.json.tmp"
    out_path = job_dir / "result.json"
    tmp_path.write_text(json.dumps(payload), encoding="utf-8")
    tmp_path.replace(out_path)


def _load_strategy_class(strategy_path: Path) -> type[BaseStrategy]:
    spec = importlib.util.spec_from_file_location("user_strategy", str(strategy_path))
    if spec is None or spec.loader is None:
        raise ImportError(f"Unable to load strategy module from {strategy_path}")
    module = importlib.util.module_from_spec(spec)
    sys.modules["user_strategy"] = module
    spec.loader.exec_module(module)

    candidates = [
        obj
        for obj in vars(module).values()
        if isinstance(obj, type)
        and issubclass(obj, BaseStrategy)
        and obj is not BaseStrategy
    ]
    if not candidates:
        raise StrategyContractError(
            "Strategy file must define a subclass of BaseStrategy"
        )
    return candidates[0]


def _build_input_frame(candles: list[dict[str, Any]]) -> pd.DataFrame:
    df = pd.DataFrame(candles)
    if "bucket_time" in df.columns:
        ts = pd.to_datetime(df["bucket_time"])
        if ts.dt.tz is None:
            ts = ts.dt.tz_localize("Asia/Kolkata")
        else:
            ts = ts.dt.tz_convert("Asia/Kolkata")
        df["bucket_time"] = ts
    return df


def _serialize_output(
    out_df: pd.DataFrame, strategy: BaseStrategy
) -> dict[str, Any]:
    return {
        "row_count": len(out_df),
        "signals": [int(x) for x in out_df["signal"].tolist()],
        "plot_overlays": list(strategy.plot_overlays),
        "plot_subcharts": list(strategy.plot_subcharts),
    }


def main(argv: list[str] | None = None) -> int:
    args = argv if argv is not None else sys.argv[1:]
    if not args:
        sys.stderr.write("Usage: python -m engine.sandbox.child <job_dir>\n")
        return 2

    job_dir = Path(args[0])
    strategy_path = job_dir / "strategy.py"
    payload_path = job_dir / "payload.json"
    start_wall = time.monotonic()

    _setup_determinism()
    if os.environ.get("SANDBOX_LOCAL_ISOLATION") == "1":
        _install_local_audit_hook(job_dir)

    try:
        raw_payload = json.loads(payload_path.read_text(encoding="utf-8"))
        candles = raw_payload.get("candles", [])
        params = raw_payload.get("params", {}) or {}

        strategy_cls = _load_strategy_class(strategy_path)
        strategy = strategy_cls(**params)
        df = _build_input_frame(candles)
        out_df = execute_strategy(strategy, df)
        result_json = _serialize_output(out_df, strategy)
        usage = _collect_usage(start_wall)
        _write_result(
            job_dir,
            {
                "status": "ok",
                "result_json": result_json,
                "error": None,
                "usage": usage.to_dict(),
            },
        )
        return 0
    except (SyntaxError, StrategyContractError) as exc:
        usage = _collect_usage(start_wall)
        tb = sanitize_traceback(
            traceback.format_exc(), strategy_path=str(strategy_path)
        )
        err = ErrorInfo(
            type=type(exc).__name__,
            message=str(exc),
            traceback_sanitised=tb,
        )
        _write_result(
            job_dir,
            {
                "status": "invalid",
                "result_json": None,
                "error": err.to_dict(),
                "usage": usage.to_dict(),
            },
        )
        return 1
    except MemoryError as exc:
        usage = _collect_usage(start_wall)
        err = ErrorInfo(
            type="MemoryError",
            message=f"Out of memory (OOM): {exc}",
            traceback_sanitised="",
        )
        _write_result(
            job_dir,
            {
                "status": "crashed",
                "result_json": None,
                "error": err.to_dict(),
                "usage": usage.to_dict(),
            },
        )
        return 137
    except BaseException as exc:  # noqa: BLE001
        usage = _collect_usage(start_wall)
        tb = sanitize_traceback(
            traceback.format_exc(), strategy_path=str(strategy_path)
        )
        err = ErrorInfo(
            type=type(exc).__name__,
            message=str(exc),
            traceback_sanitised=tb,
        )
        _write_result(
            job_dir,
            {
                "status": "crashed",
                "result_json": None,
                "error": err.to_dict(),
                "usage": usage.to_dict(),
            },
        )
        return 1


if __name__ == "__main__":
    raise SystemExit(main())
