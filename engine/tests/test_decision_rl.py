"""Tests for the full buy/sell/size/stop RL environment and gate."""

from __future__ import annotations

from datetime import datetime, timedelta, timezone
from decimal import Decimal
from pathlib import Path

import numpy as np
import pandas as pd

from rl.decision_env import (
    ACTION_COUNT,
    DecisionEnv,
    DecisionEnvConfig,
    DecisionEpisodeData,
    DeterministicPolicy,
    action_index,
    decode_action,
)
from rl.decision_train import (
    DecisionConfig,
    make_decision_episodes,
    train_decision_policy,
)

IST = timezone(timedelta(hours=5, minutes=30))


def _bars(count: int = 40, *, rising: bool = True) -> pd.DataFrame:
    times = [
        datetime(2024, 1, 2, 9, 15, tzinfo=IST) + timedelta(minutes=5 * i)
        for i in range(count)
    ]
    step = 0.3 if rising else -0.3
    closes = [100.0 + step * i for i in range(count)]
    return pd.DataFrame(
        {
            "bucket_time": times,
            "open": closes,
            "high": [value + 0.4 for value in closes],
            "low": [value - 0.4 for value in closes],
            "close": closes,
            "volume": [100_000] * count,
            "oi": [0] * count,
        }
    )


def _episode(*, rising: bool = True, count: int = 40) -> DecisionEpisodeData:
    features = pd.DataFrame(
        {f"f{i}": np.linspace(0.0, 1.0, count) for i in range(8)}
    )
    signals = [1] + [0] * (count - 1)
    return DecisionEpisodeData(
        bars=_bars(count, rising=rising),
        features=features,
        signals=signals,
        confidence=[0.8] * count,
        stop_distance_pct=Decimal("0.03"),
    )


def _config() -> DecisionEnvConfig:
    return DecisionEnvConfig(
        initial_equity=Decimal("10000.00"),
        max_position_pct=Decimal("1.0"),
        max_loss_pct=Decimal("0.05"),
        max_bars=20,
        seed=7,
    )


def test_action_encoding_round_trip() -> None:
    for action in range(ACTION_COUNT):
        direction, size, stop = decode_action(action)
        assert action_index(direction, size, stop) == action


def test_buy_sell_and_size_actions() -> None:
    env = DecisionEnv(_episode(), _config())
    env.reset(seed=7)
    buy = action_index("buy", Decimal("1.00"), "none")
    _, _, _, _, info = env.step(buy)
    assert info["position_qty"] > 0
    assert info["cash"] >= 0.0
    sell = action_index("sell", Decimal("1.00"), "none")
    _, _, _, _, info = env.step(sell)
    assert info["position_qty"] == 0
    assert info["cash"] >= 0.0


def test_stop_never_widens() -> None:
    env = DecisionEnv(_episode(), _config())
    env.reset(seed=7)
    env.step(action_index("buy", Decimal("1.00"), "none"))
    assert env.position is not None
    before = env.position.stop_price
    env.step(action_index("hold", Decimal("0.25"), "tighten"))
    assert env.position is not None
    assert env.position.stop_price >= before
    after = env.position.stop_price
    env.step(action_index("hold", Decimal("0.25"), "trail"))
    assert env.position is not None
    assert env.position.stop_price >= after


def test_action_masks_block_sell_when_flat() -> None:
    env = DecisionEnv(_episode(), _config())
    env.reset(seed=7)
    mask = env.action_masks()
    sell = action_index("sell", Decimal("1.00"), "none")
    assert not bool(mask[sell])
    assert bool(mask[action_index("buy", Decimal("1.00"), "none")])
    env.step(action_index("buy", Decimal("1.00"), "none"))
    assert bool(env.action_masks()[sell])


def test_determinism_of_full_decision_env() -> None:
    actions = [3, 0, 0, 12, 0, 1, 0, 24, 0]
    runs = []
    for _ in range(2):
        env = DecisionEnv(_episode(), _config())
        observation, _ = env.reset(seed=11)
        trajectory = [observation.tolist()]
        rewards = []
        for action in actions:
            observation, reward, terminated, _, info = env.step(action)
            trajectory.append(observation.tolist())
            rewards.append(reward)
            if terminated:
                break
        runs.append((trajectory, rewards, info["equity"]))
    assert runs[0] == runs[1]


def test_cash_never_negative_under_random_actions() -> None:
    rng = np.random.default_rng(3)
    env = DecisionEnv(_episode(), _config())
    env.reset(seed=3)
    for _ in range(100):
        action = int(rng.integers(0, ACTION_COUNT))
        _, _, terminated, _, info = env.step(action)
        assert info["cash"] >= 0.0
        assert info["equity"] >= 0.0
        if terminated:
            break


def test_deterministic_policy_uses_signals() -> None:
    env = DecisionEnv(_episode(), _config())
    observation, _ = env.reset(seed=7)
    policy = DeterministicPolicy()
    action = policy.act(observation, env.action_masks(), signal=1)
    assert decode_action(action)[0] == "buy"


def test_train_decision_policy_gate_and_artifact(tmp_path: Path) -> None:
    episodes = [_episode(), _episode()]
    config = DecisionConfig(
        seed=3,
        epsilon=0.1,
        env=_config(),
        dataset_hash="d" * 64,
    )
    first = train_decision_policy(
        episodes, config=config, artifact_dir=tmp_path / "a"
    )
    second = train_decision_policy(
        episodes, config=config, artifact_dir=tmp_path / "b"
    )
    assert first.gate.passed == (first.artifact_path is not None)
    assert first.manifest["policy"]["action_count"] == ACTION_COUNT
    assert first.artifact_sha256 == second.artifact_sha256
    if first.artifact_path is not None:
        assert second.artifact_path is not None
        assert first.artifact_path.read_bytes() == second.artifact_path.read_bytes()


def test_registry_integration_when_policy_passes(tmp_path: Path) -> None:
    from ml.registry import ModelRegistry

    registry = ModelRegistry(tmp_path / "registry")
    episodes = [_episode(), _episode()]
    result = train_decision_policy(
        episodes,
        config=DecisionConfig(seed=3, epsilon=0.1, env=_config()),
        artifact_dir=tmp_path / "artifacts",
        registry=registry,
    )
    if result.gate.passed:
        active = registry.active("rl_decision")
        assert active is not None


def test_make_decision_episodes_from_frame() -> None:
    days = 3
    per_day = 20
    times: list[datetime] = []
    for day in range(days):
        session = datetime(2024, 1, 2 + day, 9, 15, tzinfo=IST)
        times.extend(
            session + timedelta(minutes=5 * i) for i in range(per_day)
        )
    from ml.features import FEATURE_COLUMNS

    frame = pd.DataFrame(
        {
            "bucket_time": times,
            "label_end_time": times,
            "label": [1, -1] * (len(times) // 2),
            "base_signal": [1, 0] * (len(times) // 2),
            "open": 100.0,
            "high": 101.0,
            "low": 99.0,
            "close": 100.5,
            "volume": 1000,
            "oi": 0,
        }
    )
    for column in FEATURE_COLUMNS:
        frame[column] = 0.0
    frame["base_signal"] = [1, 0] * (len(times) // 2)
    episodes = make_decision_episodes(frame, n_splits=2)
    assert len(episodes) == 2
    assert all(len(episode.bars) > 0 for episode in episodes)


def test_train_from_sources(tmp_path: Path) -> None:
    from rl.train_sources import train_from_sources

    days = 3
    per_day = 20
    times: list[datetime] = []
    for day in range(days):
        session = datetime(2024, 1, 2 + day, 9, 15, tzinfo=IST)
        times.extend(session + timedelta(minutes=5 * i) for i in range(per_day))
    from ml.features import FEATURE_COLUMNS

    frame = pd.DataFrame(
        {
            "bucket_time": times,
            "label_end_time": times,
            "label": [1, -1] * (len(times) // 2),
            "base_signal": [1, 0] * (len(times) // 2),
            "open": 100.0,
            "high": 101.0,
            "low": 99.0,
            "close": 100.5,
            "volume": 1000,
            "oi": 0,
        }
    )
    for column in FEATURE_COLUMNS:
        frame[column] = 0.0
    frame["base_signal"] = [1, 0] * (len(times) // 2)
    backtest = tmp_path / "backtest.parquet"
    paper = tmp_path / "paper.parquet"
    frame.to_parquet(backtest, index=False)
    frame.to_parquet(paper, index=False)
    manifest = train_from_sources(
        backtest=backtest,
        paper=paper,
        seed=3,
        n_splits=2,
        output=tmp_path / "manifest.json",
        artifact_dir=tmp_path / "artifacts",
    )
    assert manifest["sources"]["backtest"] == len(frame)
    assert manifest["sources"]["paper"] == len(frame)
    assert manifest["sources"]["actual"] == 0
    assert set(manifest["source_list"]) == {"backtest", "paper"}
    assert (tmp_path / "manifest.json").exists()
