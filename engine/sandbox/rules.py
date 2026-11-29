"""Declarative AST & look-ahead bias rule table for Strategy Street."""

from __future__ import annotations

import ast
import symtable
from dataclasses import dataclass, field
from typing import Any, Callable, Literal

RULES_VERSION: str = "1.0.0"

Severity = Literal["error", "warning"]
RuleCategory = Literal["imports", "names", "structure", "lookahead"]

MAX_AST_DEPTH: int = 40
MAX_STATEMENTS: int = 2000

DOCS_BASE_URL: str = "https://docs.strategystreet.internal/validator"

ALLOWED_IMPORTS: frozenset[str] = frozenset(
    {
        "__future__",
        "numpy",
        "pandas",
        "pandas_ta",
        "math",
        "statistics",
        "scipy",
        "sklearn",
        "engine.sdk",
        "sdk",
    }
)

FORBIDDEN_CALL_NAMES: frozenset[str] = frozenset(
    {
        "open",
        "eval",
        "exec",
        "compile",
        "globals",
        "locals",
        "vars",
        "input",
        "breakpoint",
        "setattr",
        "delattr",
        "memoryview",
    }
)

FORBIDDEN_DUNDERS: frozenset[str] = frozenset(
    {
        "__class__",
        "__globals__",
        "__subclasses__",
        "__bases__",
        "__mro__",
        "__builtins__",
        "__dict__",
        "__code__",
        "__closure__",
        "__func__",
        "__self__",
        "__wrapped__",
        "__reduce__",
        "__reduce_ex__",
        "__getattribute__",
        "__setattr__",
        "__delattr__",
        "__loader__",
        "__spec__",
        "__import__",
        "__init_subclass__",
    }
)

FULL_HISTORY_AGG_METHODS: frozenset[str] = frozenset(
    {"max", "min", "mean", "median", "std", "var", "quantile", "sum", "rank"}
)

LENGTH_MUTATING_METHODS: frozenset[str] = frozenset(
    {
        "dropna",
        "head",
        "tail",
        "sample",
        "drop_duplicates",
        "query",
        "nlargest",
        "nsmallest",
    }
)

VALIDATION_RESULT_SCHEMA: dict[str, Any] = {
    "$schema": "https://json-schema.org/draft/2020-12/schema",
    "type": "object",
    "required": ["rules_version", "valid", "diagnostics", "stats"],
    "additionalProperties": False,
    "properties": {
        "rules_version": {"type": "string", "minLength": 1},
        "valid": {"type": "boolean"},
        "diagnostics": {
            "type": "array",
            "items": {
                "type": "object",
                "required": [
                    "rule_id",
                    "severity",
                    "line",
                    "col",
                    "message",
                    "suggestion",
                ],
                "additionalProperties": False,
                "properties": {
                    "rule_id": {"type": "string", "minLength": 1},
                    "severity": {"type": "string", "enum": ["error", "warning"]},
                    "line": {"type": "integer", "minimum": 1},
                    "col": {"type": "integer", "minimum": 0},
                    "message": {"type": "string", "minLength": 1},
                    "suggestion": {"type": "string"},
                },
            },
        },
        "stats": {
            "type": "object",
            "required": ["nodes", "depth", "statements"],
            "additionalProperties": False,
            "properties": {
                "nodes": {"type": "integer", "minimum": 0},
                "depth": {"type": "integer", "minimum": 0},
                "statements": {"type": "integer", "minimum": 0},
            },
        },
    },
}


@dataclass(frozen=True, slots=True)
class Diagnostic:
    """Single machine-readable diagnostic emitted by the AST validator."""

    rule_id: str
    severity: Severity
    line: int
    col: int
    message: str
    suggestion: str

    def to_dict(self) -> dict[str, Any]:
        return {
            "rule_id": self.rule_id,
            "severity": self.severity,
            "line": self.line,
            "col": self.col,
            "message": self.message,
            "suggestion": self.suggestion,
        }


@dataclass
class ValidationContext:
    """Precomputed context shared across all declarative rules."""

    source: str
    lines: list[str]
    tree: ast.Module
    symtable_root: symtable.SymbolTable | None
    stats: dict[str, int]
    noqa_map: dict[int, set[str]]
    import_aliases: dict[str, str] = field(default_factory=dict)
    name_aliases: dict[str, str] = field(default_factory=dict)
    parent_map: dict[int, ast.AST] = field(default_factory=dict)


RuleMatcher = Callable[[ValidationContext, "Rule"], list[Diagnostic]]


@dataclass(frozen=True, slots=True)
class Rule:
    """Declarative rule specification."""

    id: str
    severity: Severity
    category: RuleCategory
    description: str
    message: str
    suggestion: str
    docs_url: str
    matcher: RuleMatcher


def _diag(
    rule: Rule,
    node: ast.AST | None = None,
    *,
    line: int | None = None,
    col: int | None = None,
    detail: str | None = None,
) -> Diagnostic:
    resolved_line = line if line is not None else getattr(node, "lineno", 1)
    resolved_col = col if col is not None else getattr(node, "col_offset", 0)
    msg = f"{rule.message}: {detail}" if detail else rule.message
    return Diagnostic(
        rule_id=rule.id,
        severity=rule.severity,
        line=max(1, int(resolved_line)),
        col=max(0, int(resolved_col)),
        message=msg,
        suggestion=rule.suggestion,
    )


def _is_allowed_module(module_name: str) -> bool:
    for allowed in ALLOWED_IMPORTS:
        if module_name == allowed or module_name.startswith(f"{allowed}."):
            return True
    return False


def _const_number(node: ast.AST) -> float | int | None:
    if isinstance(node, ast.Constant) and isinstance(node.value, (int, float)):
        if isinstance(node.value, bool):
            return None
        return node.value
    if isinstance(node, ast.UnaryOp) and isinstance(node.op, ast.USub):
        inner = _const_number(node.operand)
        return -inner if inner is not None else None
    if isinstance(node, ast.UnaryOp) and isinstance(node.op, ast.UAdd):
        return _const_number(node.operand)
    return None


def _is_truthy_while_test(test: ast.AST) -> bool:
    if isinstance(test, ast.Constant):
        return bool(test.value)
    return False


def _has_direct_loop_exit(body: list[ast.stmt]) -> bool:
    """Return True if loop body has a direct break/return/raise."""
    stack: list[ast.AST] = list(body)
    while stack:
        node = stack.pop()
        if isinstance(node, (ast.Break, ast.Return, ast.Raise)):
            return True
        if isinstance(
            node,
            (
                ast.While,
                ast.For,
                ast.AsyncFor,
                ast.FunctionDef,
                ast.AsyncFunctionDef,
                ast.ClassDef,
            ),
        ):
            continue
        for child in ast.iter_child_nodes(node):
            stack.append(child)
    return False


def _match_import_forbidden(ctx: ValidationContext, rule: Rule) -> list[Diagnostic]:
    diagnostics: list[Diagnostic] = []
    for node in ast.walk(ctx.tree):
        if isinstance(node, ast.Import):
            for alias in node.names:
                if not _is_allowed_module(alias.name):
                    diagnostics.append(_diag(rule, node, detail=f"'{alias.name}'"))
        elif isinstance(node, ast.ImportFrom):
            if node.level and node.level > 0:
                mod = "." * node.level + (node.module or "")
                diagnostics.append(_diag(rule, node, detail=f"relative import '{mod}'"))
            elif node.module and not _is_allowed_module(node.module):
                diagnostics.append(_diag(rule, node, detail=f"'{node.module}'"))
            elif not node.module:
                diagnostics.append(_diag(rule, node, detail="empty module import"))
        elif isinstance(node, ast.Call):
            fn_name = _resolve_callable_name(node.func, ctx)
            if fn_name == "__import__":
                mod_arg = (
                    node.args[0].value
                    if node.args
                    and isinstance(node.args[0], ast.Constant)
                    and isinstance(node.args[0].value, str)
                    else "<dynamic>"
                )
                if mod_arg == "<dynamic>" or not _is_allowed_module(mod_arg):
                    diagnostics.append(
                        _diag(rule, node, detail=f"__import__('{mod_arg}')")
                    )
    return diagnostics


def _resolve_callable_name(func: ast.AST, ctx: ValidationContext) -> str | None:
    if isinstance(func, ast.Name):
        return ctx.name_aliases.get(func.id, func.id)
    if isinstance(func, ast.Attribute) and isinstance(func.value, ast.Name):
        base = ctx.import_aliases.get(func.value.id, func.value.id)
        return f"{base}.{func.attr}"
    return None


def _match_forbidden_call(ctx: ValidationContext, rule: Rule) -> list[Diagnostic]:
    diagnostics: list[Diagnostic] = []
    for node in ast.walk(ctx.tree):
        if isinstance(node, ast.Call):
            fn_name = _resolve_callable_name(node.func, ctx)
            if fn_name in FORBIDDEN_CALL_NAMES:
                diagnostics.append(_diag(rule, node, detail=f"'{fn_name}()'"))
            elif fn_name == "getattr":
                if len(node.args) < 2 or not (
                    isinstance(node.args[1], ast.Constant)
                    and isinstance(node.args[1].value, str)
                ):
                    diagnostics.append(
                        _diag(
                            rule, node, detail="'getattr()' with non-literal attribute"
                        )
                    )
                elif (
                    isinstance(node.args[1], ast.Constant)
                    and node.args[1].value in FORBIDDEN_DUNDERS
                ):
                    diagnostics.append(
                        _diag(
                            rule, node, detail=f"'getattr(..., {node.args[1].value!r})'"
                        )
                    )
            elif fn_name in (
                "builtins.eval",
                "builtins.exec",
                "builtins.open",
                "builtins.compile",
            ):
                diagnostics.append(_diag(rule, node, detail=f"'{fn_name}()'"))
        elif isinstance(node, ast.Name) and isinstance(node.ctx, ast.Load):
            if node.id in FORBIDDEN_CALL_NAMES or node.id == "__import__":
                parent = ctx.parent_map.get(id(node))
                # Avoid duplicate report if Name is directly the func of a Call
                if isinstance(parent, ast.Call) and parent.func is node:
                    continue
                diagnostics.append(
                    _diag(rule, node, detail=f"reference to '{node.id}'")
                )
    return diagnostics


def _match_dunder_access(ctx: ValidationContext, rule: Rule) -> list[Diagnostic]:
    diagnostics: list[Diagnostic] = []
    for node in ast.walk(ctx.tree):
        if isinstance(node, ast.Attribute) and node.attr in FORBIDDEN_DUNDERS:
            diagnostics.append(_diag(rule, node, detail=f"'.{node.attr}'"))
        elif isinstance(node, ast.Name) and node.id in (
            "__builtins__",
            "__loader__",
            "__spec__",
        ):
            diagnostics.append(_diag(rule, node, detail=f"'{node.id}'"))
    return diagnostics


def _match_infinite_loop(ctx: ValidationContext, rule: Rule) -> list[Diagnostic]:
    diagnostics: list[Diagnostic] = []
    for node in ast.walk(ctx.tree):
        if isinstance(node, ast.While) and _is_truthy_while_test(node.test):
            if not _has_direct_loop_exit(node.body):
                diagnostics.append(_diag(rule, node))
    return diagnostics


def _match_ast_depth(ctx: ValidationContext, rule: Rule) -> list[Diagnostic]:
    if ctx.stats["depth"] > MAX_AST_DEPTH:
        return [
            _diag(
                rule,
                line=1,
                col=0,
                detail=f"depth {ctx.stats['depth']} > {MAX_AST_DEPTH}",
            )
        ]
    return []


def _match_statement_limit(ctx: ValidationContext, rule: Rule) -> list[Diagnostic]:
    if ctx.stats["statements"] > MAX_STATEMENTS:
        return [
            _diag(
                rule,
                line=1,
                col=0,
                detail=f"{ctx.stats['statements']} statements > {MAX_STATEMENTS}",
            )
        ]
    return []


def _contains_call(node: ast.AST) -> bool:
    return any(isinstance(child, ast.Call) for child in ast.walk(node))


def _is_allowed_module_assign(stmt: ast.Assign | ast.AnnAssign) -> bool:
    targets = stmt.targets if isinstance(stmt, ast.Assign) else [stmt.target]
    if len(targets) != 1 or not isinstance(targets[0], ast.Name):
        return False
    if targets[0].id != "params":
        return False
    return stmt.value is None or not _contains_call(stmt.value)


def _match_module_side_effect(ctx: ValidationContext, rule: Rule) -> list[Diagnostic]:
    diagnostics: list[Diagnostic] = []
    for stmt in ctx.tree.body:
        if isinstance(
            stmt,
            (
                ast.Import,
                ast.ImportFrom,
                ast.ClassDef,
                ast.FunctionDef,
                ast.AsyncFunctionDef,
            ),
        ):
            continue
        if (
            isinstance(stmt, ast.Expr)
            and isinstance(stmt.value, ast.Constant)
            and isinstance(stmt.value.value, str)
        ):
            continue
        if isinstance(stmt, (ast.Assign, ast.AnnAssign)) and _is_allowed_module_assign(
            stmt
        ):
            continue
        diagnostics.append(_diag(rule, stmt, detail=type(stmt).__name__))
    return diagnostics


def _match_lookahead_shift(ctx: ValidationContext, rule: Rule) -> list[Diagnostic]:
    diagnostics: list[Diagnostic] = []
    for node in ast.walk(ctx.tree):
        if (
            isinstance(node, ast.Call)
            and isinstance(node.func, ast.Attribute)
            and node.func.attr == "shift"
        ):
            arg: ast.AST | None = node.args[0] if node.args else None
            if arg is None:
                for kw in node.keywords:
                    if kw.arg == "periods":
                        arg = kw.value
                        break
            if arg is not None:
                val = _const_number(arg)
                if val is not None and val < 0:
                    diagnostics.append(_diag(rule, node, detail=f".shift({val})"))
    return diagnostics


def _is_forward_index_expr(node: ast.AST) -> bool:
    val = _const_number(node)
    if val is not None and val < 0:
        return True
    if isinstance(node, ast.BinOp) and isinstance(node.op, ast.Add):
        right = _const_number(node.right)
        left = _const_number(node.left)
        if (right is not None and right > 0) or (left is not None and left > 0):
            return True
    if isinstance(node, ast.Slice):
        for bound in (node.lower, node.upper, node.step):
            if bound is not None:
                bval = _const_number(bound)
                if bval is not None and bval < 0:
                    return True
                if isinstance(bound, ast.BinOp) and isinstance(bound.op, ast.Add):
                    return True
    return False


def _match_lookahead_iloc(ctx: ValidationContext, rule: Rule) -> list[Diagnostic]:
    diagnostics: list[Diagnostic] = []
    for node in ast.walk(ctx.tree):
        if (
            isinstance(node, ast.Subscript)
            and isinstance(node.value, ast.Attribute)
            and node.value.attr == "iloc"
        ):
            slice_node = node.slice
            parts = (
                slice_node.elts if isinstance(slice_node, ast.Tuple) else [slice_node]
            )
            if parts and _is_forward_index_expr(parts[0]):
                diagnostics.append(_diag(rule, node))
    return diagnostics


def _match_lookahead_slice(ctx: ValidationContext, rule: Rule) -> list[Diagnostic]:
    diagnostics: list[Diagnostic] = []
    for node in ast.walk(ctx.tree):
        if isinstance(node, ast.Subscript):
            # Skip .iloc[...], handled by LOOKAHEAD_ILOC
            if isinstance(node.value, ast.Attribute) and node.value.attr == "iloc":
                continue
            if isinstance(node.slice, ast.Slice):
                step_val = (
                    _const_number(node.slice.step)
                    if node.slice.step is not None
                    else None
                )
                lower_val = (
                    _const_number(node.slice.lower)
                    if node.slice.lower is not None
                    else None
                )
                upper_val = (
                    _const_number(node.slice.upper)
                    if node.slice.upper is not None
                    else None
                )
                if (
                    (step_val is not None and step_val < 0)
                    or (lower_val is not None and lower_val < 0)
                    or (upper_val is not None and upper_val < 0)
                ):
                    diagnostics.append(_diag(rule, node))
        elif (
            isinstance(node, ast.Call)
            and isinstance(node.func, ast.Name)
            and node.func.id == "slice"
        ):
            if len(node.args) >= 3:
                step_val = _const_number(node.args[2])
                if step_val is not None and step_val < 0:
                    diagnostics.append(_diag(rule, node, detail="negative slice step"))
    return diagnostics


def _match_lookahead_tail(ctx: ValidationContext, rule: Rule) -> list[Diagnostic]:
    diagnostics: list[Diagnostic] = []
    for node in ast.walk(ctx.tree):
        if (
            isinstance(node, ast.Call)
            and isinstance(node.func, ast.Attribute)
            and node.func.attr == "tail"
        ):
            diagnostics.append(_diag(rule, node))
    return diagnostics


def _has_center_true(call: ast.Call) -> bool:
    for kw in call.keywords:
        if (
            kw.arg == "center"
            and isinstance(kw.value, ast.Constant)
            and kw.value.value is True
        ):
            return True
    return False


def _match_lookahead_rolling_center(
    ctx: ValidationContext, rule: Rule
) -> list[Diagnostic]:
    diagnostics: list[Diagnostic] = []
    for node in ast.walk(ctx.tree):
        if (
            isinstance(node, ast.Call)
            and isinstance(node.func, ast.Attribute)
            and node.func.attr == "rolling"
            and _has_center_true(node)
        ):
            diagnostics.append(_diag(rule, node))
    return diagnostics


def _match_lookahead_rolling_apply(
    ctx: ValidationContext, rule: Rule
) -> list[Diagnostic]:
    diagnostics: list[Diagnostic] = []
    for node in ast.walk(ctx.tree):
        if (
            isinstance(node, ast.Call)
            and isinstance(node.func, ast.Attribute)
            and node.func.attr == "apply"
            and isinstance(node.func.value, ast.Call)
            and isinstance(node.func.value.func, ast.Attribute)
            and node.func.value.func.attr == "rolling"
        ):
            rolling_call = node.func.value
            if _has_center_true(rolling_call):
                diagnostics.append(
                    _diag(rule, node, detail="rolling(center=True).apply(...)")
                )
                continue
            for arg in node.args:
                if isinstance(arg, ast.Lambda):
                    for sub in ast.walk(arg):
                        if (
                            isinstance(sub, ast.Call)
                            and isinstance(sub.func, ast.Attribute)
                            and sub.func.attr == "shift"
                            and sub.args
                            and (_const_number(sub.args[0]) or 0) < 0
                        ):
                            diagnostics.append(
                                _diag(
                                    rule,
                                    node,
                                    detail="future shift inside rolling().apply()",
                                )
                            )
                            break
    return diagnostics


def _is_length_mutating_expr(expr: ast.AST | None, df_param: str) -> bool:
    if expr is None:
        return False
    if isinstance(expr, ast.Call) and isinstance(expr.func, ast.Attribute):
        if expr.func.attr in LENGTH_MUTATING_METHODS:
            return True
        if expr.func.attr == "loc" or expr.func.attr == "iloc":
            return False
    if isinstance(expr, ast.Subscript):
        if isinstance(expr.value, ast.Name) and expr.value.id == df_param:
            # df[mask] / df[1:] filters rows; df["col"] selects columns
            if isinstance(expr.slice, ast.Slice):
                return True
            if isinstance(
                expr.slice, (ast.Compare, ast.BoolOp, ast.UnaryOp, ast.BinOp)
            ):
                return True
    return False


def _match_return_length_mismatch(
    ctx: ValidationContext, rule: Rule
) -> list[Diagnostic]:
    diagnostics: list[Diagnostic] = []
    for node in ast.walk(ctx.tree):
        if isinstance(node, ast.FunctionDef) and node.name == "generate_signals":
            df_param = node.args.args[1].arg if len(node.args.args) >= 2 else "df"
            mutated_df_vars: set[str] = set()
            for sub in ast.walk(node):
                if isinstance(sub, ast.Assign):
                    for tgt in sub.targets:
                        if isinstance(tgt, ast.Name) and _is_length_mutating_expr(
                            sub.value, df_param
                        ):
                            mutated_df_vars.add(tgt.id)
                elif isinstance(sub, ast.Return):
                    if _is_length_mutating_expr(sub.value, df_param):
                        diagnostics.append(_diag(rule, sub))
                    elif (
                        isinstance(sub.value, ast.Name)
                        and sub.value.id in mutated_df_vars
                    ):
                        diagnostics.append(_diag(rule, sub))
    return diagnostics


def _match_lookahead_np_roll(ctx: ValidationContext, rule: Rule) -> list[Diagnostic]:
    diagnostics: list[Diagnostic] = []
    for node in ast.walk(ctx.tree):
        if isinstance(node, ast.Call):
            fn_name = _resolve_callable_name(node.func, ctx)
            if fn_name in ("numpy.roll", "roll"):
                shift_arg: ast.AST | None = (
                    node.args[1] if len(node.args) >= 2 else None
                )
                if shift_arg is None:
                    for kw in node.keywords:
                        if kw.arg == "shift":
                            shift_arg = kw.value
                            break
                if shift_arg is not None:
                    val = _const_number(shift_arg)
                    if val is not None and val < 0:
                        diagnostics.append(
                            _diag(rule, node, detail=f"np.roll(..., {val})")
                        )
    return diagnostics


def _match_full_history_agg(ctx: ValidationContext, rule: Rule) -> list[Diagnostic]:
    diagnostics: list[Diagnostic] = []
    for node in ast.walk(ctx.tree):
        if (
            isinstance(node, ast.Call)
            and isinstance(node.func, ast.Attribute)
            and node.func.attr in FULL_HISTORY_AGG_METHODS
            and isinstance(node.func.value, ast.Subscript)
        ):
            diagnostics.append(_diag(rule, node, detail=f".{node.func.attr}()"))
    return diagnostics


def _match_stdout_print(ctx: ValidationContext, rule: Rule) -> list[Diagnostic]:
    diagnostics: list[Diagnostic] = []
    for node in ast.walk(ctx.tree):
        if isinstance(node, ast.Call):
            fn_name = _resolve_callable_name(node.func, ctx)
            if fn_name == "print":
                diagnostics.append(_diag(rule, node))
    return diagnostics


RULES: tuple[Rule, ...] = (
    Rule(
        id="IMPORT_FORBIDDEN",
        severity="error",
        category="imports",
        description="Reject imports outside the numeric/SDK allowlist.",
        message="Forbidden import",
        suggestion=(
            "Use only allowlisted libraries: numpy, pandas, pandas_ta, "
            "math, statistics, scipy, sklearn, sdk."
        ),
        docs_url=f"{DOCS_BASE_URL}#IMPORT_FORBIDDEN",
        matcher=_match_import_forbidden,
    ),
    Rule(
        id="FORBIDDEN_CALL",
        severity="error",
        category="names",
        description="Reject dangerous built-in calls, aliases, and dynamic getattr.",
        message="Forbidden builtin call or reference",
        suggestion="Remove dynamic execution, I/O, or reflection calls.",
        docs_url=f"{DOCS_BASE_URL}#FORBIDDEN_CALL",
        matcher=_match_forbidden_call,
    ),
    Rule(
        id="DUNDER_ACCESS",
        severity="error",
        category="names",
        description="Reject access to Python introspection dunder attributes.",
        message="Forbidden dunder attribute access",
        suggestion="Avoid accessing internal Python object attributes.",
        docs_url=f"{DOCS_BASE_URL}#DUNDER_ACCESS",
        matcher=_match_dunder_access,
    ),
    Rule(
        id="INFINITE_LOOP",
        severity="error",
        category="structure",
        description="Reject while-True loops without a provable exit path.",
        message="Unbounded 'while True' loop without a direct break/return",
        suggestion=(
            "Use vectorized pandas/numpy operations or include a direct break."
        ),
        docs_url=f"{DOCS_BASE_URL}#INFINITE_LOOP",
        matcher=_match_infinite_loop,
    ),
    Rule(
        id="AST_DEPTH_EXCEEDED",
        severity="error",
        category="structure",
        description="Reject excessively nested ASTs.",
        message="AST nesting depth exceeds limit",
        suggestion="Flatten deeply nested expressions or extract helper methods.",
        docs_url=f"{DOCS_BASE_URL}#AST_DEPTH_EXCEEDED",
        matcher=_match_ast_depth,
    ),
    Rule(
        id="STATEMENT_LIMIT_EXCEEDED",
        severity="error",
        category="structure",
        description="Reject oversized strategy files exceeding statement budget.",
        message="Statement count exceeds limit",
        suggestion="Simplify strategy logic to stay under 2,000 statements.",
        docs_url=f"{DOCS_BASE_URL}#STATEMENT_LIMIT_EXCEEDED",
        matcher=_match_statement_limit,
    ),
    Rule(
        id="MODULE_SIDE_EFFECT",
        severity="error",
        category="structure",
        description=(
            "Reject module-level statements outside imports, defs, and params."
        ),
        message="Module-level side effect is not allowed",
        suggestion="Move executable code inside your Strategy class methods.",
        docs_url=f"{DOCS_BASE_URL}#MODULE_SIDE_EFFECT",
        matcher=_match_module_side_effect,
    ),
    Rule(
        id="LOOKAHEAD_SHIFT",
        severity="error",
        category="lookahead",
        description="Reject negative .shift(-n) calls that peek at future bars.",
        message="Negative shift introduces look-ahead bias",
        suggestion="Use positive shift(n) for historical lag or shift(0).",
        docs_url=f"{DOCS_BASE_URL}#LOOKAHEAD_SHIFT",
        matcher=_match_lookahead_shift,
    ),
    Rule(
        id="LOOKAHEAD_ILOC",
        severity="error",
        category="lookahead",
        description="Reject negative or forward-offset .iloc indexing.",
        message="Potential look-ahead via .iloc indexing",
        suggestion=(
            "Use non-negative, non-forward .iloc offsets or rolling operations."
        ),
        docs_url=f"{DOCS_BASE_URL}#LOOKAHEAD_ILOC",
        matcher=_match_lookahead_iloc,
    ),
    Rule(
        id="LOOKAHEAD_SLICE",
        severity="error",
        category="lookahead",
        description="Reject negative slices and [::-1] reversal.",
        message="Negative slice or reversal introduces look-ahead bias",
        suggestion="Avoid reversing or negative-slicing time-series data.",
        docs_url=f"{DOCS_BASE_URL}#LOOKAHEAD_SLICE",
        matcher=_match_lookahead_slice,
    ),
    Rule(
        id="LOOKAHEAD_TAIL",
        severity="error",
        category="lookahead",
        description="Reject .tail() usage as a signal source.",
        message=".tail() accesses the end of the full dataset",
        suggestion="Use .rolling(n) instead of .tail(n) for point-in-time windows.",
        docs_url=f"{DOCS_BASE_URL}#LOOKAHEAD_TAIL",
        matcher=_match_lookahead_tail,
    ),
    Rule(
        id="LOOKAHEAD_ROLLING_CENTER",
        severity="error",
        category="lookahead",
        description="Reject rolling(center=True) which peeks at future bars.",
        message="rolling(center=True) introduces look-ahead bias",
        suggestion="Remove center=True (defaults to causal trailing window).",
        docs_url=f"{DOCS_BASE_URL}#LOOKAHEAD_ROLLING_CENTER",
        matcher=_match_lookahead_rolling_center,
    ),
    Rule(
        id="LOOKAHEAD_ROLLING_APPLY",
        severity="error",
        category="lookahead",
        description="Reject .rolling().apply() patterns that access future rows.",
        message="rolling().apply() accesses future rows",
        suggestion=(
            "Use causal rolling aggregations without center=True or negative shifts."
        ),
        docs_url=f"{DOCS_BASE_URL}#LOOKAHEAD_ROLLING_APPLY",
        matcher=_match_lookahead_rolling_apply,
    ),
    Rule(
        id="LOOKAHEAD_RETURN_LENGTH",
        severity="error",
        category="lookahead",
        description=(
            "Require generate_signals to return a DataFrame of the same length."
        ),
        message="generate_signals may return a DataFrame with altered row count",
        suggestion=(
            "Return df with all rows intact (fill NaNs instead of dropping rows)."
        ),
        docs_url=f"{DOCS_BASE_URL}#LOOKAHEAD_RETURN_LENGTH",
        matcher=_match_return_length_mismatch,
    ),
    Rule(
        id="LOOKAHEAD_NP_ROLL",
        severity="warning",
        category="lookahead",
        description="Warn on np.roll with negative shift.",
        message="np.roll with negative shift may introduce look-ahead bias",
        suggestion=(
            "Verify np.roll shift direction; prefer positive lag or pandas .shift(n)."
        ),
        docs_url=f"{DOCS_BASE_URL}#LOOKAHEAD_NP_ROLL",
        matcher=_match_lookahead_np_roll,
    ),
    Rule(
        id="FULL_HISTORY_AGGREGATION",
        severity="warning",
        category="lookahead",
        description="Warn when aggregating an entire column without rolling/expanding.",
        message="Full-history column aggregation may leak future extrema/statistics",
        suggestion="Use .expanding() or .rolling(n) for point-in-time aggregations.",
        docs_url=f"{DOCS_BASE_URL}#FULL_HISTORY_AGGREGATION",
        matcher=_match_full_history_agg,
    ),
    Rule(
        id="STDOUT_PRINT",
        severity="warning",
        category="structure",
        description="Warn on print() calls in strategy code.",
        message="print() output is captured/suppressed in sandboxed backtests",
        suggestion=(
            "Remove print() calls or use plot_overlays/plot_subcharts instead."
        ),
        docs_url=f"{DOCS_BASE_URL}#STDOUT_PRINT",
        matcher=_match_stdout_print,
    ),
)

RULE_BY_ID: dict[str, Rule] = {r.id: r for r in RULES}
