from __future__ import annotations

import sys
import types
from pathlib import Path
from typing import Any

import numpy as np
import pandas as pd
import pytest

from sdk import (
    STRATEGY_TEMPLATE,
    BaseStrategy,
    Signal,
    StrategyContractError,
    execute_strategy,
    validate_input_frame,
    validate_output_frame,
)
from sdk.examples import (
    BuyAndHoldStrategy,
    EMACrossStrategy,
    RSIMeanReversionStrategy,
)

FIXTURE_PATH = Path(__file__).parent / "fixtures" / "ohlcv.csv"


@pytest.fixture()
def ohlcv_df() -> pd.DataFrame:
    df = pd.read_csv(FIXTURE_PATH)
    df["bucket_time"] = pd.to_datetime(df["bucket_time"])
    return df


def _ensure_pandas_ta_or_shim(monkeypatch: pytest.MonkeyPatch) -> None:
    """Use real pandas_ta if installed, else provide a minimal EMA/RSI shim."""
    try:
        import pandas_ta  # type: ignore[import-not-found]  # noqa: F401
        return
    except ImportError:
        shim = types.ModuleType("pandas_ta")

        def ema(series: pd.Series, length: int = 10) -> pd.Series:
            return series.ewm(span=length, adjust=False).mean()

        def rsi(series: pd.Series, length: int = 14) -> pd.Series:
            delta = series.diff()
            gain = delta.clip(lower=0.0).ewm(alpha=1.0 / length, adjust=False).mean()
            loss = (-delta.clip(upper=0.0)).ewm(alpha=1.0 / length, adjust=False).mean()
            rs = gain / loss.replace(0.0, np.nan)
            return (100.0 - (100.0 / (1.0 + rs))).fillna(50.0)

        shim.ema = ema  # type: ignore[attr-defined]
        shim.rsi = rsi  # type: ignore[attr-defined]
        monkeypatch.setitem(sys.modules, "pandas_ta", shim)


def test_template_runs_on_500_row_frame(
    ohlcv_df: pd.DataFrame, monkeypatch: pytest.MonkeyPatch
) -> None:
    _ensure_pandas_ta_or_shim(monkeypatch)
    ns: dict[str, Any] = {}
    exec(STRATEGY_TEMPLATE, ns)  # noqa: S102
    strategy_cls = ns["UserStrategy"]
    strat: BaseStrategy = strategy_cls()

    out = execute_strategy(strat, ohlcv_df)
    assert len(out) == 500
    assert (out["signal"] == int(Signal.BUY)).any()
    assert (out["signal"] == int(Signal.SELL)).any()
    assert strat.plot_overlays == ["ema_fast", "ema_slow"]
    assert strat.plot_subcharts == ["rsi"]


def test_float_signal_raises_actionable_error(ohlcv_df: pd.DataFrame) -> None:
    class FloatSignalStrategy(BaseStrategy):
        def generate_signals(self, df: pd.DataFrame) -> pd.DataFrame:
            df["signal"] = 0.0
            df.loc[df.index[0], "signal"] = 1.0
            return df

    with pytest.raises(StrategyContractError) as exc_info:
        execute_strategy(FloatSignalStrategy(), ohlcv_df)
    msg = str(exc_info.value)
    assert "signal" in msg
    assert "float" in msg.lower()


def test_missing_close_raises_error(ohlcv_df: pd.DataFrame) -> None:
    bad = ohlcv_df.drop(columns=["close"])
    with pytest.raises(StrategyContractError, match="close"):
        validate_input_frame(bad)


def test_unsorted_bucket_time_raises_error(ohlcv_df: pd.DataFrame) -> None:
    bad = ohlcv_df.iloc[::-1].reset_index(drop=True)
    with pytest.raises(StrategyContractError, match="bucket_time"):
        validate_input_frame(bad)


def test_nan_in_close_raises_error(ohlcv_df: pd.DataFrame) -> None:
    bad = ohlcv_df.copy()
    bad.loc[5, "close"] = np.nan
    with pytest.raises(StrategyContractError, match="close.*NaN|NaN.*close"):
        validate_input_frame(bad)


def test_undeclared_plot_overlay_raises_error(ohlcv_df: pd.DataFrame) -> None:
    class BadOverlayStrategy(BaseStrategy):
        plot_overlays = ["nonexistent_ema"]

        def generate_signals(self, df: pd.DataFrame) -> pd.DataFrame:
            df["signal"] = 0
            return df

    with pytest.raises(StrategyContractError, match="nonexistent_ema"):
        execute_strategy(BadOverlayStrategy(), ohlcv_df)


@pytest.mark.parametrize(
    ("bad_sig_values", "match"),
    [
        ([2] * 500, r"\{-1, 0, 1\}"),
        ([True] * 500, r"integer dtype"),
    ],
)
def test_invalid_signal_values_or_bool_dtype(
    ohlcv_df: pd.DataFrame, bad_sig_values: list[Any], match: str
) -> None:
    out = ohlcv_df.copy()
    out["signal"] = bad_sig_values
    with pytest.raises(StrategyContractError, match=match):
        validate_output_frame(ohlcv_df, out)


def test_inf_in_output_raises_error(ohlcv_df: pd.DataFrame) -> None:
    out = ohlcv_df.copy()
    out["signal"] = 0
    out["ema_fast"] = np.inf
    with pytest.raises(StrategyContractError, match="infinite"):
        validate_output_frame(ohlcv_df, out, plot_overlays=["ema_fast"])


def test_buy_and_hold_signals(ohlcv_df: pd.DataFrame) -> None:
    strat = BuyAndHoldStrategy()
    out = execute_strategy(strat, ohlcv_df)
    assert out["signal"].iloc[0] == int(Signal.BUY)
    assert (out["signal"].iloc[1:] == int(Signal.HOLD)).all()
    assert strat.warmup_bars == 0


def test_reference_strategies_and_determinism(ohlcv_df: pd.DataFrame) -> None:
    ema = EMACrossStrategy()
    rsi = RSIMeanReversionStrategy()

    assert ema.warmup_bars == 21
    assert rsi.warmup_bars == 14

    original = ohlcv_df.copy(deep=True)
    out1 = execute_strategy(ema, ohlcv_df)
    out2 = execute_strategy(ema, ohlcv_df)
    pd.testing.assert_frame_equal(out1, out2)
    pd.testing.assert_frame_equal(ohlcv_df, original)

    assert (out1["signal"] == int(Signal.BUY)).any()
    assert (out1["signal"] == int(Signal.SELL)).any()

    rsi_out = execute_strategy(rsi, ohlcv_df)
    assert "rsi" in rsi_out.columns
    assert set(rsi_out["signal"].unique()).issubset({-1, 0, 1})


def test_on_bar_raises_not_implemented(ohlcv_df: pd.DataFrame) -> None:
    strat = BuyAndHoldStrategy()
    with pytest.raises(NotImplementedError):
        strat.on_bar(ohlcv_df.iloc[0], ohlcv_df)
