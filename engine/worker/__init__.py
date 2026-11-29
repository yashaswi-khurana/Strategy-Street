"""Redis Streams + gRPC worker pool for asynchronous backtest execution."""

from .artifacts import ArtifactStore, LocalArtifactStore
from .consumer import (
    ATTEMPTS_HASH,
    CANCEL_PREFIX,
    DEFAULT_CLAIM_TIMEOUT_MS,
    DEFAULT_GROUP,
    DEFAULT_MAX_RETRIES,
    PENDING_PREFIX,
    PROGRESS_PREFIX,
    RESULT_PREFIX,
    STREAM_DEAD,
    STREAM_JOBS,
    RedisStreamsWorker,
    WorkerConfig,
    cancel_key,
    enqueue_job,
    pending_key,
    progress_key,
    result_key,
)
from .executor import ExecutedJob, WarmJobExecutor
from .grpc_server import EngineServiceServicer, start_grpc_server
from .stats import WorkerStatsSnapshot, WorkerStatsTracker

__all__ = [
    "ATTEMPTS_HASH",
    "ArtifactStore",
    "CANCEL_PREFIX",
    "DEFAULT_CLAIM_TIMEOUT_MS",
    "DEFAULT_GROUP",
    "DEFAULT_MAX_RETRIES",
    "EngineServiceServicer",
    "ExecutedJob",
    "LocalArtifactStore",
    "PENDING_PREFIX",
    "PROGRESS_PREFIX",
    "RESULT_PREFIX",
    "RedisStreamsWorker",
    "STREAM_DEAD",
    "STREAM_JOBS",
    "WarmJobExecutor",
    "WorkerConfig",
    "WorkerStatsSnapshot",
    "WorkerStatsTracker",
    "cancel_key",
    "enqueue_job",
    "pending_key",
    "progress_key",
    "result_key",
    "start_grpc_server",
]
