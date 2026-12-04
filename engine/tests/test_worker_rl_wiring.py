"""Tests for WarmJobExecutor offline HybridPolicy wiring and rl_meta persistence."""

from __future__ import annotations

import json
from pathlib import Path

import pytest

from ml.registry import ModelRegistry
from rl.decision_env import ACTION_COUNT
from rl.policy import TabularPolicy
from worker.artifacts import LocalArtifactStore
from worker.consumer import build_metric_payload
from worker.executor import ExecutedJob, WarmJobExecutor


def _register_rl_policy(
    registry_root: Path,
    *,
    model_id: str = "rl_decision",
    version: str = "v1",
    kind: str = "rl_decision_policy",
) -> ModelRegistry:
    policy = TabularPolicy(epsilon=0.0, seed=7, action_count=ACTION_COUNT)
    artifact_path = registry_root / f"{model_id}_{version}.json"
    artifact_path.parent.mkdir(parents=True, exist_ok=True)
    artifact_path.write_text(
        json.dumps({"kind": kind, "policy": policy.to_payload()}),
        encoding="utf-8",
    )
    registry = ModelRegistry(registry_root)
    registry.register(
        artifact_path,
        model_id=model_id,
        version=version,
        dataset_hash="a" * 64,
        feature_version="1.0.0",
        stage="active",
    )
    return registry


def _base_job(params: dict[str, object]) -> dict[str, object]:
    return {
        "job_id": "run-1:1",
        "run_id": "run-1",
        "symbol": "RELIANCE",
        "timeframe": "5m",
        "source_ref": "ema_cross",
        "strategy_version_id": "strat-1",
        "strategy_id": "strat-rl-test",
        "limits": {"max_bars": 40},
        "params": params,
    }


def test_model_version_wires_hybrid_policy_and_persists_rl_meta(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    registry_root = tmp_path / "reg"
    _register_rl_policy(registry_root, model_id="rl_decision", version="v1")
    monkeypatch.setenv("RL_MODEL_REGISTRY_PATH", str(registry_root / "registry.json"))
    monkeypatch.delenv("ML_REGISTRY_PATH", raising=False)

    store = LocalArtifactStore(tmp_path / "out")
    executor = WarmJobExecutor(store)
    outcome = executor.execute(_base_job({"model_version": "rl_decision@v1"}))

    assert outcome.status == "ok", outcome.error
    assert outcome.rl_meta is not None
    assert outcome.rl_meta["hybrid_model_version"] == "rl_decision@v1"
    assert outcome.rl_meta["hybrid_weights"] == {"strategy": 0.5, "rl": 0.5}
    assert sum(outcome.rl_meta["hybrid_counts"].values()) == 40

    trades_doc = json.loads(store.load(outcome.trades_uri).decode("utf-8"))
    assert trades_doc["rl_meta"] == outcome.rl_meta


def test_model_version_respects_explicit_rl_weight_and_ml_registry_fallback(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    registry_root = tmp_path / "ml_reg"
    _register_rl_policy(registry_root, model_id="rl_decision", version="v2")
    monkeypatch.delenv("RL_MODEL_REGISTRY_PATH", raising=False)
    monkeypatch.setenv("ML_REGISTRY_PATH", str(registry_root))

    store = LocalArtifactStore(tmp_path / "out")
    executor = WarmJobExecutor(store)
    outcome = executor.execute(
        _base_job({"model_version": "v2", "rl_weight": 0.7})
    )

    assert outcome.status == "ok", outcome.error
    assert outcome.rl_meta is not None
    assert outcome.rl_meta["hybrid_model_version"] == "v2"
    assert outcome.rl_meta["hybrid_weights"]["rl"] == pytest.approx(0.7)
    assert outcome.rl_meta["hybrid_weights"]["strategy"] == pytest.approx(0.3)


def test_model_version_uses_default_artifacts_models_registry_path(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    monkeypatch.delenv("RL_MODEL_REGISTRY_PATH", raising=False)
    monkeypatch.delenv("ML_REGISTRY_PATH", raising=False)
    monkeypatch.chdir(tmp_path)
    _register_rl_policy(
        tmp_path / "artifacts" / "models",
        model_id="rl_decision",
        version="v3",
    )

    store = LocalArtifactStore(tmp_path / "out")
    executor = WarmJobExecutor(store)
    outcome = executor.execute(_base_job({"model_version": "v3"}))

    assert outcome.status == "ok", outcome.error
    assert outcome.rl_meta is not None
    assert outcome.rl_meta["hybrid_model_version"] == "v3"


def test_missing_or_unregistered_model_version_fails_cleanly(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    monkeypatch.setenv(
        "RL_MODEL_REGISTRY_PATH", str(tmp_path / "missing" / "registry.json")
    )
    store = LocalArtifactStore(tmp_path / "out")
    executor = WarmJobExecutor(store)

    missing_reg = executor.execute(_base_job({"model_version": "rl_decision@v99"}))
    assert missing_reg.status == "failed"
    assert "registry not found" in missing_reg.error.lower()

    registry_root = tmp_path / "reg"
    _register_rl_policy(registry_root, model_id="rl_decision", version="v1")
    monkeypatch.setenv("RL_MODEL_REGISTRY_PATH", str(registry_root / "registry.json"))

    unregistered = executor.execute(_base_job({"model_version": "rl_decision@v99"}))
    assert unregistered.status == "failed"
    assert "not found" in unregistered.error.lower()


def test_online_rl_runtime_persists_rl_meta_when_model_version_absent(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    monkeypatch.setenv("RL_STATE_DIR", str(tmp_path / "rl_state"))
    store = LocalArtifactStore(tmp_path / "out")
    executor = WarmJobExecutor(store)
    outcome = executor.execute(_base_job({"rl_weight": 0.4, "rl_learning": False}))

    assert outcome.status == "ok", outcome.error
    assert outcome.rl_meta is not None
    assert outcome.rl_meta["rl_runtime"]["strategy_id"] == "strat-rl-test"
    assert outcome.rl_meta["rl_runtime"]["rl_weight"] == pytest.approx(0.4)
    assert sum(outcome.rl_meta["rl_counts"].values()) == 40

    trades_doc = json.loads(store.load(outcome.trades_uri).decode("utf-8"))
    assert trades_doc["rl_meta"] == outcome.rl_meta


def test_plain_backtest_omits_rl_meta_and_consumer_payload_is_compatible(
    tmp_path: Path,
) -> None:
    store = LocalArtifactStore(tmp_path / "out")
    executor = WarmJobExecutor(store)
    outcome = executor.execute(_base_job({}))

    assert outcome.status == "ok", outcome.error
    assert outcome.rl_meta is None
    trades_doc = json.loads(store.load(outcome.trades_uri).decode("utf-8"))
    assert "rl_meta" not in trades_doc

    plain_payload = build_metric_payload(_base_job({}), outcome)
    assert plain_payload["trades_uri"] == outcome.trades_uri
    assert "rl_meta" not in plain_payload

    with_meta = ExecutedJob(
        job_id="run-1:2",
        run_id="run-1",
        status="ok",
        metrics={"total_trades": 2, "net_pnl": 15.0},
        trades_uri="file:///tmp/trades.json",
        error="",
        usage={},
        rl_meta={"hybrid_model_version": "rl_decision@v1"},
    )
    meta_payload = build_metric_payload(_base_job({}), with_meta)
    assert meta_payload["total_trades"] == 2
    assert meta_payload["rl_meta"] == {"hybrid_model_version": "rl_decision@v1"}
