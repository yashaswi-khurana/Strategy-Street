"""Composite strategies built from saved strategy versions in the visual builder.

A composite wraps N component strategies. Each bar, every component emits a
signal in ``{-1, 0, 1}`` (SELL, HOLD, BUY) and the composite looks up the full
tuple in an explicit rule table.
"""

from __future__ import annotations

import json
import math
import re
from collections.abc import Mapping, Sequence
from dataclasses import dataclass, field
from itertools import product
from typing import Any

import numpy as np
import pandas as pd

from .base_strategy import BaseStrategy, Signal, StrategyContractError
from .validator import validate_output_frame

# The builder caps a single combiner at 3 inputs; chaining saved composites covers more.
MAX_COMPOSITE_COMPONENTS = 3
_MAX_COMPONENT_PARAMS = 32
_VALID_STATES = (-1, 0, 1)
_SLUG_RE = re.compile(r"[^a-z0-9]+")


@dataclass(frozen=True, slots=True)
class CompositeComponent:
    """Reference to a saved strategy version used as one combiner input."""

    version_id: str
    name: str = ""
    params: Mapping[str, Any] = field(default_factory=dict)


@dataclass(frozen=True, slots=True)
class CompositeSpec:
    """Validated composite strategy definition stored in strategy parameters."""

    components: tuple[CompositeComponent, ...]
    rules: dict[tuple[int, ...], int]


def _as_int(value: Any, *, field: str) -> int:
    if isinstance(value, bool) or not isinstance(value, (int, float)):
        raise StrategyContractError(
            f"composite rule {field} must be an integer in {-1, 0, 1}"
        )
    as_int = int(value)
    if as_int != value or as_int not in _VALID_STATES:
        raise StrategyContractError(
            f"composite rule {field} must be an integer in {-1, 0, 1}"
        )
    return as_int


def _validate_rule_table(
    component_count: int, rules: Mapping[tuple[int, ...], int]
) -> dict[tuple[int, ...], int]:
    if component_count < 1:
        raise StrategyContractError("composite strategy needs at least one component")
    if component_count > MAX_COMPOSITE_COMPONENTS:
        raise StrategyContractError(
            f"composite strategy supports at most {MAX_COMPOSITE_COMPONENTS} components"
        )
    validated: dict[tuple[int, ...], int] = {}
    for raw_key, raw_output in rules.items():
        key = tuple(_as_int(v, field="input") for v in raw_key)
        if len(key) != component_count:
            raise StrategyContractError(
                f"composite rule input {list(key)} must have {component_count} values"
            )
        if key in validated:
            raise StrategyContractError(
                f"duplicate composite rule for inputs {list(key)}"
            )
        validated[key] = _as_int(raw_output, field="output")
    expected = set(product(_VALID_STATES, repeat=component_count))
    missing = sorted(expected - set(validated))
    if missing:
        raise StrategyContractError(
            f"composite rule table is missing permutations: {missing[:3]}"
        )
    return validated


def _parse_component_params(raw: Any, idx: int) -> dict[str, Any]:
    if raw is None:
        return {}
    if not isinstance(raw, Mapping):
        raise StrategyContractError(
            f"composite component {idx} params must be an object"
        )
    if len(raw) > _MAX_COMPONENT_PARAMS:
        raise StrategyContractError(
            f"composite component {idx} params must have at most "
            f"{_MAX_COMPONENT_PARAMS} keys"
        )
    params: dict[str, Any] = {}
    for key, value in raw.items():
        if not isinstance(key, str) or not key.strip():
            raise StrategyContractError(
                f"composite component {idx} params keys must be non-empty"
            )
        if isinstance(value, bool):
            pass
        elif isinstance(value, (int, float)):
            if isinstance(value, float) and not math.isfinite(value):
                raise StrategyContractError(
                    f"composite component {idx} params values must be finite"
                )
        elif isinstance(value, str):
            pass
        else:
            raise StrategyContractError(
                f"composite component {idx} params values must be number, "
                "string, or boolean"
            )
        params[key] = value
    return params


def parse_composite_spec(raw: str | Mapping[str, Any]) -> CompositeSpec:
    """Parse and validate a composite spec from JSON text or a mapping."""
    if isinstance(raw, str):
        try:
            payload = json.loads(raw)
        except json.JSONDecodeError as exc:
            raise StrategyContractError(
                f"composite_spec is not valid JSON: {exc}"
            ) from exc
    else:
        payload = raw
    if not isinstance(payload, Mapping):
        raise StrategyContractError("composite_spec must be a JSON object")

    raw_components = payload.get("components")
    if not isinstance(raw_components, Sequence) or isinstance(
        raw_components, (str, bytes)
    ):
        raise StrategyContractError("composite_spec.components must be a list")
    if not raw_components:
        raise StrategyContractError(
            "composite_spec must contain at least one component"
        )
    components: list[CompositeComponent] = []
    for idx, item in enumerate(raw_components):
        if not isinstance(item, Mapping):
            raise StrategyContractError(f"composite component {idx} must be an object")
        version_id = item.get("version_id")
        if not isinstance(version_id, str) or not version_id.strip():
            raise StrategyContractError(
                f"composite component {idx} requires a non-empty version_id"
            )
        name = item.get("name")
        components.append(
            CompositeComponent(
                version_id=version_id.strip(),
                name=name.strip() if isinstance(name, str) else "",
                params=_parse_component_params(item.get("params"), idx),
            )
        )

    raw_rules = payload.get("rules")
    if not isinstance(raw_rules, Sequence) or isinstance(raw_rules, (str, bytes)):
        raise StrategyContractError("composite_spec.rules must be a list")
    rules: dict[tuple[int, ...], int] = {}
    for idx, item in enumerate(raw_rules):
        if not isinstance(item, Mapping):
            raise StrategyContractError(f"composite rule {idx} must be an object")
        raw_inputs = item.get("inputs")
        if not isinstance(raw_inputs, Sequence) or isinstance(raw_inputs, (str, bytes)):
            raise StrategyContractError(f"composite rule {idx} inputs must be a list")
        key = tuple(_as_int(v, field="input") for v in raw_inputs)
        if key in rules:
            raise StrategyContractError(
                f"duplicate composite rule for inputs {list(key)}"
            )
        rules[key] = _as_int(item.get("output"), field="output")
    validated = _validate_rule_table(len(components), rules)
    return CompositeSpec(components=tuple(components), rules=validated)


def _slug(name: str, index: int) -> str:
    slug = _SLUG_RE.sub("_", name.strip().lower()).strip("_")
    return slug or f"strategy_{index}"


class CompositeStrategy(BaseStrategy):
    """Combines component strategy signals through an explicit rule table."""

    params: dict[str, Any] = {}
    plot_overlays: list[str] = []
    plot_subcharts: list[str] = []

    def __init__(
        self,
        components: Sequence[tuple[str, BaseStrategy]],
        rules: Mapping[tuple[int, ...], int],
    ) -> None:
        self._components = list(components)
        self._rules = _validate_rule_table(len(self._components), rules)
        self.params = {}
        self._prefixes: list[str] = []
        used: set[str] = set()
        for idx, (name, _component) in enumerate(self._components):
            base = _slug(name, idx + 1)
            slug = base
            suffix = 2
            while slug in used:
                slug = f"{base}_{suffix}"
                suffix += 1
            used.add(slug)
            self._prefixes.append(f"{slug}__")
        # Components may declare overlays inside generate_signals, so populate
        # the merged lists dynamically when signals are computed.
        self.plot_overlays = []
        self.plot_subcharts = []

    @property
    def warmup_bars(self) -> int:
        return max(
            (int(component.warmup_bars) for _, component in self._components),
            default=0,
        )

    def on_bar(self, current_bar: pd.Series, history: pd.DataFrame) -> Signal:
        states = tuple(
            int(component.on_bar(current_bar, history))
            for _, component in self._components
        )
        try:
            return Signal(self._rules[states])
        except KeyError as exc:
            raise StrategyContractError(
                f"composite rule table has no entry for inputs {list(states)}"
            ) from exc

    def generate_signals(self, df: pd.DataFrame) -> pd.DataFrame:
        out = df.copy(deep=True)
        columns: list[np.ndarray[Any, np.dtype[np.int64]]] = []
        overlays: list[str] = []
        subcharts: list[str] = []
        for idx, ((_, component), prefix) in enumerate(
            zip(self._components, self._prefixes)
        ):
            comp_out = component.generate_signals(df.copy(deep=True))
            validate_output_frame(
                input_df=df,
                output_df=comp_out,
                plot_overlays=component.plot_overlays,
                plot_subcharts=component.plot_subcharts,
            )
            signal = comp_out["signal"].to_numpy(dtype=np.int64)
            columns.append(signal)
            out[f"component_{idx + 1}_signal"] = signal
            for names, target in (
                (component.plot_overlays, overlays),
                (component.plot_subcharts, subcharts),
            ):
                for col in names:
                    if col == "signal" or col not in comp_out.columns:
                        continue
                    merged = prefix + col
                    out[merged] = comp_out[col].to_numpy()
                    if merged not in target:
                        target.append(merged)
        self.plot_overlays = overlays
        self.plot_subcharts = subcharts

        if len(df) == 0:
            out["signal"] = np.array([], dtype=np.int64)
            return out
        stacked = np.stack(columns, axis=1)
        combined = np.array(
            [self._rules[tuple(int(v) for v in row)] for row in stacked.tolist()],
            dtype=np.int64,
        )
        out["signal"] = combined
        return out


__all__ = [
    "MAX_COMPOSITE_COMPONENTS",
    "CompositeComponent",
    "CompositeSpec",
    "CompositeStrategy",
    "parse_composite_spec",
]
