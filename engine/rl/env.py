"""Shadow-only stop-management RL environment (SS-050).

The base strategy still owns direction (``{-1, 0, 1}``). The agent only manages
an open position: hold, tighten, trail, partial exit or full exit. The SS-056
stop distance is a hard floor: the shield rejects any action that would widen
the stop or breach the risk budget. This is an offline, no-order simulation.
"""

from __future__ import annotations

from dataclasses import dataclass, field
from decimal import ROUND_FLOOR, Decimal
from typing import Any, Sequence

import numpy as np
import numpy.typing as npt
import pandas as pd

from costs import (
    DEFAULT_COST_CONFIG,
    CostConfig,
    Segment,
    Side,
    charges_for,
    money,
)

ACTIONS: tuple[str, ...] = ("hold", "tighten", "trail", "partial_exit", "full_exit")


@dataclass(frozen=True, slots=True)
class RLEnvConfig:
    """Environment and safety-shield configuration."""

    initial_equity: Decimal = Decimal("100000.00")
    position_pct: Decimal = Decimal("0.25")
    max_loss_pct: Decimal = Decimal("0.05")
    tighten_pct: Decimal = Decimal("0.005")
    trail_pct: Decimal = Decimal("0.01")
    partial_fraction: Decimal = Decimal("0.5")
    drawdown_penalty: float = 0.5
    turnover_penalty: float = 0.001
    slippage_bps: float = 0.0
    max_bars: int = 20
    segment: Segment = Segment.EQUITY_INTRADAY
    cost_config: CostConfig = DEFAULT_COST_CONFIG
    seed: int = 7

    def __post_init__(self) -> None:
        if self.initial_equity <= 0:
            raise ValueError("initial_equity must be positive")
        if not (Decimal("0") < self.position_pct <= Decimal("1")):
            raise ValueError("position_pct must be in (0, 1]")
        if not (Decimal("0") < self.max_loss_pct < Decimal("1")):
            raise ValueError("max_loss_pct must be in (0, 1)")
        if self.max_bars < 1:
            raise ValueError("max_bars must be >= 1")
        if self.slippage_bps < 0.0:
            raise ValueError("slippage_bps must be >= 0")
        if not (Decimal("0") < self.partial_fraction < Decimal("1")):
            raise ValueError("partial_fraction must be in (0, 1)")


@dataclass
class _Position:
    qty: int
    entry_price: Decimal
    stop_price: Decimal
    entry_bar: int
    entry_charges: Decimal


@dataclass(frozen=True, slots=True)
class EpisodeData:
    """One purged fold: bars, base signals, model features and confidence."""

    bars: pd.DataFrame
    signals: Sequence[int]
    features: pd.DataFrame
    confidence: Sequence[float] | None = None
    stop_distance_pct: Decimal | None = None

    def __post_init__(self) -> None:
        if len(self.bars) != len(self.signals) or len(self.bars) != len(
            self.features
        ):
            raise ValueError("bars, signals and features must align")
        if self.confidence is not None and len(self.confidence) != len(self.bars):
            raise ValueError("confidence must align with bars")


@dataclass
class StopManagementEnv:
    """Gymnasium-style environment with deterministic reset/step semantics."""

    episode: EpisodeData
    config: RLEnvConfig = field(default_factory=RLEnvConfig)

    def __post_init__(self) -> None:
        self.observation_dim = min(8, self.episode.features.shape[1]) + 6
        self.reset()

    def reset(
        self, *, seed: int | None = None, episode: EpisodeData | None = None
    ) -> tuple[npt.NDArray[np.float32], dict[str, Any]]:
        if seed is not None:
            self._rng = np.random.default_rng(seed)
        else:
            self._rng = np.random.default_rng(self.config.seed)
        if episode is not None:
            self.episode = episode
        self.index = 0
        self.done = False
        self.cash = money(self.config.initial_equity)
        self.position: _Position | None = None
        self.peak_equity = self.config.initial_equity
        self.trades = 0
        self.stop_hits = 0
        self._returns: list[float] = []
        self._maybe_enter()
        return self._observation(), self._info()

    def _maybe_enter(self) -> None:
        if self.position is not None or self.index >= len(self.episode.bars):
            return
        if int(self.episode.signals[self.index]) != 1:
            return
        row = self.episode.bars.iloc[self.index]
        price = Decimal(str(row["open"])) * (
            Decimal("1") + Decimal(str(self.config.slippage_bps / 10_000.0))
        )
        if price <= 0:
            return
        budget = self.config.initial_equity * self.config.position_pct
        qty = int((budget / price).to_integral_value(rounding=ROUND_FLOOR))
        if qty < 1:
            return
        entry_charges = charges_for(
            Side.BUY,
            self.config.segment,
            price * Decimal(qty),
            self.config.cost_config,
        )
        total = price * Decimal(qty) + entry_charges.total()
        if total > self.cash:
            return
        self.cash = money(self.cash - total)
        distance = (
            self.episode.stop_distance_pct
            if self.episode.stop_distance_pct is not None
            else self.config.max_loss_pct
        )
        distance = min(
            max(distance, Decimal("0.0001")), self.config.max_loss_pct
        )
        self.position = _Position(
            qty=qty,
            entry_price=price,
            stop_price=price * (Decimal("1") - distance),
            entry_bar=self.index,
            entry_charges=entry_charges.total(),
        )

    def _equity(self) -> Decimal:
        if self.position is None:
            return money(self.cash)
        close = Decimal(str(self.episode.bars.iloc[self.index]["close"]))
        return money(self.cash + close * Decimal(self.position.qty))

    def _drawdown(self) -> float:
        equity = float(self._equity())
        peak = max(float(self.peak_equity), equity)
        self.peak_equity = money(Decimal(str(peak)))
        if peak <= 0.0:
            return 0.0
        return (peak - equity) / peak

    def _confidence(self, index: int) -> float:
        if self.episode.confidence is None:
            return 1.0
        return float(self.episode.confidence[index])

    def _observation(self) -> npt.NDArray[np.float32]:
        row = self.episode.features.iloc[self.index]
        features = np.asarray(
            row.to_numpy(dtype=np.float64)[: min(8, len(row))],
            dtype=np.float32,
        )
        drawdown = self._drawdown()
        time_fraction = self.index / max(1, len(self.episode.bars) - 1)
        if self.position is None:
            position_flag = 0.0
            qty_fraction = 0.0
            stop_distance = 0.0
        else:
            position_flag = 1.0
            qty_fraction = self.position.qty / max(
                1, int(self.config.position_pct * 1000)
            )
            close = Decimal(str(self.episode.bars.iloc[self.index]["close"]))
            stop_distance = float(
                (close - self.position.stop_price) / close
            )
        return np.concatenate(
            [
                features,
                np.asarray(
                    [
                        position_flag,
                        qty_fraction,
                        stop_distance,
                        drawdown,
                        time_fraction,
                    ],
                    dtype=np.float32,
                ),
                np.asarray([self._confidence(self.index)], dtype=np.float32),
            ]
        )[: self.observation_dim].astype(np.float32)

    def action_masks(self) -> npt.NDArray[np.bool_]:
        mask = np.zeros(len(ACTIONS), dtype=np.bool_)
        mask[0] = True
        if self.position is not None:
            mask[1] = True
            mask[2] = True
            mask[3] = self.position.qty >= 2
            mask[4] = True
        return mask

    def _shielded_action(self, action: int) -> int:
        if action < 0 or action >= len(ACTIONS):
            return 0
        mask = self.action_masks()
        return action if bool(mask[action]) else 0

    def _close(self, qty: int, price: Decimal) -> Decimal:
        position = self.position
        if position is None or qty < 1:
            return Decimal("0")
        qty = min(qty, position.qty)
        price = price * (
            Decimal("1") - Decimal(str(self.config.slippage_bps / 10_000.0))
        )
        charges = charges_for(
            Side.SELL,
            self.config.segment,
            price * Decimal(qty),
            self.config.cost_config,
        )
        proceeds = price * Decimal(qty) - charges.total()
        self.cash = money(self.cash + proceeds)
        position.qty -= qty
        if position.qty == 0:
            self.position = None
        self.trades += 1
        return charges.total()

    def step(
        self, action: int
    ) -> tuple[
        npt.NDArray[np.float32], float, bool, bool, dict[str, Any]
    ]:
        if self.done:
            return self._observation(), 0.0, True, False, self._info()
        action = self._shielded_action(int(action))
        before = self._equity()
        turnover = Decimal("0")

        row = self.episode.bars.iloc[self.index]
        close = Decimal(str(row["close"]))
        low = Decimal(str(row["low"]))
        position = self.position
        if position is not None:
            if low <= position.stop_price:
                exit_price = min(
                    close, position.stop_price
                )
                turnover += self._close(position.qty, exit_price)
                self.stop_hits += 1
                self.done = True
            elif action == 1:
                new_stop = max(
                    position.stop_price,
                    close * (Decimal("1") - self.config.tighten_pct),
                )
                position.stop_price = min(new_stop, close)
            elif action == 2:
                new_stop = max(
                    position.stop_price,
                    close * (Decimal("1") - self.config.trail_pct),
                )
                position.stop_price = min(new_stop, close)
            elif action == 3:
                qty = int(
                    (
                        Decimal(position.qty) * self.config.partial_fraction
                    ).to_integral_value(rounding=ROUND_FLOOR)
                )
                qty = max(1, min(qty, position.qty - 1))
                turnover += self._close(qty, close)
            elif action == 4:
                turnover += self._close(position.qty, close)
                self.done = True

        self.index += 1
        if self.index >= len(self.episode.bars):
            if self.position is not None:
                final = Decimal(str(self.episode.bars.iloc[-1]["close"]))
                turnover += self._close(self.position.qty, final)
            self.done = True
            self.index = len(self.episode.bars) - 1
        elif not self.done:
            self._maybe_enter()
            position = self.position
            if position is not None and self.index - position.entry_bar >= (
                self.config.max_bars
            ):
                self._close(
                    position.qty,
                    Decimal(str(self.episode.bars.iloc[self.index]["close"])),
                )
                self.done = True

        after = self._equity()
        pnl = float(after - before)
        drawdown = self._drawdown()
        reward = (
            pnl
            - self.config.drawdown_penalty * drawdown
            - self.config.turnover_penalty * float(turnover)
        )
        self._returns.append(pnl)
        terminated = self.done
        return self._observation(), float(reward), terminated, False, self._info()

    def _info(self) -> dict[str, Any]:
        return {
            "index": self.index,
            "equity": float(self._equity()),
            "cash": float(self.cash),
            "position_qty": 0 if self.position is None else self.position.qty,
            "stop_price": (
                None if self.position is None else float(self.position.stop_price)
            ),
            "drawdown": self._drawdown(),
            "trades": self.trades,
            "stop_hits": self.stop_hits,
        }

    def returns(self) -> list[float]:
        return list(self._returns)
