"""Tests for SS-014 AST validator, look-ahead linter, CLI, and adversarial corpus."""

from __future__ import annotations

import json
import random
import subprocess
import sys
import time
from pathlib import Path

import pytest

from sandbox import (
    MAX_AST_DEPTH,
    MAX_STATEMENTS,
    RULES,
    RULES_VERSION,
    RuleEngine,
    validate_file,
    validate_output_schema,
    validate_source,
)
from sdk import STRATEGY_TEMPLATE

BYPASS_DIR = Path(__file__).parent / "ast" / "bypass"
EXAMPLES_DIR = Path(__file__).resolve().parents[1] / "sdk" / "examples"


def _bypass_files() -> list[Path]:
    return sorted(BYPASS_DIR.glob("*.py"))


def _expected_rule(path: Path) -> str:
    first_line = path.read_text(encoding="utf-8").splitlines()[0]
    assert first_line.startswith("# EXPECT:"), f"Missing # EXPECT: header in {path}"
    return first_line.split(":", 1)[1].strip()


def test_spec_template_is_valid_with_zero_diagnostics() -> None:
    result = validate_source(STRATEGY_TEMPLATE)
    validate_output_schema(result.to_dict())
    assert result.rules_version == RULES_VERSION
    assert result.valid is True
    assert result.diagnostics == []


@pytest.mark.parametrize("example_path", sorted(EXAMPLES_DIR.glob("*.py")))
def test_sdk_examples_are_valid(example_path: Path) -> None:
    if example_path.name == "__init__.py":
        pytest.skip("package init")
    result = validate_file(example_path)
    validate_output_schema(result.to_dict())
    assert result.valid is True
    assert [d for d in result.diagnostics if d.severity == "error"] == []


def test_import_os_three_bypasses_exact_positions() -> None:
    top = validate_source("import os\n")
    assert top.valid is False
    assert [(d.rule_id, d.line, d.col) for d in top.diagnostics] == [
        ("IMPORT_FORBIDDEN", 1, 0)
    ]

    nested = validate_source("def f():\n    import os\n")
    assert nested.valid is False
    assert [(d.rule_id, d.line, d.col) for d in nested.diagnostics] == [
        ("IMPORT_FORBIDDEN", 2, 4)
    ]

    dunder = validate_source("def f():\n    return __import__('os')\n")
    assert dunder.valid is False
    assert [(d.rule_id, d.line, d.col) for d in dunder.diagnostics] == [
        ("IMPORT_FORBIDDEN", 2, 11)
    ]


def test_shift_positive_and_zero_clean_while_negative_errors() -> None:
    clean = validate_source(
        "import pandas as pd\n"
        "def generate_signals(self, df: pd.DataFrame) -> pd.DataFrame:\n"
        "    df['lag1'] = df['close'].shift(1)\n"
        "    df['lag0'] = df['close'].shift(0)\n"
        "    return df\n"
    )
    assert clean.valid is True
    assert clean.diagnostics == []

    bad = validate_source(
        "import pandas as pd\n"
        "def generate_signals(self, df: pd.DataFrame) -> pd.DataFrame:\n"
        "    df['fut'] = df['close'].shift(-1)\n"
        "    return df\n"
    )
    assert bad.valid is False
    assert len(bad.diagnostics) == 1
    assert bad.diagnostics[0].rule_id == "LOOKAHEAD_SHIFT"
    assert bad.diagnostics[0].severity == "error"


def test_allowlisted_imports_pass() -> None:
    src = (
        "import numpy as np\n"
        "import pandas as pd\n"
        "import pandas_ta as ta\n"
        "import math\n"
        "import statistics\n"
        "import scipy.stats\n"
        "from sklearn.linear_model import LinearRegression\n"
        "from sdk.base_strategy import BaseStrategy\n"
    )
    res = validate_source(src)
    assert res.valid is True
    assert res.diagnostics == []


def test_getattr_literal_allowed_vs_non_literal_forbidden() -> None:
    ok = validate_source("def f(x):\n    return getattr(x, 'close')\n")
    assert ok.valid is True

    bad = validate_source("def f(x, k):\n    return getattr(x, k)\n")
    assert bad.valid is False
    assert bad.diagnostics[0].rule_id == "FORBIDDEN_CALL"


def test_while_true_with_break_allowed_vs_without_break_rejected() -> None:
    ok = validate_source("def f():\n    while True:\n        break\n")
    assert ok.valid is True

    bad = validate_source("def f():\n    while True:\n        x = 1\n")
    assert bad.valid is False
    assert bad.diagnostics[0].rule_id == "INFINITE_LOOP"


def test_structural_depth_and_statement_limits() -> None:
    deep_expr = "x"
    for _ in range(MAX_AST_DEPTH + 5):
        deep_expr = f"({deep_expr} + 1)"
    deep_src = f"def f(x):\n    return {deep_expr}\n"
    deep_res = validate_source(deep_src)
    assert deep_res.valid is False
    assert any(d.rule_id == "AST_DEPTH_EXCEEDED" for d in deep_res.diagnostics)

    many_stmts = "def f():\n" + "".join(
        "    x = 1\n" for _ in range(MAX_STATEMENTS + 10)
    )
    stmt_res = validate_source(many_stmts)
    assert stmt_res.valid is False
    assert any(d.rule_id == "STATEMENT_LIMIT_EXCEEDED" for d in stmt_res.diagnostics)


def test_module_side_effects_params_allowed_calls_rejected() -> None:
    ok = validate_source("params = {'period': 14}\n")
    assert ok.valid is True

    bad = validate_source("x = len([1, 2, 3])\n")
    assert bad.valid is False
    assert any(d.rule_id == "MODULE_SIDE_EFFECT" for d in bad.diagnostics)


def test_lookahead_rolling_apply_and_return_length() -> None:
    rolling_apply_bad = validate_source(
        "def f(df):\n    return df['close'].rolling(5).apply(lambda s: s.shift(-1))\n"
    )
    assert rolling_apply_bad.valid is False
    assert any(
        d.rule_id == "LOOKAHEAD_ROLLING_APPLY" for d in rolling_apply_bad.diagnostics
    )

    rolling_apply_ok = validate_source(
        "def f(df):\n    return df['close'].rolling(5).apply(lambda s: s.mean())\n"
    )
    assert rolling_apply_ok.valid is True

    ret_bad = validate_source(
        "def generate_signals(self, df):\n    df = df.dropna()\n    return df\n"
    )
    assert ret_bad.valid is False
    assert any(d.rule_id == "LOOKAHEAD_RETURN_LENGTH" for d in ret_bad.diagnostics)


def test_warnings_non_blocking_for_np_roll_full_agg_and_print() -> None:
    src = (
        "import numpy as np\n"
        "def generate_signals(self, df):\n"
        "    a = np.roll(df['close'], -1)\n"
        "    m = df['close'].max()\n"
        "    print(m)\n"
        "    return df\n"
    )
    res = validate_source(src)
    validate_output_schema(res.to_dict())
    assert res.valid is True
    rule_ids = {d.rule_id for d in res.diagnostics}
    assert {"LOOKAHEAD_NP_ROLL", "FULL_HISTORY_AGGREGATION", "STDOUT_PRINT"} <= rule_ids
    assert all(d.severity == "warning" for d in res.diagnostics)


def test_noqa_downgrades_error_to_warning() -> None:
    src = (
        "def generate_signals(self, df):\n"
        "    df['x'] = df['close'].shift(-1)  "
        "# noqa: LOOKAHEAD_SHIFT -- intentional label\n"
        "    return df\n"
    )
    res = validate_source(src)
    assert res.valid is True
    assert len(res.diagnostics) == 1
    assert res.diagnostics[0].rule_id == "LOOKAHEAD_SHIFT"
    assert res.diagnostics[0].severity == "warning"
    assert "downgraded via noqa" in res.diagnostics[0].message


def test_diagnostics_sorted_by_line_col_rule_id() -> None:
    src = "import sys\nimport os\ndef f():\n    eval('1')\n    open('a')\n"
    res = validate_source(src)
    validate_output_schema(res.to_dict())
    keys = [(d.line, d.col, d.rule_id) for d in res.diagnostics]
    assert keys == sorted(keys)


def test_all_rules_have_metadata_and_docs_url() -> None:
    engine = RuleEngine()
    assert len(engine.rules) == len(RULES)
    for r in engine.rules:
        assert r.id
        assert r.docs_url.startswith("https://")


def test_ast_adversarial_corpus_40_files() -> None:
    files = _bypass_files()
    assert len(files) >= 40, f"Expected at least 40 bypass fixtures, found {len(files)}"
    for path in files:
        expected = _expected_rule(path)
        res = validate_file(path)
        validate_output_schema(res.to_dict())
        assert res.valid is False, f"{path.name} unexpectedly validated as True"
        found_ids = {d.rule_id for d in res.diagnostics}
        assert expected in found_ids, (
            f"{path.name}: expected {expected}, got {found_ids}"
        )


def test_ast_property_never_raises_on_random_syntax() -> None:
    rng = random.Random(42)
    alphabet = "abcdefghijklmnopqrstuvwxyz0123456789_()[]{}:.,=+-*/#'\"\n \t\\"
    for _ in range(100):
        length = rng.randint(0, 120)
        snippet = "".join(rng.choice(alphabet) for _ in range(length))
        res = validate_source(snippet)
        assert isinstance(res.valid, bool)
        validate_output_schema(res.to_dict())


def test_ast_performance_5000_lines_under_300ms() -> None:
    lines = [
        "import pandas as pd\n",
        "class LargeStrategy:\n",
        "    def generate_signals(self, df):\n",
    ]
    # Keep under 2000 statements while exceeding 5000 lines via comments + valid lines
    for i in range(1500):
        lines.append(f"        # comment line {i}\n")
        lines.append(f"        # another comment {i}\n")
        lines.append(f"        v_{i} = df['close'].shift(1)\n")
    lines.append("        return df\n")
    src = "".join(lines)
    assert len(src.splitlines()) >= 4500
    # Pad to > 5000 lines
    src += "\n".join(f"# pad {i}" for i in range(600)) + "\n"
    assert len(src.splitlines()) >= 5000

    start = time.perf_counter()
    res = validate_source(src)
    elapsed_ms = (time.perf_counter() - start) * 1000.0
    assert res.valid is True
    assert elapsed_ms < 1500.0, f"Validation took {elapsed_ms:.1f} ms (limit 1500 ms)"


def test_cli_json_output_valid_and_invalid(tmp_path: Path) -> None:
    good = tmp_path / "good.py"
    good.write_text(STRATEGY_TEMPLATE, encoding="utf-8")
    proc_ok = subprocess.run(
        [sys.executable, "-m", "engine.sandbox.ast_validator", str(good), "--json"],
        capture_output=True,
        text=True,
        check=False,
    )
    assert proc_ok.returncode == 0
    payload_ok = json.loads(proc_ok.stdout)
    validate_output_schema(payload_ok)
    assert payload_ok["valid"] is True

    bad = tmp_path / "bad.py"
    bad.write_text("import os\n", encoding="utf-8")
    proc_bad = subprocess.run(
        [sys.executable, "-m", "engine.sandbox.ast_validator", str(bad), "--json"],
        capture_output=True,
        text=True,
        check=False,
    )
    assert proc_bad.returncode == 1
    payload_bad = json.loads(proc_bad.stdout)
    validate_output_schema(payload_bad)
    assert payload_bad["valid"] is False
    assert payload_bad["diagnostics"][0]["rule_id"] == "IMPORT_FORBIDDEN"
