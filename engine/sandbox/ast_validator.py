"""Static AST validator and look-ahead bias linter for user strategy code."""

from __future__ import annotations

import argparse
import ast
import hashlib
import json
import re
import symtable
import sys
from dataclasses import dataclass
from pathlib import Path
from typing import Any

import jsonschema

from .rules import (
    FORBIDDEN_CALL_NAMES,
    RULES,
    RULES_VERSION,
    VALIDATION_RESULT_SCHEMA,
    Diagnostic,
    Rule,
    ValidationContext,
)

_NOQA_RE = re.compile(r"#\s*noqa\s*:\s*([A-Za-z0-9_,\s-]+)", re.IGNORECASE)


@dataclass(frozen=True, slots=True)
class ValidationResult:
    """Structured result returned by RuleEngine.run / validate_source."""

    rules_version: str
    valid: bool
    diagnostics: list[Diagnostic]
    stats: dict[str, int]

    def to_dict(self) -> dict[str, Any]:
        return {
            "rules_version": self.rules_version,
            "valid": self.valid,
            "diagnostics": [d.to_dict() for d in self.diagnostics],
            "stats": dict(self.stats),
        }

    def to_json(self, indent: int | None = 2) -> str:
        return json.dumps(self.to_dict(), indent=indent)


def _parse_noqa_map(lines: list[str]) -> dict[int, set[str]]:
    noqa_map: dict[int, set[str]] = {}
    for idx, line in enumerate(lines, start=1):
        match = _NOQA_RE.search(line)
        if not match:
            continue
        raw_ids = match.group(1)
        # Allow optional justification after `--` or `#`
        raw_ids = raw_ids.split("--", 1)[0].split("#", 1)[0]
        ids = {tok.strip().upper() for tok in raw_ids.split(",") if tok.strip()}
        if ids:
            noqa_map[idx] = ids
    return noqa_map


def _analyze_tree(
    tree: ast.Module,
) -> tuple[dict[str, int], dict[int, ast.AST], dict[str, str], dict[str, str]]:
    """Compute node/depth/statement stats, parent map, and alias tables iteratively."""
    nodes = 0
    max_depth = 0
    statements = 0
    parent_map: dict[int, ast.AST] = {}
    import_aliases: dict[str, str] = {}
    name_aliases: dict[str, str] = {}

    stack: list[tuple[ast.AST, int]] = [(tree, 0)]
    while stack:
        node, depth = stack.pop()
        nodes += 1
        if depth > max_depth:
            max_depth = depth
        if isinstance(node, ast.stmt):
            statements += 1

        if isinstance(node, ast.Import):
            for alias in node.names:
                local = alias.asname or alias.name.split(".")[0]
                import_aliases[local] = alias.name
        elif isinstance(node, ast.ImportFrom) and node.module:
            for alias in node.names:
                local = alias.asname or alias.name
                import_aliases[local] = f"{node.module}.{alias.name}"
        elif isinstance(node, ast.Assign) and isinstance(node.value, ast.Name):
            if node.value.id in FORBIDDEN_CALL_NAMES or node.value.id == "__import__":
                for tgt in node.targets:
                    if isinstance(tgt, ast.Name):
                        name_aliases[tgt.id] = node.value.id

        for child in ast.iter_child_nodes(node):
            parent_map[id(child)] = node
            stack.append((child, depth + 1))

    stats = {"nodes": nodes, "depth": max_depth, "statements": statements}
    return stats, parent_map, import_aliases, name_aliases


class RuleEngine:
    """Declarative AST rule engine that evaluates all registered rules."""

    def __init__(self, rules: tuple[Rule, ...] = RULES) -> None:
        self.rules = rules

    def run(self, source: str) -> ValidationResult:
        lines = source.splitlines()
        noqa_map = _parse_noqa_map(lines)

        try:
            tree = ast.parse(source, filename="<strategy>")
        except SyntaxError as exc:
            diag = Diagnostic(
                rule_id="SYNTAX_ERROR",
                severity="error",
                line=max(1, exc.lineno or 1),
                col=max(0, (exc.offset - 1) if exc.offset else 0),
                message=f"SyntaxError: {exc.msg}",
                suggestion="Fix the Python syntax error before submitting.",
            )
            return ValidationResult(
                rules_version=RULES_VERSION,
                valid=False,
                diagnostics=[diag],
                stats={"nodes": 0, "depth": 0, "statements": 0},
            )
        except (RecursionError, ValueError) as exc:
            diag = Diagnostic(
                rule_id="SYNTAX_ERROR",
                severity="error",
                line=1,
                col=0,
                message=f"Parse failure: {exc}",
                suggestion="Simplify or sanitize the source code.",
            )
            return ValidationResult(
                rules_version=RULES_VERSION,
                valid=False,
                diagnostics=[diag],
                stats={"nodes": 0, "depth": 0, "statements": 0},
            )

        try:
            st_root: symtable.SymbolTable | None = symtable.symtable(
                source, "<strategy>", "exec"
            )
        except Exception:
            st_root = None

        stats, parent_map, import_aliases, name_aliases = _analyze_tree(tree)
        ctx = ValidationContext(
            source=source,
            lines=lines,
            tree=tree,
            symtable_root=st_root,
            stats=stats,
            noqa_map=noqa_map,
            import_aliases=import_aliases,
            name_aliases=name_aliases,
            parent_map=parent_map,
        )

        raw_diagnostics: list[Diagnostic] = []
        for rule in self.rules:
            raw_diagnostics.extend(rule.matcher(ctx, rule))

        processed: list[Diagnostic] = []
        for d in raw_diagnostics:
            line_noqa = noqa_map.get(d.line)
            if line_noqa and d.rule_id in line_noqa and d.severity == "error":
                processed.append(
                    Diagnostic(
                        rule_id=d.rule_id,
                        severity="warning",
                        line=d.line,
                        col=d.col,
                        message=f"{d.message} (downgraded via noqa)",
                        suggestion=d.suggestion,
                    )
                )
            else:
                processed.append(d)

        processed.sort(key=lambda d: (d.line, d.col, d.rule_id))
        valid = not any(d.severity == "error" for d in processed)

        return ValidationResult(
            rules_version=RULES_VERSION,
            valid=valid,
            diagnostics=processed,
            stats=stats,
        )


_DEFAULT_ENGINE = RuleEngine()


def validate_source(source: str) -> ValidationResult:
    """Validate strategy source code using the default RuleEngine."""
    return _DEFAULT_ENGINE.run(source)


def validate_file(path: str | Path) -> ValidationResult:
    """Read a Python strategy file from disk and validate it statically."""
    content = Path(path).read_text(encoding="utf-8")
    return validate_source(content)


def normalized_ast_hash(source: str) -> str:
    """Return SHA-256 of a comment-, docstring-, and whitespace-normalized AST."""
    tree = ast.parse(source)
    for node in ast.walk(tree):
        if isinstance(
            node, (ast.Module, ast.ClassDef, ast.FunctionDef, ast.AsyncFunctionDef)
        ):
            if (
                node.body
                and isinstance(node.body[0], ast.Expr)
                and isinstance(node.body[0].value, ast.Constant)
                and isinstance(node.body[0].value.value, str)
            ):
                node.body = node.body[1:]
    dumped = ast.dump(tree, include_attributes=False)
    return hashlib.sha256(dumped.encode("utf-8")).hexdigest()


def validate_output_schema(payload: dict[str, Any]) -> None:
    """Validate serialized ValidationResult against VALIDATION_RESULT_SCHEMA."""
    jsonschema.validate(instance=payload, schema=VALIDATION_RESULT_SCHEMA)


def _format_human(result: ValidationResult, file_path: str) -> str:
    header = (
        f"{file_path}: {'VALID' if result.valid else 'INVALID'} "
        f"(rules v{result.rules_version}, {len(result.diagnostics)} diagnostics)"
    )
    if not result.diagnostics:
        return header
    lines = [header]
    for d in result.diagnostics:
        lines.append(
            f"  {file_path}:{d.line}:{d.col}: [{d.severity.upper()}] "
            f"{d.rule_id} - {d.message}"
        )
    return "\n".join(lines)


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(
        prog="python -m engine.sandbox.ast_validator",
        description="Static AST & look-ahead bias validator for Strategy Street.",
    )
    parser.add_argument("path", help="Path to the Python strategy file to validate.")
    parser.add_argument(
        "--json",
        action="store_true",
        dest="as_json",
        help="Emit machine-readable JSON output.",
    )
    parser.add_argument(
        "--with-hash",
        action="store_true",
        dest="with_hash",
        help="Include normalized ast_hash in JSON output.",
    )
    args = parser.parse_args(argv)

    target = Path(args.path)
    if not target.is_file():
        err_msg = f"File not found: {target}"
        if args.as_json:
            print(json.dumps({"error": err_msg}))
        else:
            print(err_msg, file=sys.stderr)
        return 2

    source = target.read_text(encoding="utf-8")
    result = validate_source(source)
    if args.as_json:
        if args.with_hash:
            payload = result.to_dict()
            try:
                payload["ast_hash"] = normalized_ast_hash(source)
            except SyntaxError:
                payload["ast_hash"] = ""
            print(json.dumps(payload, indent=2))
        else:
            print(result.to_json())
    else:
        print(_format_human(result, str(target)))

    return 0 if result.valid else 1


if __name__ == "__main__":
    raise SystemExit(main())
