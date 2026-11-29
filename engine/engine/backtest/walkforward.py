"""CLI shim for `python -m engine.backtest.walkforward`."""

from backtest.walkforward import main

if __name__ == "__main__":
    raise SystemExit(main())
