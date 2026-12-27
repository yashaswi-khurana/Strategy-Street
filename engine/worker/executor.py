"""Warm backtest job executor with preloaded pandas/numpy and artifact storage."""

from __future__ import annotations

import json
import os
import resource
import sys
import threading
import time
import types
import urllib.error
import urllib.parse
import urllib.request
from collections.abc import Callable
from dataclasses import dataclass
from datetime import datetime, timedelta, timezone
from decimal import Decimal, InvalidOperation
from pathlib import Path
from typing import Any

# Preloaded at module import so per-job overhead stays well under 200 ms.
import numpy as np  # noqa: F401
import pandas as pd

from backtest import (
    ATRStop,
    BacktestConfig,
    FixedPctStop,
    SizingRule,
    StopPolicy,
    run_engine,
)
from backtest.hybrid import HybridPolicy
from costs import Segment
from ml.registry import ModelRegistry, RegistryError
from rl.policy import TabularPolicy
from rl.runtime import FileStrategyRLStore, RLRuntime
from sdk import (
    BaseStrategy,
    CompositeStrategy,
    StrategyContractError,
    parse_composite_spec,
)
from sdk.examples import (
    BuyAndHoldStrategy,
    EMACrossStrategy,
    RSIMeanReversionStrategy,
)

from .artifacts import ArtifactStore

_IST = timezone(timedelta(hours=5, minutes=30))

_BUILTIN_STRATEGIES: dict[str, type[BaseStrategy]] = {
    "buy_and_hold": BuyAndHoldStrategy,
    "ema_cross": EMACrossStrategy,
    "rsi_mean_reversion": RSIMeanReversionStrategy,
}

DataLoader = Callable[[dict[str, Any]], pd.DataFrame]
StrategyLoader = Callable[[dict[str, Any]], BaseStrategy]
JobHandler = Callable[[dict[str, Any], Callable[[], bool]], dict[str, Any]]


def resolve_api_url() -> str:
    """Resolve the Go API base URL from environment variables."""
    api_url = os.getenv("ENGINE_API_URL") or os.getenv("API_URL")
    if api_url:
        return api_url.rstrip("/")
    api_addr = os.getenv("API_ADDR", "0.0.0.0:8080").strip()
    if api_addr.startswith(":"):
        return f"http://localhost{api_addr}"
    return ("http://" + api_addr.replace("0.0.0.0:", "localhost:", 1)).rstrip("/")


class JobCancelled(RuntimeError):
    """Raised when a run is cancelled while preparing data."""


@dataclass(frozen=True, slots=True)
class ExecutedJob:
    """Normalized outcome of executing a single BacktestJob."""

    job_id: str
    run_id: str
    status: str  # "ok" | "failed" | "cancelled"
    metrics: dict[str, Any] | None
    trades_uri: str
    error: str
    usage: dict[str, Any]
    dataset_hash: str = ""
    dataset_uri: str = ""
    data_as_of: str = ""
    data_from: str = ""
    data_source: str = ""
    rl_meta: dict[str, Any] | None = None

    def to_dict(self) -> dict[str, Any]:
        return {
            "job_id": self.job_id,
            "run_id": self.run_id,
            "status": self.status,
            "metrics": self.metrics,
            "trades_uri": self.trades_uri,
            "error": self.error,
            "usage": self.usage,
            "dataset_hash": self.dataset_hash,
            "dataset_uri": self.dataset_uri,
            "data_as_of": self.data_as_of,
            "data_from": self.data_from,
            "data_source": self.data_source,
            "rl_meta": self.rl_meta,
        }


def _default_data_loader(job: dict[str, Any]) -> pd.DataFrame:
    limits = job.get("limits") or {}
    n_bars = int(limits.get("max_bars") or 120)
    n_bars = max(30, n_bars)
    t0 = datetime(2024, 1, 1, 9, 15, tzinfo=_IST)
    ts = [t0 + timedelta(minutes=5 * i) for i in range(n_bars)]
    idx = np.arange(n_bars, dtype=np.float64)
    closes = 100.0 + 0.05 * idx + 2.0 * np.sin(idx / 5.0)
    opens = np.empty_like(closes)
    opens[0] = closes[0]
    opens[1:] = closes[:-1]
    return pd.DataFrame(
        {
            "bucket_time": ts,
            "open": opens,
            "high": np.maximum(opens, closes) + 0.5,
            "low": np.minimum(opens, closes) - 0.5,
            "close": closes,
            "volume": np.full(n_bars, 25_000, dtype=np.int64),
            "oi": np.zeros(n_bars, dtype=np.int64),
        }
    )


_ENGINE_PARAM_KEYS = ("engine", "risk_reward", "risk_reward_mode")


def _strip_engine_params(params: dict[str, Any]) -> None:
    for key in _ENGINE_PARAM_KEYS:
        params.pop(key, None)


def _parse_risk_reward(params: dict[str, Any]) -> tuple[Decimal, Decimal] | None:
    """Parse the engine-owned ``risk_reward`` ATR bracket, e.g. ``"0.5:3"``."""
    raw = params.get("risk_reward")
    if raw is None or raw == "":
        return None
    if not isinstance(raw, str) or raw.count(":") != 1:
        raise ValueError(
            f"risk_reward must look like 'risk:reward', got {raw!r}"
        )
    risk_raw, reward_raw = raw.split(":")
    try:
        risk = Decimal(risk_raw.strip())
        reward = Decimal(reward_raw.strip())
    except InvalidOperation as exc:
        raise ValueError(f"invalid risk_reward {raw!r}") from exc
    if risk <= 0 or reward <= 0:
        raise ValueError("risk_reward values must be positive")
    return risk, reward


def _build_risk_reward_config(
    params: dict[str, Any],
) -> tuple[StopPolicy | None, Decimal | None]:
    """Build the stop policy + reward/risk multiple from risk_reward params.

    ``risk_reward_mode`` selects ``atr`` (risk:reward multiples of ATR, default)
    or ``pct`` (fixed stop-loss : target percentages, e.g. ``"1:2"``).
    """
    risk_reward = _parse_risk_reward(params)
    if risk_reward is None:
        return None, None
    mode = str(params.get("risk_reward_mode") or "atr").strip().lower()
    risk, reward = risk_reward
    if mode == "pct":
        if risk >= Decimal("100"):
            raise ValueError("risk_reward stop-loss percent must be < 100")
        stop_policy: StopPolicy = FixedPctStop(
            pct=risk / Decimal("100"), max_loss_pct=risk / Decimal("100")
        )
        return stop_policy, reward / risk
    if mode == "atr":
        # No 5% clip so the target stays at reward/risk x risk ATR.
        return ATRStop(multiple=risk, max_loss_pct=Decimal("1")), reward / risk
    raise ValueError("risk_reward_mode must be 'atr' or 'pct'")


def _resolve_strategy(job: dict[str, Any]) -> BaseStrategy:
    ref = str(job.get("source_ref") or job.get("strategy_version_id") or "ema_cross")
    params = dict(job.get("params") or {})
    _strip_engine_params(params)
    if ref in _BUILTIN_STRATEGIES:
        return _BUILTIN_STRATEGIES[ref](**params)
    # Default fallback to EMACrossStrategy for unknown demo refs
    if ref.startswith("builtin:"):
        name = ref.split(":", 1)[1]
        if name in _BUILTIN_STRATEGIES:
            return _BUILTIN_STRATEGIES[name](**params)
    return EMACrossStrategy(**params)


def _check_cancel(job: dict[str, Any]) -> None:
    check = job.get("_cancel_check")
    if callable(check) and check():
        raise JobCancelled("cancelled during data preparation")


def _notify_preparing(job: dict[str, Any]) -> None:
    notify = job.get("_progress")
    if not callable(notify):
        return
    try:
        notify("PREPARING")
    except Exception:  # noqa: BLE001 - progress is best-effort
        pass


def _sleep_cancellable(seconds: float, job: dict[str, Any]) -> None:
    deadline = time.monotonic() + max(0.0, seconds)
    while True:
        _check_cancel(job)
        remaining = deadline - time.monotonic()
        if remaining <= 0:
            return
        time.sleep(min(0.25, remaining))


def build_api_data_loader(api_url: str, timeout_sec: float = 300.0) -> DataLoader:
    """Create a DB-first DataLoader with Upstox top-up and 202 polling.

    Requested URL carries source/persist/adjust so the Go API can serve warm
    ranges from TimescaleDB and enqueue a backfill for cold gaps. A 202 response
    means "preparing data": poll with backoff until the DB is complete or the
    loader deadline fires. Cancellation is checked between polls.
    SS-042 pins the returned bars and forwards dataset_hash/dataset_uri so
    results are reproducible; replay is specified in ADR 0031 but not enabled.
    """
    base = api_url.rstrip("/")
    per_request_timeout = 30.0
    max_backoff = 10.0

    def _load(job: dict[str, Any]) -> pd.DataFrame:
        symbol = str(job.get("symbol") or "").strip()
        if not symbol:
            raise ValueError("job.symbol is required to load candles")
        tf = str(job.get("timeframe") or "5m").strip()
        data_source = str(job.get("data_source") or "auto").strip().lower()
        # Strict runs were coverage-validated at submit time and must not top up.
        # Everything else is yfinance-first with DB/Upstox fallback.
        source = "db" if data_source == "strict" else "smart"
        query = urllib.parse.urlencode(
            {
                "tf": tf,
                "from": str(job.get("from") or ""),
                "to": str(job.get("to") or ""),
                "source": source,
                "persist": "1",
                "adjust": "1",
                "pin": "1",
            }
        )
        url = f"{base}/api/v1/candles/{urllib.parse.quote(symbol)}?{query}"
        # Per-call override lets interactive endpoints fail fast instead of
        # blocking the HTTP request while a cold range backfills.
        request_timeout = float(job.get("timeout_sec") or timeout_sec)
        deadline = time.monotonic() + max(1.0, request_timeout)
        backoff = 1.0
        preparing_notified = False
        payload: dict[str, Any] = {}

        while True:
            _check_cancel(job)
            remaining = deadline - time.monotonic()
            if remaining <= 0:
                raise TimeoutError(
                    f"timed out preparing candles for {symbol} ({tf}) after "
                    f"{int(timeout_sec)}s"
                )

            request = urllib.request.Request(
                url, headers={"Accept": "application/json"}
            )
            try:
                with urllib.request.urlopen(
                    request, timeout=min(per_request_timeout, remaining)
                ) as resp:
                    status = int(getattr(resp, "status", 200))
                    raw = resp.read()
            except urllib.error.HTTPError as exc:
                message = ""
                try:
                    body = json.loads(exc.read().decode("utf-8"))
                    message = str((body.get("error") or {}).get("message") or "")
                except Exception:  # noqa: BLE001 - best-effort error detail
                    pass
                detail = f": {message}" if message else ""
                raise RuntimeError(
                    f"candle API HTTP {exc.code} for {symbol} ({tf}){detail}"
                ) from exc

            try:
                payload = json.loads(raw.decode("utf-8")) if raw else {}
            except json.JSONDecodeError as exc:
                raise RuntimeError(
                    f"candle API returned invalid JSON for {symbol} ({tf})"
                ) from exc

            if status == 202 or (payload.get("job_id") and payload.get("partial")):
                if not preparing_notified:
                    _notify_preparing(job)
                    preparing_notified = True
                retry_after = payload.get("retry_after_seconds")
                retry_delay = (
                    float(retry_after)
                    if isinstance(retry_after, (int, float)) and retry_after > 0
                    else 0.0
                )
                delay = max(backoff, retry_delay)
                _sleep_cancellable(
                    min(delay, max(0.0, deadline - time.monotonic())), job
                )
                backoff = min(max(backoff * 2.0, 1.0), max_backoff)
                continue

            break

        candles = payload.get("candles") or []
        if not candles:
            raise ValueError(f"no candles found for {symbol} ({tf})")
        limits = job.get("limits") or {}
        max_bars = int(limits.get("max_bars") or 0)
        if max_bars > 0 and len(candles) > max_bars:
            raise ValueError(
                f"candle range for {symbol} ({tf}) has {len(candles)} bars, "
                f"exceeding max_bars={max_bars}"
            )
        df = pd.DataFrame(candles)
        ts = pd.to_datetime(df["bucket_time"], utc=True).dt.tz_convert("Asia/Kolkata")
        df["bucket_time"] = ts
        for col in ("open", "high", "low", "close"):
            df[col] = df[col].astype(float)
        df["volume"] = df["volume"].astype(np.int64)
        df["oi"] = df["oi"].astype(np.int64) if "oi" in df.columns else 0
        df = df.sort_values("bucket_time").reset_index(drop=True)
        data_from = ""
        requested_from = str(job.get("from") or "")
        if len(df) > 0 and requested_from:
            try:
                from_ts = pd.Timestamp(requested_from)
                if from_ts.tzinfo is None:
                    from_ts = from_ts.tz_localize("UTC")
                earliest = df["bucket_time"].iloc[0]
                if earliest - from_ts > pd.Timedelta(days=1):
                    data_from = earliest.isoformat()
            except Exception:  # noqa: BLE001 - provenance is best-effort
                pass
        df.attrs.update(
            {
                "dataset_hash": str(payload.get("dataset_hash") or ""),
                "dataset_uri": str(payload.get("dataset_uri") or ""),
                "data_as_of": str(payload.get("data_as_of") or ""),
                "data_from": data_from,
                "data_source": str(payload.get("source") or ""),
            }
        )
        return df

    return _load


def _ensure_numba_shim() -> None:
    # shortcut: pandas-ta imports numba.njit (no Python 3.14 wheel);
    # remove when numba supports Python 3.14.
    if "numba" in sys.modules:
        return
    try:
        __import__("numba")
    except ImportError:
        shim = types.ModuleType("numba")
        shim.njit = (  # type: ignore[attr-defined]
            lambda *a, **k: a[0]
            if len(a) == 1 and callable(a[0])
            else (lambda fn: fn)
        )
        sys.modules["numba"] = shim


def _compile_strategy_class(python_code: str, version_id: str) -> type[BaseStrategy]:
    _ensure_numba_shim()
    mod_name = f"user_strategy_{version_id.replace('-', '_')}"
    module = types.ModuleType(mod_name)
    code_obj = compile(python_code, f"<{mod_name}>", "exec")
    exec(code_obj, module.__dict__)
    candidates = [
        obj
        for obj in vars(module).values()
        if isinstance(obj, type)
        and issubclass(obj, BaseStrategy)
        and obj is not BaseStrategy
    ]
    if not candidates:
        raise StrategyContractError(
            "Strategy code must define a subclass of BaseStrategy"
        )
    return candidates[0]


def build_api_strategy_loader(
    api_url: str, timeout_sec: float = 10.0
) -> StrategyLoader:
    """Create a StrategyLoader that fetches and instantiates saved strategy versions.

    Versions whose parameters carry a ``composite_spec`` are assembled from their
    saved component versions instead of being compiled from their placeholder code.
    """
    base = api_url.rstrip("/")
    payload_cache: dict[str, dict[str, Any]] = {}
    class_cache: dict[str, type[BaseStrategy]] = {}
    cache_lock = threading.Lock()

    def _fetch_version(vid: str) -> dict[str, Any]:
        with cache_lock:
            cached = payload_cache.get(vid)
            if cached is not None:
                return cached
            url = f"{base}/api/v1/strategy-versions/{urllib.parse.quote(vid)}"
            with urllib.request.urlopen(url, timeout=timeout_sec) as resp:
                payload: dict[str, Any] = json.loads(resp.read().decode("utf-8"))
            payload_cache[vid] = payload
            return payload

    def _build(
        vid: str, overrides: dict[str, Any], stack: frozenset[str]
    ) -> BaseStrategy:
        if vid in stack:
            raise ValueError(
                f"composite strategy cycle detected at version {vid}"
            )
        payload = _fetch_version(vid)
        ver_params = dict(payload.get("parameters") or {})
        merged = {**ver_params, **overrides}
        _strip_engine_params(merged)
        raw_spec = merged.get("composite_spec")
        if isinstance(raw_spec, str) and raw_spec.strip():
            spec = parse_composite_spec(raw_spec)
            components = [
                (
                    component.name or component.version_id,
                    _build(
                        component.version_id,
                        dict(component.params),
                        stack | {vid},
                    ),
                )
                for component in spec.components
            ]
            return CompositeStrategy(components=components, rules=spec.rules)
        with cache_lock:
            cls = class_cache.get(vid)
            if cls is None:
                python_code = str(payload.get("python_code") or "")
                if not python_code.strip():
                    raise ValueError(f"strategy version {vid} has empty python_code")
                cls = _compile_strategy_class(python_code, vid)
                class_cache[vid] = cls
        return cls(**merged)

    def _load(job: dict[str, Any]) -> BaseStrategy:
        vid = str(job.get("strategy_version_id") or "").strip()
        if not vid:
            return _resolve_strategy(job)
        params = dict(job.get("params") or {})
        _strip_engine_params(params)
        return _build(vid, params, frozenset())

    return _load


def _peak_rss_mb() -> float:
    usage = resource.getrusage(resource.RUSAGE_SELF)
    return round(usage.ru_maxrss / 1024.0, 3)


_DEFAULT_RL_REGISTRY_PATH = "artifacts/models/registry.json"
_RL_META_KEYS: tuple[str, ...] = (
    "rl_runtime",
    "rl_counts",
    "hybrid_model_version",
    "hybrid_counts",
    "hybrid_weights",
)


def _resolve_rl_registry_path() -> tuple[Path, Path]:
    raw = (
        os.getenv("RL_MODEL_REGISTRY_PATH")
        or os.getenv("ML_REGISTRY_PATH")
        or _DEFAULT_RL_REGISTRY_PATH
    )
    candidate = Path(raw).expanduser()
    if candidate.suffix == ".json":
        return candidate.parent, candidate
    return candidate, candidate / "registry.json"


def _load_hybrid_policy(model_version: str, params: dict[str, Any]) -> HybridPolicy:
    raw_version = model_version.strip()
    if "@" in raw_version:
        model_id, version = raw_version.split("@", 1)
        model_id = model_id.strip()
        version = version.strip()
        if not model_id or not version:
            raise ValueError(
                f"invalid model_version {raw_version!r}: "
                "expected '<model_id>@<version>'"
            )
    else:
        model_id = str(
            params.get("rl_model_id") or params.get("model_id") or "rl_decision"
        ).strip()
        version = raw_version

    root_dir, index_path = _resolve_rl_registry_path()
    if not index_path.exists():
        raise RegistryError(
            f"RL model registry not found at {index_path} "
            f"for model_version={raw_version!r}"
        )

    registry = ModelRegistry(root_dir)
    loaded = registry.load(model_id, version)
    if not isinstance(loaded.model, TabularPolicy):
        raise RegistryError(
            f"model {model_id}@{loaded.record.version} has kind {loaded.kind!r}, "
            "expected RL TabularPolicy"
        )

    raw_rl_weight = float(params.get("rl_weight", 0.0) or 0.0)
    rl_weight = 0.5 if raw_rl_weight <= 0.0 else raw_rl_weight
    strategy_weight = max(0.0, 1.0 - rl_weight)
    return HybridPolicy(
        policy=loaded.model,
        strategy_weight=strategy_weight,
        rl_weight=rl_weight,
        model_version=raw_version,
    )


class WarmJobExecutor:
    """Executes BacktestJobs in-process with preloaded scientific stack."""

    def __init__(
        self,
        artifact_store: ArtifactStore,
        *,
        data_loader: DataLoader | None = None,
        strategy_loader: StrategyLoader | None = None,
        custom_handler: JobHandler | None = None,
    ) -> None:
        self._artifacts = artifact_store
        self._data_loader = data_loader or _default_data_loader
        self._strategy_loader = strategy_loader or _resolve_strategy
        self._custom_handler = custom_handler
        self._warm_ready = True

    @property
    def warm_ready(self) -> bool:
        return self._warm_ready

    def execute(
        self,
        job: dict[str, Any],
        cancel_check: Callable[[], bool] | None = None,
    ) -> ExecutedJob:
        job_id = str(job["job_id"])
        run_id = str(job["run_id"])
        t0 = time.perf_counter()
        cpu0 = time.process_time()
        check = cancel_check or (lambda: False)
        # Data loaders (API fetch / 202 polling) honour the same cancel signal.
        job = {**job, "_cancel_check": check}

        if check():
            dur_ms = int((time.perf_counter() - t0) * 1000)
            return ExecutedJob(
                job_id=job_id,
                run_id=run_id,
                status="cancelled",
                metrics=None,
                trades_uri="",
                error="",
                usage={
                    "cpu_ms": 0,
                    "peak_rss_mb": _peak_rss_mb(),
                    "duration_ms": dur_ms,
                },
            )

        if self._custom_handler is not None:
            raw = self._custom_handler(job, check)
            dur_ms = int((time.perf_counter() - t0) * 1000)
            cpu_ms = int((time.process_time() - cpu0) * 1000)
            return ExecutedJob(
                job_id=job_id,
                run_id=run_id,
                status=str(raw.get("status", "ok")),
                metrics=raw.get("metrics"),
                trades_uri=str(raw.get("trades_uri", "")),
                error=str(raw.get("error", "")),
                usage={
                    "cpu_ms": cpu_ms,
                    "peak_rss_mb": _peak_rss_mb(),
                    "duration_ms": dur_ms,
                },
            )

        dataset_meta: dict[str, Any] = {}
        try:
            df = self._data_loader(job)
            dataset_meta = dict(getattr(df, "attrs", {}) or {})
            strategy = self._strategy_loader(job)
            params = dict(job.get("params") or {})
            capital = Decimal(str(params.get("capital") or "100000.00"))
            product = str(params.get("product") or "investment").strip().lower()
            if product not in ("intraday", "investment"):
                raise ValueError(
                    "product must be 'intraday' or 'investment'"
                )
            intraday = product == "intraday"
            stop_policy, risk_reward_ratio = _build_risk_reward_config(params)
            cfg = BacktestConfig(
                timeframe=str(job.get("timeframe") or "5m"),
                initial_capital=capital,
                sizing_rule=SizingRule.FIXED_CAPITAL,
                sizing_value=capital,
                segment=(
                    Segment.EQUITY_INTRADAY
                    if intraday
                    else Segment.EQUITY_DELIVERY
                ),
                # Intraday allows a same-day SELL entry before any BUY.
                allow_short=intraday,
                intraday=intraday,
                stop_policy=stop_policy,
                risk_reward_ratio=risk_reward_ratio,
            )
            engine = str(params.get("engine") or "default").strip().lower()
            if intraday and engine in ("backtrader", "zipline"):
                raise ValueError(
                    "intraday mode supports only the default and bar-by-bar engines"
                )
            model_version = str(params.get("model_version") or "").strip()
            rl_weight = float(params.get("rl_weight", 0.0) or 0.0)
            hybrid_policy: HybridPolicy | None = None
            runtime: RLRuntime | None = None
            # RL blending is only wired into the default vectorized engine.
            if engine == "default" and model_version:
                hybrid_policy = _load_hybrid_policy(model_version, params)
            elif engine == "default" and rl_weight > 0.0:
                strategy_id = str(
                    job.get("strategy_id")
                    or params.get("strategy_id")
                    or job.get("strategy_version_id")
                )
                runtime = RLRuntime(
                    strategy_id=strategy_id,
                    store=FileStrategyRLStore(),
                    rl_weight=rl_weight,
                    learning=bool(params.get("rl_learning", True)),
                    learning_rate=float(params.get("rl_learning_rate", 0.02)),
                    seed=int(params.get("rl_seed", 7)),
                )
            res = run_engine(
                engine,
                df,
                strategy,
                cfg,
                cancel_check=check,
                hybrid_policy=hybrid_policy,
                rl_runtime=runtime,
                symbol=str(job.get("symbol") or "ASSET"),
            )
        except JobCancelled as exc:
            dur_ms = int((time.perf_counter() - t0) * 1000)
            cpu_ms = int((time.process_time() - cpu0) * 1000)
            return ExecutedJob(
                job_id=job_id,
                run_id=run_id,
                status="cancelled",
                metrics=None,
                trades_uri="",
                error=str(exc),
                usage={
                    "cpu_ms": cpu_ms,
                    "peak_rss_mb": _peak_rss_mb(),
                    "duration_ms": dur_ms,
                },
            )
        except Exception as exc:
            dur_ms = int((time.perf_counter() - t0) * 1000)
            cpu_ms = int((time.process_time() - cpu0) * 1000)
            return ExecutedJob(
                job_id=job_id,
                run_id=run_id,
                status="failed",
                metrics=None,
                trades_uri="",
                error=str(exc),
                usage={
                    "cpu_ms": cpu_ms,
                    "peak_rss_mb": _peak_rss_mb(),
                    "duration_ms": dur_ms,
                },
            )

        dur_ms = int((time.perf_counter() - t0) * 1000)
        cpu_ms = int((time.process_time() - cpu0) * 1000)
        usage = {
            "cpu_ms": cpu_ms,
            "peak_rss_mb": _peak_rss_mb(),
            "duration_ms": dur_ms,
        }

        if res.status == "cancelled":
            return ExecutedJob(
                job_id=job_id,
                run_id=run_id,
                status="cancelled",
                metrics=None,
                trades_uri="",
                error="",
                usage=usage,
            )

        payload_dict = res.to_dict()
        raw_meta = getattr(res, "meta", None) or {}
        rl_meta_extracted = {
            key: raw_meta[key] for key in _RL_META_KEYS if key in raw_meta
        }
        rl_meta: dict[str, Any] | None = rl_meta_extracted or None

        trades_payload: dict[str, Any] = {
            "trades": payload_dict["trades"],
            "equity": payload_dict["equity"],
            "drawdown": payload_dict["drawdown"],
        }
        if rl_meta:
            trades_payload["rl_meta"] = rl_meta
        blob = json.dumps(trades_payload, allow_nan=False).encode("utf-8")
        trades_uri = self._artifacts.save(job_id, "trades.json", blob)

        return ExecutedJob(
            job_id=job_id,
            run_id=run_id,
            status="ok",
            metrics=payload_dict["metrics"],
            trades_uri=trades_uri,
            error="",
            usage=usage,
            dataset_hash=str(dataset_meta.get("dataset_hash") or ""),
            dataset_uri=str(dataset_meta.get("dataset_uri") or ""),
            data_as_of=str(dataset_meta.get("data_as_of") or ""),
            data_from=str(dataset_meta.get("data_from") or ""),
            data_source=str(dataset_meta.get("data_source") or ""),
            rl_meta=rl_meta,
        )
