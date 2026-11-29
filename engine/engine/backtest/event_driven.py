"""CLI shim for `python -m engine.backtest.event_driven`."""

from backtest.event_driven import main

if __name__ == "__main__":
    raise SystemExit(main())
