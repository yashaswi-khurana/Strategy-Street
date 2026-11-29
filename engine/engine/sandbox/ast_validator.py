"""CLI entrypoint shim for `python -m engine.sandbox.ast_validator`."""

from sandbox.ast_validator import main

if __name__ == "__main__":
    raise SystemExit(main())
