"""Tests for visual-builder composite strategies (rule-table combination)."""

from __future__ import annotations

import json
import threading
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from itertools import product
from pathlib import Path
from typing import Any

import pandas as pd
import pytest

from backtest.engines import run_engine
from backtest.types import BacktestConfig
from sdk import BaseStrategy, CompositeStrategy, Signal, execute_strategy
from sdk.composite import parse_composite_spec
from worker.executor import build_api_strategy_loader

FIXTURE_PATH = Path(__file__).parent / "fixtures" / "ohlcv.csv"


@pytest.fixture()
def ohlcv_df() -> pd.DataFrame:
    df = pd.read_csv(FIXTURE_PATH).head(4)
    df["bucket_time"] = pd.to_datetime(df["bucket_time"])
    return df


class _SequenceStrategy(BaseStrategy):
    def __init__(self, signals: list[int]) -> None:
        super().__init__()
        self._signals = signals

    def generate_signals(self, df: pd.DataFrame) -> pd.DataFrame:
        df["signal"] = pd.Series(self._signals, index=df.index, dtype="int64")
        return df


def _and_rules(n: int) -> dict[tuple[int, ...], int]:
    rules: dict[tuple[int, ...], int] = {}
    for combo in product((-1, 0, 1), repeat=n):
        if all(v == 1 for v in combo):
            rules[combo] = 1
        elif all(v == -1 for v in combo):
            rules[combo] = -1
        else:
            rules[combo] = 0
    return rules


def test_composite_combines_component_signals_with_rule_table(
    ohlcv_df: pd.DataFrame,
) -> None:
    a = _SequenceStrategy([1, 1, 0, -1])
    b = _SequenceStrategy([1, 0, 0, -1])
    composite = CompositeStrategy(
        components=[("Alpha", a), ("Beta", b)], rules=_and_rules(2)
    )

    out = execute_strategy(composite, ohlcv_df)

    assert out["signal"].tolist() == [1, 0, 0, -1]
    assert out["close"].tolist() == ohlcv_df["close"].tolist()


def test_composite_prefixes_component_indicator_columns() -> None:
    class _WithOverlay(BaseStrategy):
        plot_overlays = ["ema_fast"]

        def generate_signals(self, df: pd.DataFrame) -> pd.DataFrame:
            df["ema_fast"] = 1.5
            df["signal"] = pd.Series(0, index=df.index, dtype="int64")
            return df

    df = pd.read_csv(FIXTURE_PATH).head(2)
    df["bucket_time"] = pd.to_datetime(df["bucket_time"])
    composite = CompositeStrategy(
        components=[("EMA Cross", _WithOverlay()), ("Other", _WithOverlay())],
        rules=_and_rules(2),
    )

    out = execute_strategy(composite, df)

    assert composite.plot_overlays == [
        "ema_cross__ema_fast",
        "other__ema_fast",
    ]
    assert out["ema_cross__ema_fast"].tolist() == [1.5, 1.5]


def test_composite_rejects_incomplete_rule_table() -> None:
    with pytest.raises(ValueError, match="missing"):
        CompositeStrategy(
            components=[
                ("A", _SequenceStrategy([0])),
                ("B", _SequenceStrategy([0])),
            ],
            rules={(1, 1): 1},
        )


def test_parse_composite_spec_round_trips_json() -> None:
    raw = json.dumps(
        {
            "version": 1,
            "components": [
                {
                    "version_id": "v-a",
                    "name": "Alpha",
                    "params": {"ema_fast": 9, "use_filter": True, "mode": "trend"},
                },
                {"version_id": "v-b", "name": "Beta"},
            ],
            "rules": [
                {"inputs": list(k), "output": v} for k, v in _and_rules(2).items()
            ],
        }
    )
    spec = parse_composite_spec(raw)
    assert [c.version_id for c in spec.components] == ["v-a", "v-b"]
    assert dict(spec.components[0].params) == {
        "ema_fast": 9,
        "use_filter": True,
        "mode": "trend",
    }
    assert dict(spec.components[1].params) == {}
    assert spec.rules[(1, 1)] == 1
    assert spec.rules[(-1, -1)] == -1


@pytest.mark.parametrize(
    "payload, match",
    [
        ({"components": [], "rules": []}, "component"),
        (
            {
                "components": [{"version_id": ""}],
                "rules": [{"inputs": [1], "output": 1}],
            },
            "version_id",
        ),
        (
            {
                "components": [{"version_id": "v"}],
                "rules": [
                    {"inputs": [-1], "output": 0},
                    {"inputs": [0], "output": 0},
                    {"inputs": [1], "output": 3},
                ],
            },
            "output",
        ),
        (
            {
                "components": [{"version_id": "v"}],
                "rules": [{"inputs": [1], "output": 1}],
            },
            "missing",
        ),
        (
            {
                "components": [{"version_id": "v", "params": []}],
                "rules": [{"inputs": [list(k) for k in _and_rules(1)][0], "output": 1}],
            },
            "params",
        ),
        (
            {
                "components": [{"version_id": "v", "params": {"bad": [1]}}],
                "rules": [{"inputs": [-1], "output": 0}]
                + [
                    {"inputs": [key], "output": value}
                    for key, value in _and_rules(1).items()
                    if key != (-1,)
                ],
            },
            "params",
        ),
    ],
)
def test_parse_composite_spec_rejects_invalid(
    payload: dict[str, Any], match: str
) -> None:
    with pytest.raises(ValueError, match=match):
        parse_composite_spec(payload)


def test_api_strategy_loader_builds_saved_composite() -> None:
    component_a = _component_code("1")
    component_b = _component_code("-1")
    versions: dict[str, dict[str, Any]] = {
        "ver-a": {
            "id": "ver-a",
            "python_code": component_a,
            "parameters": {},
        },
        "ver-b": {
            "id": "ver-b",
            "python_code": component_b,
            "parameters": {},
        },
        "ver-composite": {
            "id": "ver-composite",
            "python_code": "# composite placeholder",
            "parameters": {
                "composite_spec": json.dumps(
                    {
                        "version": 1,
                        "components": [
                            {"version_id": "ver-a", "name": "Always Buy"},
                            {"version_id": "ver-b", "name": "Always Sell"},
                        ],
                        "rules": [
                            {"inputs": list(k), "output": v}
                            for k, v in _and_rules(2).items()
                        ],
                    }
                )
            },
        },
    }

    class _Handler(BaseHTTPRequestHandler):
        def do_GET(self) -> None:  # noqa: N802 - stdlib handler API
            vid = self.path.rsplit("/", 1)[-1]
            body = json.dumps(versions[vid]).encode("utf-8")
            self.send_response(200)
            self.send_header("Content-Type", "application/json")
            self.send_header("Content-Length", str(len(body)))
            self.end_headers()
            self.wfile.write(body)

        def log_message(self, format: str, *args: Any) -> None:  # noqa: A002
            return

    server = ThreadingHTTPServer(("127.0.0.1", 0), _Handler)
    thread = threading.Thread(target=server.serve_forever, daemon=True)
    thread.start()
    try:
        base = f"http://127.0.0.1:{server.server_address[1]}"
        loader = build_api_strategy_loader(base, timeout_sec=5.0)
        strategy = loader({"strategy_version_id": "ver-composite"})
    finally:
        server.shutdown()
        server.server_close()
        thread.join(timeout=5)

    df = pd.read_csv(FIXTURE_PATH).head(2)
    df["bucket_time"] = pd.to_datetime(df["bucket_time"])
    out = execute_strategy(strategy, df)
    assert out["signal"].tolist() == [0, 0]


def test_api_strategy_loader_applies_per_component_params() -> None:
    versions: dict[str, dict[str, Any]] = {
        "ver-a": {
            "id": "ver-a",
            "python_code": _invertible_component_code(),
            "parameters": {"invert": False},
        },
        "ver-b": {
            "id": "ver-b",
            "python_code": _invertible_component_code(),
            "parameters": {"invert": False},
        },
        "ver-composite": {
            "id": "ver-composite",
            "python_code": "# composite placeholder",
            "parameters": {
                "composite_spec": json.dumps(
                    {
                        "version": 1,
                        "components": [
                            {
                                "version_id": "ver-a",
                                "name": "Alpha",
                                "params": {"invert": True},
                            },
                            {
                                "version_id": "ver-b",
                                "name": "Beta",
                                "params": {"invert": False},
                            },
                        ],
                        "rules": [
                            {"inputs": list(k), "output": v}
                            for k, v in _and_rules(2).items()
                        ],
                    }
                )
            },
        },
    }

    class _Handler(BaseHTTPRequestHandler):
        def do_GET(self) -> None:  # noqa: N802 - stdlib handler API
            vid = self.path.rsplit("/", 1)[-1]
            body = json.dumps(versions[vid]).encode("utf-8")
            self.send_response(200)
            self.send_header("Content-Type", "application/json")
            self.send_header("Content-Length", str(len(body)))
            self.end_headers()
            self.wfile.write(body)

        def log_message(self, format: str, *args: Any) -> None:  # noqa: A002
            return

    server = ThreadingHTTPServer(("127.0.0.1", 0), _Handler)
    thread = threading.Thread(target=server.serve_forever, daemon=True)
    thread.start()
    try:
        base = f"http://127.0.0.1:{server.server_address[1]}"
        loader = build_api_strategy_loader(base, timeout_sec=5.0)
        strategy = loader({"strategy_version_id": "ver-composite"})
    finally:
        server.shutdown()
        server.server_close()
        thread.join(timeout=5)

    df = pd.read_csv(FIXTURE_PATH).head(2)
    df["bucket_time"] = pd.to_datetime(df["bucket_time"])
    out = execute_strategy(strategy, df)
    # Alpha's component-only override flips it to SELL, so AND returns HOLD.
    assert out["signal"].tolist() == [0, 0]


def _invertible_component_code() -> str:
    return """
from sdk.base_strategy import BaseStrategy
import pandas as pd


class Component(BaseStrategy):
    params = {"invert": False}

    def generate_signals(self, df: pd.DataFrame) -> pd.DataFrame:
        sig = -1 if bool(self.params["invert"]) else 1
        df["signal"] = pd.Series(sig, index=df.index, dtype="int64")
        return df
"""


def _component_code(signal: str) -> str:
    return f"""
from sdk.base_strategy import BaseStrategy
import pandas as pd


class Component(BaseStrategy):
    params = {{}}

    def generate_signals(self, df: pd.DataFrame) -> pd.DataFrame:
        df["signal"] = pd.Series({signal}, index=df.index, dtype="int64")
        return df
"""


class _AlwaysBuyOnBar(BaseStrategy):
    def generate_signals(self, df: pd.DataFrame) -> pd.DataFrame:
        df["signal"] = 1
        return df

    def on_bar(self, current_bar: pd.Series, history: pd.DataFrame) -> Signal:
        _ = (current_bar, history)
        return Signal.BUY


class _AlwaysSellOnBar(BaseStrategy):
    def generate_signals(self, df: pd.DataFrame) -> pd.DataFrame:
        df["signal"] = -1
        return df

    def on_bar(self, current_bar: pd.Series, history: pd.DataFrame) -> Signal:
        _ = (current_bar, history)
        return Signal.SELL


def test_composite_on_bar_combines_components_for_bar_by_bar_engine() -> None:
    df = pd.read_csv(FIXTURE_PATH).head(4)
    df["bucket_time"] = pd.to_datetime(df["bucket_time"])
    composite = CompositeStrategy(
        components=[
            ("Buyer", _AlwaysBuyOnBar()),
            ("Seller", _AlwaysSellOnBar()),
        ],
        rules=_and_rules(2),
    )
    assert composite.on_bar(df.iloc[0], df.iloc[:0]) == Signal.HOLD

    result = run_engine("bar-by-bar", df, composite, BacktestConfig())
    assert result.status == "ok"
    assert result.meta["engine"] == "bar-by-bar"
