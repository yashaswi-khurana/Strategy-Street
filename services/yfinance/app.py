"""HTTP wrapper around provider.py. Called only by the Go API."""

from __future__ import annotations

import json
import os
from datetime import datetime, timezone
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from urllib.parse import parse_qs, urlparse

import provider

_ERROR_STATUS = {
    "invalid_request": 400,
    "unsupported_timeframe": 422,
    "symbol_not_found": 404,
    "upstream_rate_limited": 429,
    "upstream_unavailable": 502,
}

_TIMEFRAMES = set(provider._INTERVAL)  # noqa: SLF001 - shared mapping


def _parse_time(raw: str) -> datetime:
    value = raw.strip().replace("Z", "+00:00")
    parsed = datetime.fromisoformat(value)
    return parsed if parsed.tzinfo else parsed.replace(tzinfo=timezone.utc)


def _error(code: str, message: str) -> dict:
    return {"error": {"code": code, "message": message}}


class Handler(BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"

    def do_GET(self) -> None:  # noqa: N802 - stdlib API
        parsed = urlparse(self.path)
        if parsed.path == "/healthz":
            version = getattr(provider.yf, "__version__", "unavailable")
            self._json(200, {"status": "ok", "yfinance_version": version})
            return
        if parsed.path == "/candles":
            self._candles(parse_qs(parsed.query))
            return
        self._json(404, _error("invalid_request", "not found"))

    def _candles(self, query: dict[str, list[str]]) -> None:
        def one(name: str) -> str:
            return (query.get(name) or [""])[0].strip()

        symbol, exchange, tf = one("symbol"), one("exchange"), one("tf")
        try:
            if not symbol or not exchange:
                raise provider.ProviderError("invalid_request", "symbol and exchange are required")
            if tf not in _TIMEFRAMES:
                raise provider.ProviderError("unsupported_timeframe", tf or "missing tf")
            start = _parse_time(one("from"))
            end = _parse_time(one("to"))
            if not start < end:
                raise provider.ProviderError("invalid_request", "from must be before to")
            adjust = one("adjust").lower() not in {"0", "false"}
            result = provider.fetch_candles(symbol, exchange, tf, start, end, adjust)
        except ValueError as exc:
            self._json(400, _error("invalid_request", str(exc)))
            return
        except provider.ProviderError as exc:
            self._json(_ERROR_STATUS.get(exc.code, 502), _error(exc.code, exc.message))
            return
        except Exception as exc:  # pragma: no cover - last-resort guard
            self._json(502, _error("upstream_unavailable", str(exc)))
            return
        self._json(200, result)

    def _json(self, status: int, payload: dict) -> None:
        body = json.dumps(payload).encode("utf-8")
        self.send_response(status)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def log_message(self, *_args) -> None:  # noqa: ANN002 - stdlib API
        return


def main() -> None:
    port = int(os.getenv("YFINANCE_PORT", "9103"))
    server = ThreadingHTTPServer(("0.0.0.0", port), Handler)
    server.serve_forever()


if __name__ == "__main__":
    main()
