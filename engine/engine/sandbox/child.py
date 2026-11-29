"""Child shim entrypoint for `python -m engine.sandbox.child`."""

from sandbox.child import main

if __name__ == "__main__":
    raise SystemExit(main())
