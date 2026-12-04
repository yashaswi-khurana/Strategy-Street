"""Deterministic model registry with version pinning and A/B routing (SS-052).

The registry is a JSON index plus content-addressed artifact copies, with an
append-only audit log. Every version records its dataset hash, feature version,
code commit, hyperparameters and metrics. Loading verifies the artifact checksum
and fails closed on corruption. The SQL migration in ``db/migrations`` mirrors
the same fields for a Postgres-backed deployment.
"""

from __future__ import annotations

import hashlib
import json
import os
import re
import shutil
import subprocess
import tempfile
from dataclasses import dataclass, field
from datetime import datetime, timezone
from pathlib import Path
from typing import Any, Mapping

from ml.model import TrainedModel, artifact_sha256
from ml.stop_model import StopRiskModel
from rl.policy import TabularPolicy

STAGE_VALUES: tuple[str, ...] = ("shadow", "active", "retired")
DEFAULT_REGISTRY_DIR = "/tmp/strategy-street-artifacts/registry"
_SECRET_KEYS = re.compile(
    r"(secret|token|password|passwd|api[_-]?key|private[_-]?key|pii|email|phone)",
    re.IGNORECASE,
)


class RegistryError(RuntimeError):
    """Raised for missing, corrupt or invalid registry state."""


@dataclass(frozen=True, slots=True)
class ModelVersion:
    model_id: str
    version: str
    stage: str
    dataset_hash: str
    feature_version: str
    code_commit: str
    hyperparameters: dict[str, Any]
    metrics: dict[str, Any]
    artifact_uri: str
    checksum: str
    created_at: str

    def to_dict(self) -> dict[str, Any]:
        return {
            "model_id": self.model_id,
            "version": self.version,
            "stage": self.stage,
            "dataset_hash": self.dataset_hash,
            "feature_version": self.feature_version,
            "code_commit": self.code_commit,
            "hyperparameters": dict(self.hyperparameters),
            "metrics": dict(self.metrics),
            "artifact_uri": self.artifact_uri,
            "checksum": self.checksum,
            "created_at": self.created_at,
        }

    @classmethod
    def from_dict(cls, payload: Mapping[str, Any]) -> ModelVersion:
        return cls(
            model_id=str(payload["model_id"]),
            version=str(payload["version"]),
            stage=str(payload["stage"]),
            dataset_hash=str(payload["dataset_hash"]),
            feature_version=str(payload["feature_version"]),
            code_commit=str(payload.get("code_commit", "")),
            hyperparameters=dict(payload.get("hyperparameters", {})),
            metrics=dict(payload.get("metrics", {})),
            artifact_uri=str(payload["artifact_uri"]),
            checksum=str(payload["checksum"]),
            created_at=str(payload["created_at"]),
        )


def _assert_no_secrets(value: Any, *, path: str = "metadata") -> None:
    if isinstance(value, Mapping):
        for key, item in value.items():
            if _SECRET_KEYS.search(str(key)):
                raise RegistryError(
                    f"refusing to store secret/PII key {path}.{key}"
                )
            _assert_no_secrets(item, path=f"{path}.{key}")
    elif isinstance(value, (list, tuple)):
        for index, item in enumerate(value):
            _assert_no_secrets(item, path=f"{path}[{index}]")


def _sha256_file(path: Path) -> str:
    digest = hashlib.sha256()
    with path.open("rb") as handle:
        for chunk in iter(lambda: handle.read(1024 * 1024), b""):
            digest.update(chunk)
    return digest.hexdigest()


def _atomic_write(path: Path, data: bytes) -> None:
    path.parent.mkdir(parents=True, exist_ok=True)
    descriptor, temporary = tempfile.mkstemp(
        dir=path.parent, prefix=f".{path.name}.", suffix=".tmp"
    )
    try:
        with os.fdopen(descriptor, "wb") as handle:
            handle.write(data)
            handle.flush()
            os.fsync(handle.fileno())
        os.replace(temporary, path)
    finally:
        if os.path.exists(temporary):
            os.unlink(temporary)


@dataclass(frozen=True, slots=True)
class LoadedModel:
    record: ModelVersion
    kind: str
    model: Any

    def predict_confidence(self, context: Mapping[str, Any]) -> Any:
        if self.kind != "ml_confidence_model":
            raise RegistryError(
                f"model {self.record.model_id}@{self.record.version} "
                f"is {self.kind}, not a confidence model"
            )
        return self.model.predict_confidence(context)


class ModelRegistry:
    """File-backed registry with atomic promote/rollback and checksummed loads."""

    def __init__(self, root: Path | str | None = None) -> None:
        self.root = Path(
            root
            if root is not None
            else os.getenv("MODEL_REGISTRY_DIR", DEFAULT_REGISTRY_DIR)
        ).expanduser().resolve()
        self.root.mkdir(parents=True, exist_ok=True)
        self.index_path = self.root / "registry.json"
        self.audit_path = self.root / "audit.jsonl"
        self.artifacts_dir = self.root / "artifacts"

    def _load_index(self) -> dict[str, Any]:
        if not self.index_path.exists():
            return {"models": {}}
        try:
            payload = json.loads(self.index_path.read_text(encoding="utf-8"))
        except (OSError, json.JSONDecodeError) as exc:
            raise RegistryError(f"registry index is unreadable: {exc}") from exc
        if not isinstance(payload, dict) or "models" not in payload:
            raise RegistryError("registry index has an invalid shape")
        return payload

    def _save_index(self, payload: Mapping[str, Any]) -> None:
        _atomic_write(
            self.index_path,
            (
                json.dumps(payload, sort_keys=True, indent=2, allow_nan=False)
                + "\n"
            ).encode("utf-8"),
        )

    def _audit(self, action: str, record: ModelVersion) -> None:
        entry = {
            "action": action,
            "model_id": record.model_id,
            "version": record.version,
            "stage": record.stage,
            "at": datetime.now(timezone.utc).isoformat(),
        }
        with self.audit_path.open("a", encoding="utf-8") as handle:
            handle.write(
                json.dumps(entry, sort_keys=True, allow_nan=False) + "\n"
            )

    def register(
        self,
        artifact_path: Path | str,
        *,
        model_id: str,
        version: str,
        dataset_hash: str,
        feature_version: str,
        hyperparameters: Mapping[str, Any] | None = None,
        metrics: Mapping[str, Any] | None = None,
        code_commit: str | None = None,
        stage: str = "shadow",
    ) -> ModelVersion:
        if stage not in STAGE_VALUES:
            raise RegistryError(f"stage must be one of {STAGE_VALUES}")
        if not model_id or not version:
            raise RegistryError("model_id and version are required")
        source = Path(artifact_path)
        if not source.exists():
            raise RegistryError(f"artifact not found: {source}")
        hyper = dict(hyperparameters or {})
        metric_payload = dict(metrics or {})
        _assert_no_secrets({"hyperparameters": hyper, "metrics": metric_payload})
        checksum = _sha256_file(source)
        target = self.artifacts_dir / f"{checksum}.json"
        target.parent.mkdir(parents=True, exist_ok=True)
        if not target.exists():
            shutil.copyfile(source, target)
        record = ModelVersion(
            model_id=model_id,
            version=version,
            stage=stage,
            dataset_hash=dataset_hash,
            feature_version=feature_version,
            code_commit=code_commit or _detect_commit(),
            hyperparameters=hyper,
            metrics=metric_payload,
            artifact_uri=f"local://registry/artifacts/{checksum}.json",
            checksum=checksum,
            created_at=datetime.now(timezone.utc).isoformat(),
        )
        index = self._load_index()
        models = index.setdefault("models", {})
        entry = models.setdefault(model_id, {"versions": {}})
        if version in entry["versions"]:
            raise RegistryError(f"version {model_id}@{version} already exists")
        if stage == "active":
            for existing in entry["versions"].values():
                if existing.get("stage") == "active":
                    existing["stage"] = "retired"
        entry["versions"][version] = record.to_dict()
        self._save_index(index)
        self._audit("register", record)
        return record

    def get(self, model_id: str, version: str) -> ModelVersion:
        index = self._load_index()
        entry = index.get("models", {}).get(model_id)
        if not entry or version not in entry.get("versions", {}):
            raise RegistryError(f"model {model_id}@{version} not found")
        return ModelVersion.from_dict(entry["versions"][version])

    def list_versions(self, model_id: str) -> list[ModelVersion]:
        index = self._load_index()
        entry = index.get("models", {}).get(model_id)
        if not entry:
            return []
        return [
            ModelVersion.from_dict(payload)
            for payload in sorted(
                entry.get("versions", {}).values(),
                key=lambda item: str(item.get("version")),
            )
        ]

    def active(self, model_id: str) -> ModelVersion | None:
        for record in self.list_versions(model_id):
            if record.stage == "active":
                return record
        return None

    def _set_stage(
        self, model_id: str, version: str, stage: str, action: str
    ) -> ModelVersion:
        index = self._load_index()
        entry = index.get("models", {}).get(model_id)
        if not entry or version not in entry.get("versions", {}):
            raise RegistryError(f"model {model_id}@{version} not found")
        for existing in entry["versions"].values():
            if existing.get("stage") == "active" and existing["version"] != version:
                existing["stage"] = "retired"
        entry["versions"][version]["stage"] = stage
        self._save_index(index)
        record = ModelVersion.from_dict(entry["versions"][version])
        self._audit(action, record)
        return record

    def promote(self, model_id: str, version: str) -> ModelVersion:
        return self._set_stage(model_id, version, "active", "promote")

    def rollback(self, model_id: str) -> ModelVersion:
        retired = [
            record
            for record in self.list_versions(model_id)
            if record.stage == "retired"
        ]
        if not retired:
            raise RegistryError(f"no retired version to roll back to for {model_id}")
        target = max(retired, key=lambda record: record.created_at)
        return self._set_stage(model_id, target.version, "active", "rollback")

    def diff(self, model_id: str, left: str, right: str) -> dict[str, Any]:
        first = self.get(model_id, left).to_dict()
        second = self.get(model_id, right).to_dict()
        changes = {
            key: [first.get(key), second.get(key)]
            for key in sorted(set(first) | set(second))
            if first.get(key) != second.get(key)
        }
        return {"model_id": model_id, "left": left, "right": right, "changes": changes}

    def _artifact_path(self, record: ModelVersion) -> Path:
        prefix = "local://registry/artifacts/"
        if not record.artifact_uri.startswith(prefix):
            raise RegistryError(
                f"unsupported artifact URI {record.artifact_uri!r}"
            )
        return self.root / "artifacts" / record.artifact_uri[len(prefix) :]

    def load(self, model_id: str, version: str | None = None) -> LoadedModel:
        record = (
            self.get(model_id, version)
            if version is not None
            else self.active(model_id)
        )
        if record is None:
            raise RegistryError(f"no active version for {model_id}")
        path = self._artifact_path(record)
        if not path.exists():
            raise RegistryError(f"artifact missing for {model_id}@{record.version}")
        actual = _sha256_file(path)
        if actual != record.checksum:
            raise RegistryError(
                f"artifact checksum mismatch for {model_id}@{record.version}"
            )
        try:
            payload = json.loads(path.read_text(encoding="utf-8"))
        except (OSError, json.JSONDecodeError) as exc:
            raise RegistryError(f"artifact is unreadable: {exc}") from exc
        kind = str(payload.get("kind", ""))
        model: Any
        if kind == "ml_confidence_model":
            model = TrainedModel.from_payload(payload["model"])
        elif kind == "rl_shadow_policy":
            model = TabularPolicy.from_payload(payload["policy"])
        elif kind == "rl_decision_policy":
            model = TabularPolicy.from_payload(payload["policy"])
        elif kind == "ml_stop_model":
            model = StopRiskModel.from_payload(payload)
        else:
            raise RegistryError(f"unsupported artifact kind {kind!r}")
        return LoadedModel(record=record, kind=kind, model=model)


@dataclass(slots=True)
class ABRouter:
    """Deterministic A/B routing between two registered versions."""

    registry: ModelRegistry
    model_id: str
    version_a: str
    version_b: str
    share_a: float = 0.5

    def __post_init__(self) -> None:
        if not (0.0 <= self.share_a <= 1.0):
            raise ValueError("share_a must be in [0, 1]")

    def pick(self, key: str) -> str:
        bucket = int.from_bytes(
            hashlib.sha256(key.encode("utf-8")).digest()[:8], "big"
        ) % 10_000
        return self.version_a if bucket < self.share_a * 10_000 else self.version_b

    def predict(self, key: str, context: Mapping[str, Any]) -> tuple[str, Any]:
        version = self.pick(key)
        loaded = self.registry.load(self.model_id, version)
        return version, loaded.predict_confidence(context)


def _detect_commit() -> str:
    try:
        result = subprocess.run(
            ["git", "rev-parse", "HEAD"],
            check=True,
            capture_output=True,
            text=True,
            timeout=2,
        )
        return result.stdout.strip()
    except (OSError, subprocess.SubprocessError):
        return ""


@dataclass(frozen=True, slots=True)
class RegistryManifest:
    """Serializable registry snapshot for audit/export."""

    models: dict[str, list[ModelVersion]] = field(default_factory=dict)

    def to_dict(self) -> dict[str, Any]:
        return {
            model_id: [record.to_dict() for record in versions]
            for model_id, versions in sorted(self.models.items())
        }


def canonical_manifest_sha256(manifest: Mapping[str, Any]) -> str:
    payload = json.dumps(
        manifest, sort_keys=True, separators=(",", ":"), allow_nan=False
    )
    return artifact_sha256({"manifest": payload})
