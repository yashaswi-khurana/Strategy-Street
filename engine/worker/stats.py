"""Thread-safe worker pool statistics."""

from __future__ import annotations

import threading
from dataclasses import dataclass


@dataclass(frozen=True, slots=True)
class WorkerStatsSnapshot:
    """Point-in-time snapshot of worker pool statistics."""

    in_flight: int
    completed: int
    failed: int
    avg_duration_ms: float

    def to_dict(self) -> dict[str, int | float]:
        return {
            "in_flight": self.in_flight,
            "completed": self.completed,
            "failed": self.failed,
            "avg_duration_ms": self.avg_duration_ms,
        }


class WorkerStatsTracker:
    """Thread-safe counter and duration tracker for worker pools."""

    def __init__(self) -> None:
        self._lock = threading.Lock()
        self._in_flight = 0
        self._completed = 0
        self._failed = 0
        self._total_duration_ms = 0.0

    def start_job(self) -> None:
        with self._lock:
            self._in_flight += 1

    def finish_job(self, duration_ms: float, failed: bool = False) -> None:
        with self._lock:
            if self._in_flight > 0:
                self._in_flight -= 1
            if failed:
                self._failed += 1
            else:
                self._completed += 1
            self._total_duration_ms += max(0.0, duration_ms)

    def snapshot(self) -> WorkerStatsSnapshot:
        with self._lock:
            total = self._completed + self._failed
            avg = round(self._total_duration_ms / total, 3) if total > 0 else 0.0
            return WorkerStatsSnapshot(
                in_flight=self._in_flight,
                completed=self._completed,
                failed=self._failed,
                avg_duration_ms=avg,
            )
