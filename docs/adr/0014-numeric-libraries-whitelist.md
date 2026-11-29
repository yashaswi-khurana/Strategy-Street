# ADR 0014: Numeric Libraries Whitelist for Sandboxed Strategies

## Status
Accepted

## Context
Strategy Street allows users to author and submit Python trading strategies via the web editor. Before any strategy code is executed inside the isolated worker sandbox (SS-015), static AST analysis (SS-014) restricts imports to a curated allowlist of numeric, statistical, and SDK packages.

Two library choices required explicit architectural decisions:
1. **`pandas_ta` vs `ta`**: Which technical-analysis indicator library to expose as the primary indicator toolkit.
2. **`sklearn` (`scikit-learn`) inclusion**: Whether to permit machine-learning utilities inside user strategies given sandbox CPU/memory constraints and look-ahead risks.

## Decisions

### 1. Allowlisted Import Set (`RULES_VERSION = 1.0.0`)
The AST validator permits only:
- `numpy`
- `pandas`
- `pandas_ta`
- `math`
- `statistics`
- `scipy`
- `sklearn`
- `engine.sdk` / `sdk`
- `__future__`

All other standard-library and third-party modules (`os`, `sys`, `subprocess`, `socket`, `urllib`, `requests`, `shutil`, `importlib`, `pathlib`, `builtins`, `ctypes`, `pickle`, `marshal`, etc.) are rejected with `IMPORT_FORBIDDEN`.

### 2. `pandas_ta` over `ta`
- **`pandas_ta`** integrates directly with `pd.DataFrame` and `pd.Series` (`ta.ema(...)`, `ta.rsi(...)`, `df.ta.macd()`), matching `STRATEGY_TEMPLATE` in `engine/sdk/template.py` and providing 130+ vectorized indicators with minimal boilerplate.
- **`ta`** (`bukosabino/ta`) uses class-based wrappers (`RSIIndicator(...).rsi()`) that are more verbose and less idiomatic in vectorized strategy templates.
- Both libraries are pure-Python/NumPy/Pandas on top of already-allowlisted primitives, so `pandas_ta` adds no new native-code attack surface beyond `numpy`/`pandas`.

### 3. Including `sklearn` (`scikit-learn`)
- **Included** in the static allowlist so quantitative users can build walk-forward regressions, scalers, PCA/clustering, or simple classifiers directly in strategies.
- **Guardrails**:
  - `sklearn` is still subject to static look-ahead rules (e.g. `FULL_HISTORY_AGGREGATION` warnings, no negative shifts) and runtime CPU/memory limits in SS-015.
  - Model serialization modules (`pickle`, `joblib` direct imports) remain **excluded** from the allowlist to prevent arbitrary deserialization gadgets.

## Consequences

### Positive
- Clear, auditable import boundary enforced before code execution.
- Alignment with `STRATEGY_TEMPLATE` (`import pandas_ta as ta`).
- Quantitative strategies can use `scipy` and `sklearn` without custom workarounds.

### Negative / Trade-offs
- Static import whitelisting alone cannot prevent runtime abuse of allowed modules (e.g. excessive memory allocation in `numpy` or `sklearn`); runtime sandboxing (SS-015) remains mandatory.
- Any future library additions require bumping `RULES_VERSION` so existing strategy versions record which allowlist validated them.
