from __future__ import annotations

import copy
import inspect
import textwrap
from collections.abc import Sequence
from datetime import timedelta
from functools import lru_cache

import numpy as np
import pandas as pd

from sdk.base_strategy import (
    REQUIRED_INPUT_COLUMNS,
    BaseStrategy,
    StrategyContractError,
)

_IST_OFFSET = timedelta(hours=5, minutes=30)
_VALID_SIGNAL_VALUES = (-1, 0, 1)


def _check_ist_datetime(series: pd.Series) -> None:
    if not isinstance(series.dtype, pd.DatetimeTZDtype):
        raise StrategyContractError(
            "Column 'bucket_time' must be timezone-aware (IST / Asia/Kolkata), "
            f"got dtype '{series.dtype}'"
        )
    if series.isna().any():
        raise StrategyContractError("Column 'bucket_time' contains NaT/NaN values")

    first_ts = series.iloc[0]
    offset = first_ts.utcoffset()
    if offset != _IST_OFFSET:
        raise StrategyContractError(
            "Column 'bucket_time' must use IST (UTC+05:30) timezone, "
            f"got offset {offset!r}"
        )


def validate_input_frame(df: pd.DataFrame) -> None:
    """Validate an OHLCV DataFrame against the SDK input contract."""
    if not isinstance(df, pd.DataFrame):
        raise StrategyContractError(
            f"Input must be a pandas DataFrame, got {type(df).__name__}"
        )
    if df.empty:
        raise StrategyContractError("Input DataFrame must not be empty")

    missing = [col for col in REQUIRED_INPUT_COLUMNS if col not in df.columns]
    if missing:
        raise StrategyContractError(
            f"Missing required input column(s): {', '.join(missing)}"
        )

    bucket_time = df["bucket_time"]
    _check_ist_datetime(bucket_time)
    if not (bucket_time.is_monotonic_increasing and bucket_time.is_unique):
        raise StrategyContractError(
            "Column 'bucket_time' must be strictly increasing "
            "(sorted ascending with no duplicate timestamps)"
        )

    for col in REQUIRED_INPUT_COLUMNS:
        if col == "bucket_time":
            continue
        series = df[col]
        if not pd.api.types.is_numeric_dtype(series.dtype):
            raise StrategyContractError(
                f"Input column '{col}' must be numeric, got dtype '{series.dtype}'"
            )
        if series.isna().any():
            raise StrategyContractError(
                f"Input column '{col}' contains NaN values"
            )
        if np.isinf(series.to_numpy(dtype=np.float64)).any():
            raise StrategyContractError(
                f"Input column '{col}' contains infinite (+/-inf) values"
            )


def validate_output_frame(
    input_df: pd.DataFrame,
    output_df: pd.DataFrame,
    plot_overlays: Sequence[str] = (),
    plot_subcharts: Sequence[str] = (),
) -> None:
    """Validate a strategy's returned DataFrame against the SDK output contract."""
    if not isinstance(output_df, pd.DataFrame):
        raise StrategyContractError(
            f"Strategy must return a pandas DataFrame, got {type(output_df).__name__}"
        )

    missing = [col for col in REQUIRED_INPUT_COLUMNS if col not in output_df.columns]
    if missing:
        raise StrategyContractError(
            f"Output DataFrame missing required column(s): {', '.join(missing)}"
        )

    if len(output_df) != len(input_df):
        raise StrategyContractError(
            f"Output row count ({len(output_df)}) must match "
            f"input row count ({len(input_df)})"
        )

    if not output_df["bucket_time"].reset_index(drop=True).equals(
        input_df["bucket_time"].reset_index(drop=True)
    ):
        raise StrategyContractError(
            "Output column 'bucket_time' must not be reordered or modified"
        )

    for col in REQUIRED_INPUT_COLUMNS:
        if col == "bucket_time":
            continue
        input_values = input_df[col].to_numpy()
        output_values = output_df[col].to_numpy()
        if input_values.dtype.kind in "biufc" and output_values.dtype.kind in "biufc":
            same = np.array_equal(input_values, output_values)
        else:
            same = input_df[col].reset_index(drop=True).equals(
                output_df[col].reset_index(drop=True)
            )
        if not same:
            raise StrategyContractError(
                f"Output column '{col}' must preserve input OHLCV values"
            )

    if "signal" not in output_df.columns:
        raise StrategyContractError(
            "Output DataFrame is missing required column 'signal'"
        )

    sig = output_df["signal"]
    is_int = pd.api.types.is_integer_dtype(sig.dtype)
    if pd.api.types.is_bool_dtype(sig.dtype) or not is_int:
        raise StrategyContractError(
            f"Column 'signal' must have integer dtype, got '{sig.dtype}'"
        )
    if sig.isna().any():
        raise StrategyContractError("Column 'signal' must not contain NaN values")
    if not sig.isin(_VALID_SIGNAL_VALUES).all():
        bad = sig[~sig.isin(_VALID_SIGNAL_VALUES)].unique().tolist()
        raise StrategyContractError(
            f"Column 'signal' contains invalid values {bad}; "
            "allowed values are {-1, 0, 1}"
        )

    for col in output_df.columns:
        series = output_df[col]
        is_num = pd.api.types.is_numeric_dtype(series.dtype)
        if is_num and not pd.api.types.is_bool_dtype(series.dtype):
            arr = series.to_numpy(dtype=np.float64, na_value=np.nan)
            if np.isinf(arr).any():
                raise StrategyContractError(
                    f"Output column '{col}' contains infinite (+/-inf) values"
                )

    for overlay in plot_overlays:
        if overlay not in output_df.columns:
            raise StrategyContractError(
                f"Declared plot_overlays column '{overlay}' "
                "not found in output DataFrame"
            )
        if not pd.api.types.is_numeric_dtype(output_df[overlay].dtype):
            raise StrategyContractError(
                f"Declared plot_overlays column '{overlay}' must be numeric, "
                f"got dtype '{output_df[overlay].dtype}'"
            )

    for subchart in plot_subcharts:
        if subchart not in output_df.columns:
            raise StrategyContractError(
                f"Declared plot_subcharts column '{subchart}' "
                "not found in output DataFrame"
            )
        if not pd.api.types.is_numeric_dtype(output_df[subchart].dtype):
            raise StrategyContractError(
                f"Declared plot_subcharts column '{subchart}' must be numeric, "
                f"got dtype '{output_df[subchart].dtype}'"
            )


@lru_cache(maxsize=128)
def _static_lookahead(cls: type) -> tuple[str | None, bool]:
    try:
        source = textwrap.dedent(inspect.getsource(cls))
        from sandbox.ast_validator import validate_source

        result = validate_source(source)
    except Exception:
        return None, False
    for diag in result.diagnostics:
        if diag.severity == "error" and diag.rule_id in (
            "LOOKAHEAD_SHIFT",
            "LOOKAHEAD_ROLLING_CENTER",
            "LOOKAHEAD_ROLLING_APPLY",
        ):
            return f"{diag.rule_id}: {diag.message}", True
    return None, True


def _lookahead_diagnostic(
    strategy: BaseStrategy,
) -> tuple[str | None, bool]:
    """Return (first static look-ahead error, whether source was inspected)."""
    return _static_lookahead(type(strategy))


def _probe_signals(
    strategy: BaseStrategy, frame: pd.DataFrame
) -> np.ndarray | None:
    try:
        probe = copy.deepcopy(strategy)
    except Exception:
        probe = strategy
    try:
        out = probe.generate_signals(frame)
        return out["signal"].to_numpy(dtype=np.int64)
    except Exception:
        return None


def _validate_signals_causal(
    strategy: BaseStrategy,
    df: pd.DataFrame,
    output_df: pd.DataFrame,
    *,
    static_error: str | None,
    static_checked: bool,
) -> None:
    if static_error is not None:
        raise StrategyContractError(
            f"Strategy uses look-ahead information ({static_error}); "
            "signals must depend only on data available at the time"
        )
    n = len(df)
    if n <= 1:
        return
    if static_checked and n > 2048:
        return
    baseline = output_df["signal"].to_numpy(dtype=np.int64)

    # Mutate future rows and require all earlier signals to stay identical.
    if n <= 2048:
        cut = n // 2
        mutated = df.copy(deep=True)
        future = mutated.index[cut + 1 :]
        if len(future):
            for col in ("open", "high", "low", "close"):
                mutated.loc[future, col] = (
                    mutated.loc[future, col].astype(float) * 7.0 + 13.0
                )
            mutated.loc[future, "volume"] = (
                mutated.loc[future, "volume"].astype(float) * 11.0 + 1.0
            )
            mutated_signals = _probe_signals(strategy, mutated)
            if mutated_signals is not None and not np.array_equal(
                mutated_signals[: cut + 1], baseline[: cut + 1]
            ):
                raise StrategyContractError(
                    "Strategy signals are not causal: signals change when "
                    "future bars are modified"
                )

    # Truncating the tail must not change signals that were already observable.
    probe_len = n - 1 if n <= 2048 else 512
    prefix_signals = _probe_signals(
        strategy, df.iloc[:probe_len].copy(deep=True)
    )
    if prefix_signals is not None and not np.array_equal(
        prefix_signals, baseline[:probe_len]
    ):
        raise StrategyContractError(
            "Strategy signals are not causal: signals depend on future bars"
        )


def execute_strategy(
    strategy: BaseStrategy,
    df: pd.DataFrame,
    *,
    check_causality: bool = True,
) -> pd.DataFrame:
    """Validate input, run ``generate_signals`` safely, and validate output."""
    validate_input_frame(df)
    static_error, static_checked = _lookahead_diagnostic(strategy)
    input_copy = df.copy(deep=True)
    result = strategy.generate_signals(input_copy)
    validate_output_frame(
        input_df=df,
        output_df=result,
        plot_overlays=strategy.plot_overlays,
        plot_subcharts=strategy.plot_subcharts,
    )
    if check_causality:
        _validate_signals_causal(
            strategy,
            df,
            result,
            static_error=static_error,
            static_checked=static_checked,
        )
    return result
