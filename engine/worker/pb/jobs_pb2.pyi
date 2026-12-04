from google.protobuf import descriptor as _descriptor
from google.protobuf import message as _message
from collections.abc import Mapping as _Mapping
from typing import ClassVar as _ClassVar, Optional as _Optional, Union as _Union

DESCRIPTOR: _descriptor.FileDescriptor

class JobLimits(_message.Message):
    __slots__ = ("timeout_seconds", "memory_mb", "max_bars")
    TIMEOUT_SECONDS_FIELD_NUMBER: _ClassVar[int]
    MEMORY_MB_FIELD_NUMBER: _ClassVar[int]
    MAX_BARS_FIELD_NUMBER: _ClassVar[int]
    timeout_seconds: int
    memory_mb: int
    max_bars: int
    def __init__(self, timeout_seconds: _Optional[int] = ..., memory_mb: _Optional[int] = ..., max_bars: _Optional[int] = ...) -> None: ...

class BacktestJob(_message.Message):
    __slots__ = ("job_id", "run_id", "strategy_version_id", "source_ref", "stock_id", "symbol", "timeframe", "to", "params_json", "cost_config_version", "limits", "strategy_id")
    JOB_ID_FIELD_NUMBER: _ClassVar[int]
    RUN_ID_FIELD_NUMBER: _ClassVar[int]
    STRATEGY_VERSION_ID_FIELD_NUMBER: _ClassVar[int]
    SOURCE_REF_FIELD_NUMBER: _ClassVar[int]
    STOCK_ID_FIELD_NUMBER: _ClassVar[int]
    SYMBOL_FIELD_NUMBER: _ClassVar[int]
    TIMEFRAME_FIELD_NUMBER: _ClassVar[int]
    FROM_FIELD_NUMBER: _ClassVar[int]
    TO_FIELD_NUMBER: _ClassVar[int]
    PARAMS_JSON_FIELD_NUMBER: _ClassVar[int]
    COST_CONFIG_VERSION_FIELD_NUMBER: _ClassVar[int]
    LIMITS_FIELD_NUMBER: _ClassVar[int]
    STRATEGY_ID_FIELD_NUMBER: _ClassVar[int]
    job_id: str
    run_id: str
    strategy_version_id: str
    source_ref: str
    stock_id: int
    symbol: str
    timeframe: str
    to: str
    params_json: str
    cost_config_version: str
    limits: JobLimits
    strategy_id: str
    def __init__(self, job_id: _Optional[str] = ..., run_id: _Optional[str] = ..., strategy_version_id: _Optional[str] = ..., source_ref: _Optional[str] = ..., stock_id: _Optional[int] = ..., symbol: _Optional[str] = ..., timeframe: _Optional[str] = ..., to: _Optional[str] = ..., params_json: _Optional[str] = ..., cost_config_version: _Optional[str] = ..., limits: _Optional[_Union[JobLimits, _Mapping]] = ..., strategy_id: _Optional[str] = ..., **kwargs) -> None: ...

class Progress(_message.Message):
    __slots__ = ("job_id", "run_id", "stocks_done", "stocks_total", "percent", "current_symbol", "eta_seconds", "status")
    JOB_ID_FIELD_NUMBER: _ClassVar[int]
    RUN_ID_FIELD_NUMBER: _ClassVar[int]
    STOCKS_DONE_FIELD_NUMBER: _ClassVar[int]
    STOCKS_TOTAL_FIELD_NUMBER: _ClassVar[int]
    PERCENT_FIELD_NUMBER: _ClassVar[int]
    CURRENT_SYMBOL_FIELD_NUMBER: _ClassVar[int]
    ETA_SECONDS_FIELD_NUMBER: _ClassVar[int]
    STATUS_FIELD_NUMBER: _ClassVar[int]
    job_id: str
    run_id: str
    stocks_done: int
    stocks_total: int
    percent: float
    current_symbol: str
    eta_seconds: float
    status: str
    def __init__(self, job_id: _Optional[str] = ..., run_id: _Optional[str] = ..., stocks_done: _Optional[int] = ..., stocks_total: _Optional[int] = ..., percent: _Optional[float] = ..., current_symbol: _Optional[str] = ..., eta_seconds: _Optional[float] = ..., status: _Optional[str] = ...) -> None: ...

class ResourceUsage(_message.Message):
    __slots__ = ("cpu_ms", "peak_rss_mb", "duration_ms")
    CPU_MS_FIELD_NUMBER: _ClassVar[int]
    PEAK_RSS_MB_FIELD_NUMBER: _ClassVar[int]
    DURATION_MS_FIELD_NUMBER: _ClassVar[int]
    cpu_ms: int
    peak_rss_mb: float
    duration_ms: int
    def __init__(self, cpu_ms: _Optional[int] = ..., peak_rss_mb: _Optional[float] = ..., duration_ms: _Optional[int] = ...) -> None: ...

class JobResult(_message.Message):
    __slots__ = ("job_id", "run_id", "status", "metrics_json", "trades_uri", "error", "usage")
    JOB_ID_FIELD_NUMBER: _ClassVar[int]
    RUN_ID_FIELD_NUMBER: _ClassVar[int]
    STATUS_FIELD_NUMBER: _ClassVar[int]
    METRICS_JSON_FIELD_NUMBER: _ClassVar[int]
    TRADES_URI_FIELD_NUMBER: _ClassVar[int]
    ERROR_FIELD_NUMBER: _ClassVar[int]
    USAGE_FIELD_NUMBER: _ClassVar[int]
    job_id: str
    run_id: str
    status: str
    metrics_json: str
    trades_uri: str
    error: str
    usage: ResourceUsage
    def __init__(self, job_id: _Optional[str] = ..., run_id: _Optional[str] = ..., status: _Optional[str] = ..., metrics_json: _Optional[str] = ..., trades_uri: _Optional[str] = ..., error: _Optional[str] = ..., usage: _Optional[_Union[ResourceUsage, _Mapping]] = ...) -> None: ...

class BacktestEvent(_message.Message):
    __slots__ = ("progress", "result")
    PROGRESS_FIELD_NUMBER: _ClassVar[int]
    RESULT_FIELD_NUMBER: _ClassVar[int]
    progress: Progress
    result: JobResult
    def __init__(self, progress: _Optional[_Union[Progress, _Mapping]] = ..., result: _Optional[_Union[JobResult, _Mapping]] = ...) -> None: ...

class WorkerStats(_message.Message):
    __slots__ = ("in_flight", "completed", "failed", "avg_duration_ms")
    IN_FLIGHT_FIELD_NUMBER: _ClassVar[int]
    COMPLETED_FIELD_NUMBER: _ClassVar[int]
    FAILED_FIELD_NUMBER: _ClassVar[int]
    AVG_DURATION_MS_FIELD_NUMBER: _ClassVar[int]
    in_flight: int
    completed: int
    failed: int
    avg_duration_ms: float
    def __init__(self, in_flight: _Optional[int] = ..., completed: _Optional[int] = ..., failed: _Optional[int] = ..., avg_duration_ms: _Optional[float] = ...) -> None: ...

class HealthRequest(_message.Message):
    __slots__ = ()
    def __init__(self) -> None: ...

class HealthResponse(_message.Message):
    __slots__ = ("ok", "warm_pool_ready", "stats")
    OK_FIELD_NUMBER: _ClassVar[int]
    WARM_POOL_READY_FIELD_NUMBER: _ClassVar[int]
    STATS_FIELD_NUMBER: _ClassVar[int]
    ok: bool
    warm_pool_ready: bool
    stats: WorkerStats
    def __init__(self, ok: _Optional[bool] = ..., warm_pool_ready: _Optional[bool] = ..., stats: _Optional[_Union[WorkerStats, _Mapping]] = ...) -> None: ...
