"""Triple-barrier labels with MAE/MFE and cost-aware outcomes (SS-045).

The label for bar ``i`` is evaluated on a trade entered at the next bar's open
(``i + 1``) so the signal is fully known before entry. Barrier hits are scanned
forward, which is intentional: labels are future-looking by construction. The
walk-forward splitter in :mod:`ml.splits` purges every training label whose
window reaches into the test fold.
"""

from __future__ import annotations

from dataclasses import dataclass
from decimal import ROUND_FLOOR, ROUND_HALF_UP, Decimal
from typing import Any, Literal

import numpy as np
import pandas as pd

from costs import (
    DEFAULT_COST_CONFIG,
    CostConfig,
    Segment,
    Side,
    charges_for,
    money,
)
from engine.marketcal import Calendar
from sdk import validate_input_frame

LABEL_VERSION = "1.0.0"

IST_TIMEZONE = "Asia/Kolkata"

LabelHorizon = Literal["intraday", "long_term"]
TradeSide = Literal["long", "short"]

LABEL_COLUMNS: tuple[str, ...] = (
    "label",
    "barrier",
    "label_return",
    "net_pnl",
    "gross_pnl",
    "charges",
    "entry_price",
    "exit_price",
    "profit_price",
    "stop_price",
    "entry_index",
    "exit_index",
    "label_end_index",
    "entry_time",
    "exit_time",
    "label_end_time",
    "bars_held",
    "mae_pct",
    "mfe_pct",
)

_UNRESOLVED = "unresolved"


@dataclass(frozen=True, slots=True)
class LabelConfig:
    """Configuration for a triple-barrier label run.

    ``max_bars`` is the time barrier measured in bars *including* the entry
    bar. For ``horizon="intraday"`` the window is additionally clipped at the
    end of the entry session so labels never span an overnight gap.
    """

    horizon: LabelHorizon = "intraday"
    profit_target_pct: Decimal = Decimal("0.01")
    stop_loss_pct: Decimal = Decimal("0.005")
    max_bars: int = 12
    side: TradeSide = "long"
    notional: Decimal = Decimal("100000")
    qty: int | None = None
    segment: Segment | None = None
    cost_config: CostConfig | None = None
    include_costs: bool = True
    version: str = LABEL_VERSION

    def __post_init__(self) -> None:
        if self.horizon not in ("intraday", "long_term"):
            raise ValueError(
                f"horizon must be 'intraday' or 'long_term', got {self.horizon!r}"
            )
        if self.side not in ("long", "short"):
            raise ValueError(f"side must be 'long' or 'short', got {self.side!r}")
        if self.profit_target_pct <= 0:
            raise ValueError("profit_target_pct must be positive")
        if self.stop_loss_pct <= 0:
            raise ValueError("stop_loss_pct must be positive")
        if self.max_bars < 1:
            raise ValueError(f"max_bars must be >= 1, got {self.max_bars}")
        if self.notional <= 0:
            raise ValueError("notional must be positive")
        if self.qty is not None and self.qty < 1:
            raise ValueError(f"qty must be >= 1 when provided, got {self.qty}")
        if not isinstance(self.profit_target_pct, Decimal):
            raise TypeError("profit_target_pct must be a Decimal")
        if not isinstance(self.stop_loss_pct, Decimal):
            raise TypeError("stop_loss_pct must be a Decimal")
        if not isinstance(self.notional, Decimal):
            raise TypeError("notional must be a Decimal")

    @property
    def resolved_segment(self) -> Segment:
        if self.segment is not None:
            return Segment(self.segment)
        if self.horizon == "long_term":
            return Segment.EQUITY_DELIVERY
        return Segment.EQUITY_INTRADAY

    @property
    def resolved_cost_config(self) -> CostConfig:
        return self.cost_config or DEFAULT_COST_CONFIG

    def to_dict(self) -> dict[str, Any]:
        """JSON-safe, hash-stable representation for the dataset manifest."""
        return {
            "version": self.version,
            "horizon": self.horizon,
            "profit_target_pct": str(self.profit_target_pct),
            "stop_loss_pct": str(self.stop_loss_pct),
            "max_bars": self.max_bars,
            "side": self.side,
            "notional": str(self.notional),
            "qty": self.qty,
            "segment": self.resolved_segment.value,
            "cost_config_version": self.resolved_cost_config.version,
            "include_costs": self.include_costs,
        }


def default_label_config(horizon: LabelHorizon = "intraday") -> LabelConfig:
    """Return conservative defaults for an intraday or long-term horizon."""
    if horizon == "long_term":
        return LabelConfig(
            horizon="long_term",
            profit_target_pct=Decimal("0.05"),
            stop_loss_pct=Decimal("0.03"),
            max_bars=20,
        )
    return LabelConfig(
        horizon="intraday",
        profit_target_pct=Decimal("0.01"),
        stop_loss_pct=Decimal("0.005"),
        max_bars=12,
    )


def _round_trip(
    *,
    entry_px: Decimal,
    exit_px: Decimal,
    qty: int,
    side: TradeSide,
    segment: Segment,
    cfg: CostConfig,
    include_costs: bool,
) -> tuple[Decimal, Decimal, Decimal]:
    """Return ``(gross, charges, net)`` for a long or short round trip."""
    if side == "long":
        gross = money((exit_px - entry_px) * Decimal(qty))
        entry_side, exit_side = Side.BUY, Side.SELL
    else:
        gross = money((entry_px - exit_px) * Decimal(qty))
        entry_side, exit_side = Side.SELL, Side.BUY

    if not include_costs:
        return gross, Decimal("0.00"), gross

    entry_charges = charges_for(
        entry_side, segment, entry_px * Decimal(qty), cfg
    )
    exit_charges = charges_for(
        exit_side, segment, exit_px * Decimal(qty), cfg
    )
    total_charges = money(entry_charges.total() + exit_charges.total())
    net = money(gross - total_charges)
    return gross, total_charges, net


def _scan_barriers(
    *,
    entry_idx: int,
    last_idx: int,
    entry_px: Decimal,
    profit_px: Decimal,
    stop_px: Decimal,
    side: TradeSide,
    open_arr: np.ndarray,
    high_arr: np.ndarray,
    low_arr: np.ndarray,
    close_arr: np.ndarray,
) -> tuple[str, int, Decimal]:
    """Find the first barrier touched, returning ``(barrier, index, price)``.

    OHLC cannot reveal the intrabar path. If both barriers are touched inside
    the same bar we conservatively assume the stop was hit first. Gaps through
    a barrier fill at the bar open rather than at the barrier price.
    """
    for j in range(entry_idx, last_idx + 1):
        open_px = money(Decimal(str(float(open_arr[j]))))
        high_px = Decimal(str(float(high_arr[j])))
        low_px = Decimal(str(float(low_arr[j])))

        if side == "long":
            if open_px <= stop_px:
                return "stop_loss", j, open_px
            if open_px >= profit_px:
                return "profit_target", j, open_px
            both = low_px <= stop_px and high_px >= profit_px
            if both or low_px <= stop_px:
                return "stop_loss", j, stop_px
            if high_px >= profit_px:
                return "profit_target", j, profit_px
        else:
            if open_px >= stop_px:
                return "stop_loss", j, open_px
            if open_px <= profit_px:
                return "profit_target", j, open_px
            both = high_px >= stop_px and low_px <= profit_px
            if both or high_px >= stop_px:
                return "stop_loss", j, stop_px
            if low_px <= profit_px:
                return "profit_target", j, profit_px

    exit_px = money(Decimal(str(float(close_arr[last_idx]))))
    return "time_horizon", last_idx, exit_px


def triple_barrier_labels(
    df: pd.DataFrame,
    config: LabelConfig | None = None,
    *,
    calendar: Calendar | None = None,
) -> pd.DataFrame:
    """Compute triple-barrier labels for every row in ``df``.

    The returned frame is index-aligned with ``df``. Rows without a complete
    forward window (the tail of the data) are marked ``barrier="unresolved"``
    with ``label=pd.NA``; :func:`ml.dataset.build_dataset` drops them.
    """
    validate_input_frame(df)
    cfg = config or default_label_config()
    n = len(df)

    open_arr = df["open"].to_numpy(dtype=np.float64)
    high_arr = df["high"].to_numpy(dtype=np.float64)
    low_arr = df["low"].to_numpy(dtype=np.float64)
    close_arr = df["close"].to_numpy(dtype=np.float64)
    ts = pd.to_datetime(df["bucket_time"]).dt.tz_convert(IST_TIMEZONE)
    dates = ts.dt.date.to_numpy()

    last_idx_by_date: dict[object, int] = {}
    for idx, day in enumerate(dates):
        last_idx_by_date[day] = idx

    segment = cfg.resolved_segment
    cost_config = cfg.resolved_cost_config

    labels: list[int | None] = []
    barriers: list[str] = []
    label_returns: list[float | None] = []
    net_pnls: list[str | None] = []
    gross_pnls: list[str | None] = []
    charges_list: list[str | None] = []
    entry_prices: list[str | None] = []
    exit_prices: list[str | None] = []
    profit_prices: list[str | None] = []
    stop_prices: list[str | None] = []
    entry_indices: list[int | None] = []
    exit_indices: list[int | None] = []
    entry_times: list[pd.Timestamp | None] = []
    exit_times: list[pd.Timestamp | None] = []
    bars_held: list[int | None] = []
    mae_pcts: list[float | None] = []
    mfe_pcts: list[float | None] = []

    for i in range(n):
        entry_idx = i + 1
        if entry_idx >= n:
            labels.append(None)
            barriers.append(_UNRESOLVED)
            label_returns.append(None)
            net_pnls.append(None)
            gross_pnls.append(None)
            charges_list.append(None)
            entry_prices.append(None)
            exit_prices.append(None)
            profit_prices.append(None)
            stop_prices.append(None)
            entry_indices.append(None)
            exit_indices.append(None)
            entry_times.append(None)
            exit_times.append(None)
            bars_held.append(None)
            mae_pcts.append(None)
            mfe_pcts.append(None)
            continue

        entry_time = ts.iloc[entry_idx]
        entry_px = money(Decimal(str(float(open_arr[entry_idx]))))
        if entry_px <= 0:
            labels.append(None)
            barriers.append(_UNRESOLVED)
            label_returns.append(None)
            net_pnls.append(None)
            gross_pnls.append(None)
            charges_list.append(None)
            entry_prices.append(str(entry_px))
            exit_prices.append(None)
            profit_prices.append(None)
            stop_prices.append(None)
            entry_indices.append(entry_idx)
            exit_indices.append(None)
            entry_times.append(entry_time)
            exit_times.append(None)
            bars_held.append(None)
            mae_pcts.append(None)
            mfe_pcts.append(None)
            continue

        last_idx = min(entry_idx + cfg.max_bars - 1, n - 1)
        if cfg.horizon == "intraday":
            last_idx = min(last_idx, last_idx_by_date[dates[entry_idx]])

        if cfg.side == "long":
            profit_px = money(entry_px * (Decimal("1") + cfg.profit_target_pct))
            stop_px = money(entry_px * (Decimal("1") - cfg.stop_loss_pct))
        else:
            profit_px = money(entry_px * (Decimal("1") - cfg.profit_target_pct))
            stop_px = money(entry_px * (Decimal("1") + cfg.stop_loss_pct))

        barrier, exit_idx, exit_px = _scan_barriers(
            entry_idx=entry_idx,
            last_idx=last_idx,
            entry_px=entry_px,
            profit_px=profit_px,
            stop_px=stop_px,
            side=cfg.side,
            open_arr=open_arr,
            high_arr=high_arr,
            low_arr=low_arr,
            close_arr=close_arr,
        )

        qty = cfg.qty
        if qty is None:
            qty = int(
                (cfg.notional / entry_px).to_integral_value(rounding=ROUND_FLOOR)
            )
            qty = max(1, qty)
        if qty < 1:
            raise ValueError("Resolved label produced non-positive quantity")

        gross, total_charges, net = _round_trip(
            entry_px=entry_px,
            exit_px=exit_px,
            qty=qty,
            side=cfg.side,
            segment=segment,
            cfg=cost_config,
            include_costs=cfg.include_costs,
        )
        turnover = entry_px * Decimal(qty)
        label_return = (net / turnover).quantize(
            Decimal("0.0000000001"), rounding=ROUND_HALF_UP
        )

        window_high = high_arr[entry_idx : exit_idx + 1]
        window_low = low_arr[entry_idx : exit_idx + 1]
        entry_float = float(entry_px)
        if cfg.side == "long":
            mfe = (float(window_high.max()) - entry_float) / entry_float
            mae = (float(window_low.min()) - entry_float) / entry_float
        else:
            mfe = (entry_float - float(window_low.min())) / entry_float
            mae = (entry_float - float(window_high.max())) / entry_float

        if net > 0:
            label = 1
        elif net < 0:
            label = -1
        else:
            label = 0

        labels.append(label)
        barriers.append(barrier)
        label_returns.append(round(float(label_return), 10))
        net_pnls.append(str(net))
        gross_pnls.append(str(gross))
        charges_list.append(str(total_charges))
        entry_prices.append(str(entry_px))
        exit_prices.append(str(exit_px))
        profit_prices.append(str(profit_px))
        stop_prices.append(str(stop_px))
        entry_indices.append(entry_idx)
        exit_indices.append(exit_idx)
        entry_times.append(entry_time)
        exit_times.append(ts.iloc[exit_idx])
        bars_held.append(exit_idx - entry_idx)
        mae_pcts.append(round(mae, 10))
        mfe_pcts.append(round(mfe, 10))

    out = pd.DataFrame(index=df.index)
    out["label"] = pd.Series(labels, index=df.index, dtype="Int64")
    out["barrier"] = pd.Series(barriers, index=df.index, dtype="object")
    out["label_return"] = pd.Series(label_returns, index=df.index, dtype="float64")
    out["net_pnl"] = pd.Series(net_pnls, index=df.index, dtype="object")
    out["gross_pnl"] = pd.Series(gross_pnls, index=df.index, dtype="object")
    out["charges"] = pd.Series(charges_list, index=df.index, dtype="object")
    out["entry_price"] = pd.Series(entry_prices, index=df.index, dtype="object")
    out["exit_price"] = pd.Series(exit_prices, index=df.index, dtype="object")
    out["profit_price"] = pd.Series(profit_prices, index=df.index, dtype="object")
    out["stop_price"] = pd.Series(stop_prices, index=df.index, dtype="object")
    out["entry_index"] = pd.Series(entry_indices, index=df.index, dtype="Int64")
    out["exit_index"] = pd.Series(exit_indices, index=df.index, dtype="Int64")
    out["label_end_index"] = out["exit_index"]
    out["entry_time"] = pd.Series(entry_times, index=df.index)
    out["exit_time"] = pd.Series(exit_times, index=df.index)
    out["label_end_time"] = out["exit_time"]
    out["bars_held"] = pd.Series(bars_held, index=df.index, dtype="Int64")
    out["mae_pct"] = pd.Series(mae_pcts, index=df.index, dtype="float64")
    out["mfe_pct"] = pd.Series(mfe_pcts, index=df.index, dtype="float64")

    out = out[list(LABEL_COLUMNS)]
    out.attrs["label_config"] = cfg.to_dict()
    return out
