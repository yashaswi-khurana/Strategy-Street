"""Full buy/sell/size/stop RL environment (deterministic + probabilistic + RL).

This is the SS-050 extension requested for a policy that chooses direction, size
and stop management. The deterministic safety shield is not learned: it masks
invalid actions, caps exposure/cash/max loss, and never widens a stop. Training
is offline; a policy is promoted only after purged OOS evaluation beats the
deterministic + probabilistic baseline.

Action encoding: ``direction × size_bucket × stop_mode``
- direction: hold / buy / sell
- size: 25% / 50% / 100% of the remaining risk budget
- stop: none / tighten / trail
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
    apply_participation_cap,
    charges_for,
    fill_price,
    fixed_ticks,
    money,
)

DIRECTIONS: tuple[str, ...] = ("hold", "buy", "sell")
SIZE_BUCKETS: tuple[Decimal, ...] = (
    Decimal("0.25"),
    Decimal("0.50"),
    Decimal("1.00"),
)
STOP_MODES: tuple[str, ...] = ("none", "tighten", "trail")
ACTION_COUNT = len(DIRECTIONS) * len(SIZE_BUCKETS) * len(STOP_MODES)


def encode_action(direction: int, size: int, stop: int) -> int:
    return direction * len(SIZE_BUCKETS) * len(STOP_MODES) + size * len(
        STOP_MODES
    ) + stop


def decode_action(action: int) -> tuple[str, Decimal, str]:
    if action < 0 or action >= ACTION_COUNT:
        return "hold", Decimal("0"), "none"
    direction = action // (len(SIZE_BUCKETS) * len(STOP_MODES))
    remainder = action % (len(SIZE_BUCKETS) * len(STOP_MODES))
    size = remainder // len(STOP_MODES)
    stop = remainder % len(STOP_MODES)
    return DIRECTIONS[direction], SIZE_BUCKETS[size], STOP_MODES[stop]


def action_index(direction: str, size: Decimal, stop: str) -> int:
    return encode_action(
        DIRECTIONS.index(direction),
        SIZE_BUCKETS.index(size),
        STOP_MODES.index(stop),
    )


@dataclass(frozen=True, slots=True)
class DecisionEnvConfig:
    """Capital, risk and stop configuration for the full decision env."""

    initial_equity: Decimal = Decimal("100000.00")
    max_position_pct: Decimal = Decimal("1.0")
    max_loss_pct: Decimal = Decimal("0.05")
    tighten_pct: Decimal = Decimal("0.005")
    trail_pct: Decimal = Decimal("0.01")
    max_bars: int = 60
    drawdown_penalty: float = 0.5
    turnover_penalty: float = 0.001
    slippage_bps: float = 0.0
    participation_cap_pct: Decimal = Decimal("0.10")
    segment: Segment = Segment.EQUITY_INTRADAY
    cost_config: CostConfig = DEFAULT_COST_CONFIG
    tick_size: Decimal = Decimal("0.05")
    slippage_model: Any = field(default_factory=lambda: fixed_ticks(0))
    seed: int = 7

    def __post_init__(self) -> None:
        if self.initial_equity <= 0:
            raise ValueError("initial_equity must be positive")
        if not (Decimal("0") < self.max_position_pct <= Decimal("1")):
            raise ValueError("max_position_pct must be in (0, 1]")
        if not (Decimal("0") < self.max_loss_pct < Decimal("1")):
            raise ValueError("max_loss_pct must be in (0, 1)")
        if self.max_bars < 1:
            raise ValueError("max_bars must be >= 1")
        if self.slippage_bps < 0:
            raise ValueError("slippage_bps must be >= 0")


@dataclass(frozen=True, slots=True)
class DecisionEpisodeData:
    """One purged fold with bars, features, confidence and a baseline signal."""

    bars: pd.DataFrame
    features: pd.DataFrame
    signals: Sequence[int]
    confidence: Sequence[float] | None = None
    stop_distance_pct: Decimal | None = None

    def __post_init__(self) -> None:
        if not (
            len(self.bars) == len(self.features) == len(self.signals)
        ):
            raise ValueError("bars, features and signals must align")
        if self.confidence is not None and len(self.confidence) != len(self.bars):
            raise ValueError("confidence must align with bars")
        unique = {int(value) for value in self.signals}
        if not unique.issubset({-1, 0, 1}):
            raise ValueError("baseline signals must be in {-1, 0, 1}")


@dataclass
class _Position:
    qty: int
    entry_price: Decimal
    stop_price: Decimal
    entry_bar: int
    entry_charges: Decimal


@dataclass
class DecisionEnv:
    """Deterministic Gymnasium-style environment for direction+size+stop."""

    episode: DecisionEpisodeData
    config: DecisionEnvConfig = field(default_factory=DecisionEnvConfig)

    def __post_init__(self) -> None:
        self.observation_dim = min(8, self.episode.features.shape[1]) + 7
        self.reset()

    def reset(
        self, *, seed: int | None = None, episode: DecisionEpisodeData | None = None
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
        return self._observation(), self._info()

    def current_signal(self) -> int:
        return int(self.episode.signals[self.index])

    def _price(self) -> Decimal:
        return Decimal(str(self.episode.bars.iloc[self.index]["close"]))

    def _equity(self) -> Decimal:
        if self.position is None:
            return money(self.cash)
        return money(self.cash + self._price() * Decimal(self.position.qty))

    def _drawdown(self) -> float:
        equity = float(self._equity())
        peak = max(float(self.peak_equity), equity)
        self.peak_equity = money(Decimal(str(peak)))
        if peak <= 0:
            return 0.0
        return (peak - equity) / peak

    def _confidence(self) -> float:
        if self.episode.confidence is None:
            return 1.0
        return float(self.episode.confidence[self.index])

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
            price = self._price()
            notional = price * Decimal(self.position.qty)
            max_notional = self.config.initial_equity * self.config.max_position_pct
            qty_fraction = float(notional / max_notional) if max_notional > 0 else 0.0
            stop_distance = float(
                (price - self.position.stop_price) / price
            ) if price > 0 else 0.0
        cash_fraction = float(self.cash / self.config.initial_equity)
        return np.concatenate(
            [
                features,
                np.asarray(
                    [
                        position_flag,
                        qty_fraction,
                        stop_distance,
                        cash_fraction,
                        drawdown,
                        time_fraction,
                        self._confidence(),
                    ],
                    dtype=np.float32,
                ),
            ]
        )[: self.observation_dim].astype(np.float32)

    def action_masks(self) -> npt.NDArray[np.bool_]:
        mask = np.zeros(ACTION_COUNT, dtype=np.bool_)
        # HOLD always valid; stop modes valid only with an open position.
        for size_index in range(len(SIZE_BUCKETS)):
            mask[encode_action(0, size_index, 0)] = True
            if self.position is not None:
                mask[encode_action(0, size_index, 1)] = True
                mask[encode_action(0, size_index, 2)] = True
        max_notional = self.config.initial_equity * self.config.max_position_pct
        can_buy = self.cash > 0
        if self.position is not None:
            price = self._price()
            current = price * Decimal(self.position.qty)
            can_buy = self.cash > 0 and current < max_notional
        for size_index in range(len(SIZE_BUCKETS)):
            if can_buy:
                mask[encode_action(1, size_index, 0)] = True
        if self.position is not None:
            for size_index in range(len(SIZE_BUCKETS)):
                mask[encode_action(2, size_index, 0)] = True
        return mask

    def _apply_stop_action(self, stop_mode: str, price: Decimal) -> None:
        if self.position is None or stop_mode == "none":
            return
        pct = (
            self.config.tighten_pct
            if stop_mode == "tighten"
            else self.config.trail_pct
        )
        candidate = price * (Decimal("1") - pct)
        # Never widen: the stop can only move up (long-only env).
        self.position.stop_price = max(self.position.stop_price, candidate)
        self.position.stop_price = min(self.position.stop_price, price)

    def _close(self, qty: int, price: Decimal) -> Decimal:
        position = self.position
        if position is None or qty < 1:
            return Decimal("0")
        qty = min(qty, position.qty)
        fill = fill_price(
            Side.SELL, price, self.config.tick_size, self.config.slippage_model
        )
        charges = charges_for(
            Side.SELL,
            self.config.segment,
            fill * Decimal(qty),
            self.config.cost_config,
        )
        self.cash = money(self.cash + fill * Decimal(qty) - charges.total())
        position.qty -= qty
        self.trades += 1
        if position.qty == 0:
            self.position = None
        return charges.total()

    def _buy(self, size: Decimal, price: Decimal, index: int) -> Decimal:
        max_notional = self.config.initial_equity * self.config.max_position_pct
        equity = self._equity()
        budget = min(equity * size, max_notional)
        if self.position is not None:
            budget = min(
                budget,
                max_notional - price * Decimal(self.position.qty),
            )
        budget = min(budget, self.cash)
        if budget <= 0 or price <= 0:
            return Decimal("0")
        fill = fill_price(
            Side.BUY, price, self.config.tick_size, self.config.slippage_model
        )
        qty = int((budget / fill).to_integral_value(rounding=ROUND_FLOOR))
        qty = apply_participation_cap(
            qty,
            int(self.episode.bars.iloc[self.index]["volume"]),
            self.config.participation_cap_pct,
        )
        if qty < 1:
            return Decimal("0")
        while qty > 0:
            notional = fill * Decimal(qty)
            charges = charges_for(
                Side.BUY, self.config.segment, notional, self.config.cost_config
            )
            if notional + charges.total() <= self.cash:
                break
            qty -= 1
        if qty < 1:
            return Decimal("0")
        notional = fill * Decimal(qty)
        charges = charges_for(
            Side.BUY, self.config.segment, notional, self.config.cost_config
        )
        self.cash = money(self.cash - notional - charges.total())
        if self.position is None:
            distance = self.episode.stop_distance_pct or self.config.max_loss_pct
            distance = min(max(distance, Decimal("0.0001")), self.config.max_loss_pct)
            self.position = _Position(
                qty=qty,
                entry_price=fill,
                stop_price=fill * (Decimal("1") - distance),
                entry_bar=index,
                entry_charges=charges.total(),
            )
        else:
            position = self.position
            total_qty = position.qty + qty
            position.entry_price = money(
                (
                    position.entry_price * Decimal(position.qty) + notional
                )
                / Decimal(total_qty)
            )
            position.qty = total_qty
            position.entry_charges = money(
                position.entry_charges + charges.total()
            )
        return charges.total()

    def step(
        self, action: int
    ) -> tuple[npt.NDArray[np.float32], float, bool, bool, dict[str, Any]]:
        if self.done:
            return self._observation(), 0.0, True, False, self._info()
        before = self._equity()
        price = self._price()
        low = Decimal(str(self.episode.bars.iloc[self.index]["low"]))
        turnover = Decimal("0")

        # Intrabar hard stop before discretionary action.
        if self.position is not None and low <= self.position.stop_price:
            reference = min(price, self.position.stop_price)
            turnover += self._close(self.position.qty, reference)
            self.stop_hits += 1

        direction, size, stop_mode = decode_action(int(action))
        if direction == "buy":
            turnover += self._buy(size, price, self.index)
        elif direction == "sell" and self.position is not None:
            qty = int(
                (Decimal(self.position.qty) * size).to_integral_value(
                    rounding=ROUND_FLOOR
                )
            )
            qty = max(1, min(qty, self.position.qty))
            turnover += self._close(qty, price)
        if stop_mode != "none":
            self._apply_stop_action(stop_mode, price)

        if self.position is not None and self.index - self.position.entry_bar >= (
            self.config.max_bars
        ):
            turnover += self._close(self.position.qty, price)

        self.index += 1
        if self.index >= len(self.episode.bars):
            if self.position is not None:
                final = Decimal(str(self.episode.bars.iloc[-1]["close"]))
                turnover += self._close(self.position.qty, final)
            self.done = True
            self.index = len(self.episode.bars) - 1

        after = self._equity()
        reward = (
            float(after - before)
            - self.config.drawdown_penalty * self._drawdown()
            - self.config.turnover_penalty * float(turnover)
        )
        self._returns.append(float(after - before))
        return self._observation(), float(reward), self.done, False, self._info()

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
            "signal": self.current_signal(),
        }

    def returns(self) -> list[float]:
        return list(self._returns)


class HoldPolicy:
    """No-trade baseline; the RL policy must beat this and trade enough."""

    def act(
        self,
        observation: npt.NDArray[np.float32],
        mask: npt.NDArray[np.bool_],
        *,
        signal: int = 0,
        explore: bool = False,
    ) -> int:
        _ = (observation, signal, explore)
        action = action_index("hold", Decimal("0.25"), "none")
        return action if bool(mask[action]) else 0


class DeterministicPolicy:
    """Baseline: deterministic buy/sell signal + full size + SS-056 stop."""

    def act(
        self,
        observation: npt.NDArray[np.float32],
        mask: npt.NDArray[np.bool_],
        *,
        signal: int,
    ) -> int:
        _ = observation
        if signal == 1:
            action = action_index("buy", Decimal("1.00"), "none")
        elif signal == -1:
            action = action_index("sell", Decimal("1.00"), "none")
        else:
            action = action_index("hold", Decimal("0.25"), "none")
        return action if bool(mask[action]) else 0
