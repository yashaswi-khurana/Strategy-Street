"""CLI shim for `python -m engine.backtest.run`."""

from backtest.run import main

if __name__ == "__main__":
    raise SystemExit(main())
