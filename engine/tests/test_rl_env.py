"""Tests for SS-050 shadow stop-management RL environment and gate."""

from __future__ import annotations

from datetime import datetime, timedelta, timezone
from decimal import Decimal
from pathlib import Path

import numpy as np
import pandas as pd
import pytest

from rl.env import EpisodeData, RLEnvConfig, StopManagementEnv
from rl.policy import state_key
from rl.train import RLConfig, make_episodes, train_shadow_policy

IST = timezone(timedelta(hours=5, minutes=30))


def _episode(
    *,
    bars: int = 30,
    rising: bool = True,
    start_price: float = 100.0,
) -> EpisodeData:
    times = [
        datetime(2024, 1, 2, 9, 15, tzinfo=IST) + timedelta(minutes=5 * i)
        for i in range(bars)
    ]
    step = 0.3 if rising else -0.3
    closes = [start_price + step * i for i in range(bars)]
    frame = pd.DataFrame(
        {
            "bucket_time": times,
            "open": closes,
            "high": [value + 0.4 for value in closes],
            "low": [value - 0.4 for value in closes],
            "close": closes,
            "volume": [100_000] * bars,
            "oi": [0] * bars,
        }
    )
    features = pd.DataFrame(
        {f"f{i}": np.linspace(0.0, 1.0, bars) for i in range(8)}
    )
    signals = [1] + [0] * (bars - 1)
    confidence = [0.8] * bars
    return EpisodeData(frame, signals, features, confidence, Decimal("0.03"))


def _config() -> RLEnvConfig:
    return RLEnvConfig(
        initial_equity=Decimal("10000.00"),
        position_pct=Decimal("0.5"),
        max_loss_pct=Decimal("0.05"),
        max_bars=10,
        seed=7,
    )


def test_environment_is_deterministic() -> None:
    actions = [0, 1, 2, 3, 4, 0, 1, 0]
    trajectories = []
    for _ in range(2):
        env = StopManagementEnv(_episode(), _config())
        observation, _ = env.reset(seed=11)
        rewards = []
        observations = [observation.tolist()]
        for action in actions:
            observation, reward, terminated, truncated, _ = env.step(action)
            observations.append(observation.tolist())
            rewards.append(reward)
            if terminated or truncated:
                break
        trajectories.append((observations, rewards))
    assert trajectories[0] == trajectories[1]


def test_stop_never_widens_and_mask_is_explicit() -> None:
    env = StopManagementEnv(_episode(), _config())
    env.reset(seed=7)
    assert env.position is not None
    previous = env.position.stop_price
    for action in (1, 2, 1, 2, 0):
        _, _, terminated, _, info = env.step(action)
        if env.position is not None:
            assert env.position.stop_price >= previous
            previous = env.position.stop_price
        assert all(env.action_masks())
        if terminated:
            break
    assert "stop_price" in info


def test_shield_turns_invalid_action_into_hold() -> None:
    env = StopManagementEnv(_episode(), _config())
    env.reset(seed=7)
    # Partial exit is only valid when at least two shares exist; forcing the
    # action through the shield cannot crash or widen the stop.
    _, _, _, _, info = env.step(999)
    assert info["position_qty"] >= 0


def test_future_sentinel_does_not_change_prefix() -> None:
    episode = _episode()
    mutated = episode.bars.copy()
    cut = len(mutated) // 2
    mutated.loc[cut:, ["open", "high", "low", "close"]] *= 5.0
    changed = EpisodeData(
        mutated, episode.signals, episode.features, episode.confidence, Decimal("0.03")
    )
    observations = []
    for data in (episode, changed):
        env = StopManagementEnv(data, _config())
        observation, _ = env.reset(seed=5)
        prefix = [observation.tolist()]
        for _ in range(cut):
            observation, _, terminated, _, _ = env.step(0)
            prefix.append(observation.tolist())
            if terminated:
                break
        observations.append(prefix)
    assert observations[0] == observations[1]


def test_reward_matches_equity_delta_on_full_exit() -> None:
    env = StopManagementEnv(
        _episode(),
        RLEnvConfig(
            initial_equity=Decimal("10000.00"),
            position_pct=Decimal("0.5"),
            max_loss_pct=Decimal("0.05"),
            drawdown_penalty=0.0,
            turnover_penalty=0.0,
            seed=7,
        ),
    )
    _, info = env.reset(seed=7)
    before = float(info["equity"])
    _, reward, terminated, _, after_info = env.step(4)
    assert terminated
    assert reward == pytest.approx(float(after_info["equity"]) - before)


def test_q_table_and_gate_artifact_consistency(tmp_path: Path) -> None:
    episodes = [_episode(), _episode(rising=True)]
    config = RLConfig(
        seed=3,
        epsilon=0.1,
        env=_config(),
        dataset_hash="d" * 64,
    )
    first = train_shadow_policy(episodes, config=config, artifact_dir=tmp_path / "a")
    second = train_shadow_policy(episodes, config=config, artifact_dir=tmp_path / "b")
    assert first.gate.passed == (first.artifact_path is not None)
    assert first.manifest["policy"]["q_table"]
    assert first.artifact_sha256 == second.artifact_sha256
    if first.artifact_path is not None:
        assert second.artifact_path is not None
        assert first.artifact_path.read_bytes() == second.artifact_path.read_bytes()


def test_make_episodes_from_frame() -> None:
    per_day = 20
    days = 3
    times: list[datetime] = []
    for day in range(days):
        session = datetime(2024, 1, 2 + day, 9, 15, tzinfo=IST)
        times.extend(
            session + timedelta(minutes=5 * i) for i in range(per_day)
        )
    rows = len(times)
    frame = pd.DataFrame(
        {
            "bucket_time": times,
            "label_end_time": times,
            "label": [1, -1] * (rows // 2),
            "base_signal": [1, 0] * (rows // 2),
        }
    )
    from ml.features import FEATURE_COLUMNS

    for column in FEATURE_COLUMNS:
        frame[column] = 0.0
    frame["base_signal"] = [1, 0] * (rows // 2)
    frame["open"] = 100.0
    frame["high"] = 101.0
    frame["low"] = 99.0
    frame["close"] = 100.5
    frame["volume"] = 1000
    frame["oi"] = 0
    episodes = make_episodes(frame, n_splits=2)
    assert len(episodes) == 2
    assert all(len(episode.bars) > 0 for episode in episodes)


def test_state_key_is_stable() -> None:
    observation = np.asarray(
        [0.1, 0.2, 1.0, 0.4, 0.2, 0.5, 0.8], dtype=np.float32
    )
    assert state_key(observation) == state_key(observation.copy())
