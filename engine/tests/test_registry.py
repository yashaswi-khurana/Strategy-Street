"""Tests for SS-052 model registry, rollback and A/B routing."""

from __future__ import annotations

import json
import subprocess
import sys
from pathlib import Path

import pytest

from ml.features import FEATURE_COLUMNS, FEATURE_VERSION
from ml.model import ModelConfig
from ml.registry import ABRouter, ModelRegistry, RegistryError


def _artifact(path: Path, probability: float = 0.7) -> Path:
    payload = {
        "kind": "ml_confidence_model",
        "model": {
            "version": "1.0.0",
            "feature_version": FEATURE_VERSION,
            "dataset_hash": "d" * 64,
            "config": ModelConfig(kind="logistic", n_estimators=10).to_dict(),
            "base_model": {"kind": "constant", "probability": probability},
            "calibrator": {
                "method": "identity",
                "iso_x": [],
                "iso_y": [],
                "platt_coef": 0.0,
                "platt_intercept": 0.0,
                "constant": probability,
            },
            "stop_head": None,
            "mae_head": None,
        },
    }
    path.write_text(json.dumps(payload), encoding="utf-8")
    return path


def _register(registry: ModelRegistry, path: Path, version: str) -> str:
    record = registry.register(
        path,
        model_id="confidence",
        version=version,
        dataset_hash="d" * 64,
        feature_version=FEATURE_VERSION,
        hyperparameters={"n_estimators": 10},
        metrics={"ece": 0.02},
    )
    return record.checksum


def test_register_and_load_predicts(tmp_path: Path) -> None:
    registry = ModelRegistry(tmp_path)
    _register(registry, _artifact(tmp_path / "a.json"), "1")
    loaded = registry.load("confidence", "1")
    prediction = loaded.predict_confidence(
        {column: 0.0 for column in FEATURE_COLUMNS}
    )
    assert float(prediction[0]) == pytest.approx(0.7)
    record = registry.get("confidence", "1")
    assert len(record.checksum) == 64
    assert record.dataset_hash == "d" * 64
    assert record.feature_version == FEATURE_VERSION


def test_promote_and_rollback_are_audited(tmp_path: Path) -> None:
    registry = ModelRegistry(tmp_path)
    _register(registry, _artifact(tmp_path / "a.json"), "1")
    _register(registry, _artifact(tmp_path / "b.json"), "2")

    registry.promote("confidence", "1")
    active = registry.active("confidence")
    assert active is not None and active.version == "1"
    registry.promote("confidence", "2")
    active = registry.active("confidence")
    assert active is not None and active.version == "2"
    assert registry.get("confidence", "1").stage == "retired"

    rolled = registry.rollback("confidence")
    assert rolled.version == "1"
    active = registry.active("confidence")
    assert active is not None and active.version == "1"
    assert registry.get("confidence", "2").stage == "retired"

    audit = (tmp_path / "audit.jsonl").read_text(encoding="utf-8").splitlines()
    actions = [json.loads(line)["action"] for line in audit]
    assert actions[-1] == "rollback"
    assert actions.count("promote") == 2


def test_corrupt_artifact_fails_closed(tmp_path: Path) -> None:
    registry = ModelRegistry(tmp_path)
    checksum = _register(registry, _artifact(tmp_path / "a.json"), "1")
    artifact = tmp_path / "artifacts" / f"{checksum}.json"
    artifact.write_text("{corrupt", encoding="utf-8")
    with pytest.raises(RegistryError, match="checksum mismatch"):
        registry.load("confidence", "1")


def test_missing_artifact_fails_closed(tmp_path: Path) -> None:
    registry = ModelRegistry(tmp_path)
    checksum = _register(registry, _artifact(tmp_path / "a.json"), "1")
    (tmp_path / "artifacts" / f"{checksum}.json").unlink()
    with pytest.raises(RegistryError, match="artifact missing"):
        registry.load("confidence", "1")


def test_ab_routing_is_deterministic_and_uses_both(tmp_path: Path) -> None:
    registry = ModelRegistry(tmp_path)
    _register(registry, _artifact(tmp_path / "a.json", 0.6), "1")
    _register(registry, _artifact(tmp_path / "b.json", 0.8), "2")
    router = ABRouter(registry, "confidence", "1", "2", share_a=0.5)
    picks = [router.pick(f"key-{index}") for index in range(100)]
    assert picks == [router.pick(f"key-{index}") for index in range(100)]
    assert set(picks) == {"1", "2"}
    version, prediction = router.predict(
        "key-0", {column: 0.0 for column in FEATURE_COLUMNS}
    )
    assert version in {"1", "2"}
    assert float(prediction[0]) in (pytest.approx(0.6), pytest.approx(0.8))


def test_secret_metadata_is_rejected(tmp_path: Path) -> None:
    registry = ModelRegistry(tmp_path)
    with pytest.raises(RegistryError, match="secret/PII"):
        registry.register(
            _artifact(tmp_path / "a.json"),
            model_id="confidence",
            version="1",
            dataset_hash="d" * 64,
            feature_version=FEATURE_VERSION,
            hyperparameters={"api_key": "sk-live"},
        )


def test_cross_process_predictions_are_identical(tmp_path: Path) -> None:
    registry = ModelRegistry(tmp_path)
    _register(registry, _artifact(tmp_path / "a.json", 0.65), "1")
    context = {column: 0.0 for column in FEATURE_COLUMNS}
    local = float(
        registry.load("confidence", "1").predict_confidence(context)[0]
    )
    script = (
        "import sys, json\n"
        "from ml.registry import ModelRegistry\n"
        "from ml.features import FEATURE_COLUMNS\n"
        "registry = ModelRegistry(sys.argv[1])\n"
        "model = registry.load('confidence', '1')\n"
        "context = {c: 0.0 for c in FEATURE_COLUMNS}\n"
        "print(float(model.predict_confidence(context)[0]))\n"
    )
    proc = subprocess.run(
        [sys.executable, "-c", script, str(tmp_path)],
        cwd=Path(__file__).resolve().parents[1],
        capture_output=True,
        text=True,
        check=False,
    )
    assert proc.returncode == 0, proc.stderr
    assert float(proc.stdout.strip()) == pytest.approx(local)


def test_cli_lists_versions(tmp_path: Path) -> None:
    registry = ModelRegistry(tmp_path)
    _register(registry, _artifact(tmp_path / "a.json"), "1")
    proc = subprocess.run(
        [
            sys.executable,
            "-m",
            "ml.registry_cli",
            "--root",
            str(tmp_path),
            "list",
            "--model-id",
            "confidence",
        ],
        cwd=Path(__file__).resolve().parents[1],
        capture_output=True,
        text=True,
        check=False,
    )
    assert proc.returncode == 0, proc.stderr
    payload = json.loads(proc.stdout)
    assert payload[0]["version"] == "1"
