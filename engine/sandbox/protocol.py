"""IPC protocol, limits, result schema, and traceback sanitisation for sandbox."""

from __future__ import annotations

import os
import re
from collections.abc import Sequence
from dataclasses import asdict, dataclass, field
from typing import Any, Literal

import jsonschema

ResultStatus = Literal["ok", "timeout", "crashed", "invalid"]

MAX_RESULT_BYTES_DEFAULT: int = 20 * 1024 * 1024  # 20 MB
MAX_STDOUT_BYTES_DEFAULT: int = 8 * 1024  # 8 KB

_ABS_PATH_RE = re.compile(r'File "(/[^"]+)"')


@dataclass(frozen=True, slots=True)
class Limits:
    """Resource and execution limits enforced on a sandboxed strategy run."""

    cpu_seconds: int = 5
    memory_mb: int = 512
    wall_seconds: int = 30
    pids_limit: int = 64
    max_result_bytes: int = MAX_RESULT_BYTES_DEFAULT
    max_stdout_bytes: int = MAX_STDOUT_BYTES_DEFAULT


@dataclass(frozen=True, slots=True)
class ErrorInfo:
    """Normalized error payload from a failed or invalid strategy run."""

    type: str
    message: str
    traceback_sanitised: str = ""

    def to_dict(self) -> dict[str, Any]:
        return asdict(self)


@dataclass(frozen=True, slots=True)
class UsageInfo:
    """Resource usage counters reported by the sandbox."""

    cpu_ms: int = 0
    wall_ms: int = 0
    max_rss_kb: int = 0

    def to_dict(self) -> dict[str, Any]:
        return asdict(self)


@dataclass(frozen=True, slots=True)
class Result:
    """Structured outcome returned by run_strategy (never raises on user failure)."""

    status: ResultStatus
    result_json: dict[str, Any] | None = None
    error: ErrorInfo | None = None
    stdout_tail: str = ""
    usage: UsageInfo = field(default_factory=UsageInfo)

    def to_dict(self) -> dict[str, Any]:
        return {
            "status": self.status,
            "result_json": self.result_json,
            "error": self.error.to_dict() if self.error is not None else None,
            "stdout_tail": self.stdout_tail,
            "usage": self.usage.to_dict(),
        }


SANDBOX_RESULT_SCHEMA: dict[str, Any] = {
    "$schema": "https://json-schema.org/draft/2020-12/schema",
    "type": "object",
    "required": ["status", "result_json", "error", "stdout_tail", "usage"],
    "additionalProperties": False,
    "properties": {
        "status": {
            "type": "string",
            "enum": ["ok", "timeout", "crashed", "invalid"],
        },
        "result_json": {"type": ["object", "null"]},
        "error": {
            "type": ["object", "null"],
            "required": ["type", "message", "traceback_sanitised"],
            "additionalProperties": False,
            "properties": {
                "type": {"type": "string"},
                "message": {"type": "string"},
                "traceback_sanitised": {"type": "string"},
            },
        },
        "stdout_tail": {"type": "string"},
        "usage": {
            "type": "object",
            "required": ["cpu_ms", "wall_ms", "max_rss_kb"],
            "additionalProperties": False,
            "properties": {
                "cpu_ms": {"type": "integer", "minimum": 0},
                "wall_ms": {"type": "integer", "minimum": 0},
                "max_rss_kb": {"type": "integer", "minimum": 0},
            },
        },
    },
}


def validate_sandbox_result_schema(payload: dict[str, Any]) -> None:
    """Validate a serialized Result dictionary against SANDBOX_RESULT_SCHEMA."""
    jsonschema.validate(instance=payload, schema=SANDBOX_RESULT_SCHEMA)


def sanitize_traceback(
    tb_text: str,
    *,
    strategy_path: str | None = None,
    extra_prefixes: Sequence[str] = (),
) -> str:
    """Strip host filesystem paths from tracebacks before surfacing to callers."""
    if not tb_text:
        return ""

    cleaned = tb_text
    if strategy_path:
        cleaned = cleaned.replace(strategy_path, "<strategy.py>")

    for prefix in extra_prefixes:
        if prefix:
            cleaned = cleaned.replace(prefix.rstrip("/"), "<sandbox>")

    def _replace_abs(match: re.Match[str]) -> str:
        path = match.group(1)
        if path.endswith("strategy.py"):
            return 'File "<strategy.py>"'
        base = os.path.basename(path)
        return f'File "<sandbox>/{base}"'

    return _ABS_PATH_RE.sub(_replace_abs, cleaned)
