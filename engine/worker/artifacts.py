"""Pluggable artifact storage for large backtest payloads (trades/equity)."""

from __future__ import annotations

from pathlib import Path
from typing import Protocol
from urllib.parse import unquote, urlparse


class ArtifactStore(Protocol):
    """Interface for persisting and loading job result artifacts."""

    def save(self, job_id: str, name: str, data: bytes) -> str:
        """Persist bytes for ``job_id`` under ``name`` and return a URI."""

    def load(self, uri: str) -> bytes:
        """Load artifact bytes from ``uri``."""


class LocalArtifactStore:
    """Local filesystem artifact store (default for single-node/dev)."""

    def __init__(self, base_dir: Path | str) -> None:
        self._base = Path(base_dir).resolve()
        self._base.mkdir(parents=True, exist_ok=True)

    @property
    def base_dir(self) -> Path:
        return self._base

    def save(self, job_id: str, name: str, data: bytes) -> str:
        safe_job = Path(job_id).name
        safe_name = Path(name).name
        target_dir = self._base / safe_job
        target_dir.mkdir(parents=True, exist_ok=True)
        target = target_dir / safe_name
        target.write_bytes(data)
        return target.as_uri()

    def load(self, uri: str) -> bytes:
        parsed = urlparse(uri)
        if parsed.scheme not in ("", "file"):
            raise ValueError(f"Unsupported URI scheme for LocalArtifactStore: {uri!r}")
        path = Path(unquote(parsed.path)).resolve()
        if not path.is_relative_to(self._base):
            raise PermissionError(
                f"Artifact path {path} is outside base_dir {self._base}"
            )
        return path.read_bytes()
