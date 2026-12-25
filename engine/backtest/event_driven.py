"""Point-in-time event-driven backtest engine with strict causality guards."""

from __future__ import annotations

import argparse
from collections.abc import Callable
from decimal import Decimal
from pathlib import Path
from typing import Any, cast

import numpy as np
import pandas as pd

from sdk import BaseStrategy, Signal, StrategyContractError, validate_input_frame

from .confidence import ConfidenceContext, ConfidenceProvider
from .execution import ExecutionSimulator
from .stop_policy import atr_series, atr_value
from .types import BacktestConfig, BacktestResult, SizingRule

_CANCEL_POLL_INTERVAL = 100
_DEFAULT_HISTORY_TAIL = 500
_READONLY_ERR = "HistoryView is read-only; in-place mutation is forbidden"
_BAR_READONLY_ERR = "current_bar is read-only; in-place mutation is forbidden"


class _GuardedILocIndexer:
    """Wrapper around DataFrame.iloc that blocks out-of-window reads and mutations."""

    def __init__(self, frame: pd.DataFrame, length: int) -> None:
        self._frame = frame
        self._length = length

    def _check_key(self, key: Any) -> None:
        row_key = key[0] if isinstance(key, tuple) else key
        if isinstance(row_key, (int, np.integer)):
            idx = int(row_key)
            if idx >= self._length or idx < -self._length:
                raise IndexError(
                    f"Cannot access bar index {idx} outside HistoryView window "
                    f"of length {self._length}"
                )
        elif isinstance(row_key, slice):
            if row_key.stop is not None and row_key.stop > self._length:
                raise IndexError(
                    f"Cannot slice stop={row_key.stop} beyond HistoryView window "
                    f"of length {self._length}"
                )
            if row_key.start is not None and row_key.start >= self._length:
                raise IndexError(
                    f"Cannot slice start={row_key.start} at/beyond HistoryView window "
                    f"of length {self._length}"
                )

    def __getitem__(self, key: Any) -> Any:
        self._check_key(key)
        return pd.DataFrame.iloc.__get__(self._frame, HistoryView)[key]

    def __setitem__(self, key: Any, value: Any) -> None:
        raise PermissionError(_READONLY_ERR)


class _GuardedReadOnlyIndexer:
    """Wrapper around loc/at/iat that blocks all mutations."""

    def __init__(self, indexer: Any) -> None:
        self._indexer = indexer

    def __getitem__(self, key: Any) -> Any:
        return self._indexer[key]

    def __setitem__(self, key: Any, value: Any) -> None:
        raise PermissionError(_READONLY_ERR)


class HistoryView(pd.DataFrame):
    """Read-only, causality-enforced DataFrame slice of strictly prior bars.

    Guarantees:
    - Holds an isolated copy of ``df.iloc[start:i]`` (never the full frame).
    - Blocks in-place mutation via ``__setitem__``, ``loc``, ``iloc``, ``at``,
      ``iat``, ``insert``, ``pop``, ``update``, and ``drop(inplace=True)``.
    - Blocks ``.iloc`` indexing or slicing at or beyond ``len(self)`` so a
      strategy cannot probe for row ``i`` (current) or ``i + 1`` (future).
    """

    @property
    def _constructor(self) -> type[pd.DataFrame]:
        return pd.DataFrame

    @classmethod
    def from_dataframe(cls, slice_df: pd.DataFrame) -> HistoryView:
        """Create a read-only HistoryView from a pre-sliced DataFrame."""
        copied = slice_df.copy(deep=True)
        view = cls(copied)
        for col in view.columns:
            arr = view[col].to_numpy()
            if arr.flags.writeable:
                try:
                    arr.flags.writeable = False
                except ValueError:
                    pass
        return view

    @property
    def iloc(self) -> Any:
        return _GuardedILocIndexer(self, len(self))

    @property
    def loc(self) -> Any:
        return _GuardedReadOnlyIndexer(super().loc)

    @property
    def at(self) -> Any:
        return _GuardedReadOnlyIndexer(super().at)

    @property
    def iat(self) -> Any:
        return _GuardedReadOnlyIndexer(super().iat)

    def __setitem__(self, key: Any, value: Any) -> None:
        raise PermissionError(_READONLY_ERR)

    def insert(self, *args: Any, **kwargs: Any) -> None:
        raise PermissionError(_READONLY_ERR)

    def pop(self, item: Any) -> Any:
        raise PermissionError(_READONLY_ERR)

    def update(self, *args: Any, **kwargs: Any) -> None:
        raise PermissionError(_READONLY_ERR)

    def drop(self, *args: Any, **kwargs: Any) -> Any:
        if kwargs.get("inplace"):
            raise PermissionError(
                "HistoryView is read-only; in-place mutation is forbidden"
            )
        return super().drop(*args, **kwargs)


class ReadOnlyBar(pd.Series):
    """Read-only pd.Series representing the current bar."""

    @property
    def _constructor(self) -> type[pd.Series]:
        return pd.Series

    @classmethod
    def from_series(cls, row: pd.Series) -> ReadOnlyBar:
        copied = row.copy(deep=True)
        return cls(copied)

    def __setitem__(self, key: Any, value: Any) -> None:
        raise PermissionError(_BAR_READONLY_ERR)


def _normalize_signal(raw: Any, bar_idx: int) -> int:
    if isinstance(raw, bool):
        raise StrategyContractError(
            f"on_bar() at bar {bar_idx} returned bool {raw!r}; expected Signal or int"
        )
    if isinstance(raw, Signal):
        return int(raw)
    if isinstance(raw, (int, np.integer)):
        val = int(raw)
        if val in (-1, 0, 1):
            return val
    raise StrategyContractError(
        f"on_bar() at bar {bar_idx} returned invalid signal {raw!r}; "
        "expected one of {-1, 0, 1}"
    )


def run(
    df: pd.DataFrame,
    strategy: BaseStrategy,
    config: BacktestConfig | None = None,
    *,
    history_window: int | None = None,
    warmup_bars: int | None = None,
    cancel_check: Callable[[], bool] | None = None,
    confidence_provider: ConfidenceProvider | None = None,
    warmup_rows: int = 0,
) -> BacktestResult:
    """Run a strictly causal point-in-time event-driven backtest.

    For each bar ``i`` from ``warmup`` to ``len(df) - 1``, passes only
    ``current_bar = df.iloc[i]`` (as ``ReadOnlyBar``) and
    ``history = HistoryView(df.iloc[max(0, i - max_window):i])`` (strictly < ``i``)
    to ``strategy.on_bar(current_bar, history)``. Signals execute at the next
    bar's open via the shared ``ExecutionSimulator``.
    """
    cfg = config or BacktestConfig()
    if cfg.signal_lag_bars < 1:
        raise ValueError(
            f"signal_lag_bars must be >= 1, got {cfg.signal_lag_bars}"
        )

    validate_input_frame(df)
    if warmup_rows < 0 or warmup_rows >= len(df):
        raise ValueError(
            f"warmup_rows must be in [0, bar count), got {warmup_rows}"
        )
    n_bars = len(df) - warmup_rows
    warmup = strategy.warmup_bars if warmup_bars is None else warmup_bars
    if warmup < 0:
        raise ValueError(f"warmup_bars must be non-negative, got {warmup}")

    tail = _DEFAULT_HISTORY_TAIL if history_window is None else history_window
    if tail < 0:
        raise ValueError(f"history_window must be non-negative, got {tail}")
    max_window = max(warmup, warmup_rows) + tail

    target = df.iloc[warmup_rows:]
    opens = target["open"].to_numpy(dtype=np.float64)
    closes = target["close"].to_numpy(dtype=np.float64)
    volumes = target["volume"].to_numpy(dtype=np.int64)
    atr_values = atr_series(df) if cfg.stop_policy is not None else None
    if atr_values is not None:
        atr_values = atr_values.iloc[warmup_rows:].reset_index(drop=True)
    ts_list = pd.DatetimeIndex(target["bucket_time"]).to_pydatetime().tolist()
    ts_iso = [t.isoformat() for t in ts_list]

    sim = ExecutionSimulator(cfg, ts_list, ts_iso)

    strategy.on_start()
    try:
        for j in range(n_bars):
            i = warmup_rows + j
            if cancel_check is not None and j % _CANCEL_POLL_INTERVAL == 0:
                if cancel_check():
                    return sim.cancelled_result()

            confidence: float | None = None
            bar: pd.Series | None = None
            if i < warmup:
                sig = 0
            else:
                start = max(0, i - max_window)
                hist = HistoryView.from_dataframe(df.iloc[start:i])
                bar = ReadOnlyBar.from_series(df.iloc[i])
                raw_sig = strategy.on_bar(bar, hist)
                sig = _normalize_signal(raw_sig, i)
                if (
                    cfg.sizing_rule is SizingRule.CONFIDENCE_SCALED
                    and confidence_provider is not None
                    and sig != 0
                ):
                    confidence = confidence_provider.confidence(
                        ConfidenceContext(
                            bar_index=j,
                            timestamp=ts_list[j],
                            bar=cast(dict[str, Any], bar.to_dict()),
                            history=hist,
                        )
                    )

            sim.on_bar(
                bar_idx=j,
                raw_signal=sig,
                ref_open=Decimal(str(opens[j])),
                ref_close=Decimal(str(closes[j])),
                bar_vol=int(volumes[j]),
                confidence=confidence,
                low=Decimal(str(target["low"].iloc[j])),
                high=Decimal(str(target["high"].iloc[j])),
                atr=(
                    atr_value(atr_values, j)
                    if atr_values is not None
                    else None
                ),
                stop_context=(
                    cast(dict[str, Any], bar.to_dict())
                    if cfg.stop_policy is not None and bar is not None
                    else None
                ),
            )
    finally:
        strategy.on_stop()

    final_close = Decimal(str(closes[-1])) if n_bars > 0 else Decimal("0")
    result = sim.finalize(final_close=final_close, indicator_series={})
    result.meta["engine"] = "bar-by-bar"
    return result


class _EventBuyAndHold(BaseStrategy):
    """Built-in event-driven buy-and-hold reference strategy for CLI usage."""

    params: dict[str, Any] = {}

    def generate_signals(self, df: pd.DataFrame) -> pd.DataFrame:
        out = df.copy()
        out["signal"] = 0
        if not out.empty:
            out.loc[out.index[0], "signal"] = 1
        return out

    def on_bar(self, current_bar: pd.Series, history: pd.DataFrame) -> Signal:
        return Signal.BUY if len(history) == 0 else Signal.HOLD


class _EventEMACross(BaseStrategy):
    """Built-in event-driven EMA crossover reference strategy for CLI usage."""

    params: dict[str, Any] = {"ema_fast": 9, "ema_slow": 21, "rsi_period": 14}

    def generate_signals(self, df: pd.DataFrame) -> pd.DataFrame:
        raise NotImplementedError("Use EMACrossStrategy for vectorized runs")

    def on_bar(self, current_bar: pd.Series, history: pd.DataFrame) -> Signal:
        fast = int(self.params["ema_fast"])
        slow = int(self.params["ema_slow"])
        rsi_period = int(self.params["rsi_period"])

        closes = pd.concat(
            [history["close"], pd.Series([current_bar["close"]])],
            ignore_index=True,
        )
        if len(closes) < 2:
            return Signal.HOLD

        ema_fast = closes.ewm(span=fast, adjust=False).mean()
        ema_slow = closes.ewm(span=slow, adjust=False).mean()

        delta = closes.diff()
        gain = delta.clip(lower=0.0).ewm(alpha=1.0 / rsi_period, adjust=False).mean()
        loss = (-delta.clip(upper=0.0)).ewm(alpha=1.0 / rsi_period, adjust=False).mean()
        rs = gain / loss.replace(0.0, float("nan"))
        rsi = (100.0 - (100.0 / (1.0 + rs))).fillna(50.0)

        f_cur, f_prev = float(ema_fast.iloc[-1]), float(ema_fast.iloc[-2])
        s_cur, s_prev = float(ema_slow.iloc[-1]), float(ema_slow.iloc[-2])
        r_cur = float(rsi.iloc[-1])

        if f_cur > s_cur and f_prev <= s_prev and r_cur > 50.0:
            return Signal.BUY
        if f_cur < s_cur and f_prev >= s_prev:
            return Signal.SELL
        return Signal.HOLD


_CLI_STRATEGIES: dict[str, type[BaseStrategy]] = {
    "buy_and_hold": _EventBuyAndHold,
    "ema_cross": _EventEMACross,
}


def _load_csv(csv_path: Path) -> pd.DataFrame:
    df = pd.read_csv(csv_path)
    ts = pd.to_datetime(df["bucket_time"])
    if ts.dt.tz is None:
        ts = ts.dt.tz_localize("Asia/Kolkata")
    else:
        ts = ts.dt.tz_convert("Asia/Kolkata")
    df["bucket_time"] = ts
    if "oi" not in df.columns:
        df["oi"] = 0
    return df


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(
        prog="python -m engine.backtest.event_driven",
        description="Run a point-in-time event-driven backtest from an OHLCV CSV.",
    )
    parser.add_argument("--csv", required=True, help="Path to OHLCV CSV file.")
    parser.add_argument(
        "--strategy",
        required=True,
        choices=sorted(_CLI_STRATEGIES.keys()),
        help="Built-in event-driven reference strategy name.",
    )
    parser.add_argument("--tf", default="5m", help="Bar timeframe (e.g. 1m, 5m, 1d).")
    parser.add_argument(
        "--capital",
        default="100000",
        help="Initial capital in INR (Decimal string).",
    )
    parser.add_argument(
        "--json",
        nargs="?",
        const="-",
        default=None,
        dest="json_out",
        help="Emit JSON (to stdout if no path given, or write to file path).",
    )
    args = parser.parse_args(argv)

    df = _load_csv(Path(args.csv))
    strategy = _CLI_STRATEGIES[args.strategy]()
    capital = Decimal(str(args.capital))
    cfg = BacktestConfig(
        timeframe=args.tf,
        initial_capital=capital,
        sizing_rule=SizingRule.FIXED_CAPITAL,
        sizing_value=capital,
    )
    result = run(df, strategy, cfg, warmup_bars=0)

    if args.json_out is not None:
        payload = result.to_json(indent=2)
        if args.json_out == "-":
            print(payload)
        else:
            Path(args.json_out).write_text(payload, encoding="utf-8")
    else:
        m = result.metrics
        net = m.net_pnl if m is not None else None
        trades = m.total_trades if m is not None else 0
        print(
            f"status={result.status} mode=event_driven strategy={args.strategy} "
            f"tf={args.tf} bars={len(df)} trades={trades} net_pnl={net}"
        )
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
