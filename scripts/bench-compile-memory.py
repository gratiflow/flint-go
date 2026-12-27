#!/usr/bin/env python3
"""Measure Go compiler/linker peak RSS, compile duration, and symbol bloat for Flint."""

from __future__ import annotations

import argparse
from collections import defaultdict
import json
import os
from pathlib import Path
import platform
import re
import shutil
import statistics
import subprocess
import sys
import tempfile
import time

REPO_ROOT = Path(__file__).resolve().parent.parent
STORE_TYPE_RE = re.compile(r"internal/laravelmodel\.\(\*store\[([^\]]+)\]\)\.")
MACOS_RSS_RE = re.compile(r"^\s*(\d+)\s+maximum resident set size\s*$", re.MULTILINE)
LINUX_RSS_RE = re.compile(r"^\s*Maximum resident set size \(kbytes\):\s*(\d+)\s*$", re.MULTILINE)


def run_toolexec(log_path: str, cmd: list[str]) -> int:
    if not cmd:
        return 2
    tool_name = os.path.basename(cmd[0])
    is_version_probe = "-V=full" in cmd[1:] or "-V" in cmd[1:]
    if tool_name not in ("compile", "link") or is_version_probe:
        return subprocess.call(cmd)

    pkg = ""
    out_path = ""
    for i, arg in enumerate(cmd[1:], start=1):
        if arg == "-p" and i + 1 < len(cmd):
            pkg = cmd[i + 1]
        elif arg == "-o" and i + 1 < len(cmd):
            out_path = cmd[i + 1]

    system = platform.system().lower()
    time_flag = "-l" if system == "darwin" else "-v"
    timed_cmd = ["/usr/bin/time", time_flag, *cmd]
    started = time.perf_counter()
    proc = subprocess.run(timed_cmd, stderr=subprocess.PIPE, text=True, check=False)
    elapsed = time.perf_counter() - started

    stderr_text = proc.stderr or ""
    rss_mib = 0.0
    if system == "darwin":
        m = MACOS_RSS_RE.search(stderr_text)
        if m:
            rss_mib = int(m.group(1)) / (1024.0 * 1024.0)
    else:
        m = LINUX_RSS_RE.search(stderr_text)
        if m:
            rss_mib = int(m.group(1)) / 1024.0

    # Forward real compiler/linker errors if the command failed.
    if proc.returncode != 0 and stderr_text:
        sys.stderr.write(stderr_text)

    entry = {
        "tool": tool_name,
        "pkg": pkg,
        "output": out_path,
        "rss_mib": round(rss_mib, 2),
        "wall_s": round(elapsed, 4),
        "exit_code": proc.returncode,
    }
    with open(log_path, "a", encoding="utf-8") as fh:
        fh.write(json.dumps(entry) + "\n")
    return proc.returncode


def git_sha() -> str:
    proc = subprocess.run(
        ["git", "rev-parse", "--short=12", "HEAD"],
        cwd=REPO_ROOT,
        capture_output=True,
        text=True,
        check=False,
    )
    return proc.stdout.strip() or "unknown"


def go_version(go_bin: str) -> str:
    proc = subprocess.run([go_bin, "version"], capture_output=True, text=True, check=True)
    return proc.stdout.strip()


def root_go_versions() -> tuple[str, str]:
    root_gomod = (REPO_ROOT / "go.mod").read_text(encoding="utf-8")
    go_directive = "1.27.5"
    laravel_ver = ""
    for line in root_gomod.splitlines():
        stripped = line.strip()
        if stripped.startswith("go "):
            go_directive = stripped.split()[1]
        elif stripped.startswith("go.laravel.com "):
            laravel_ver = stripped.split()[1]
    return go_directive, laravel_ver


def host_metadata(go_bin: str) -> dict[str, object]:
    env_proc = subprocess.run(
        [go_bin, "env", "GOOS", "GOARCH", "GOMODCACHE"],
        capture_output=True,
        text=True,
        check=True,
    )
    lines = [line.strip() for line in env_proc.stdout.splitlines()]
    _, laravel_ver = root_go_versions()
    return {
        "sha": git_sha(),
        "go": go_version(go_bin),
        "go_laravel": laravel_ver,
        "goos": lines[0] if len(lines) > 0 else "",
        "goarch": lines[1] if len(lines) > 1 else "",
        "gomodcache": lines[2] if len(lines) > 2 else "",
        "cpus": os.cpu_count() or 1,
        "platform": platform.platform(),
    }


def invalidate_gocache_exports(go_bin: str, workdir: Path, env: dict[str, str], pkgs: list[str]) -> None:
    proc = subprocess.run(
        [go_bin, "list", "-export", "-f", "{{.Export}}", *pkgs],
        cwd=workdir,
        env=env,
        capture_output=True,
        text=True,
        check=True,
    )
    gocache = Path(env["GOCACHE"])
    output_ids: set[str] = set()
    for line in proc.stdout.splitlines():
        path = line.strip()
        if not path:
            continue
        p = Path(path)
        if p.exists():
            p.unlink()
        if p.name.endswith("-d"):
            output_ids.add(p.name[:-2])
    if not output_ids or not gocache.exists():
        return
    needles = [oid.encode("ascii") for oid in output_ids]
    for entry in gocache.rglob("*-a"):
        try:
            data = entry.read_bytes()
        except OSError:
            continue
        if any(needle in data for needle in needles):
            try:
                entry.unlink()
            except OSError:
                pass


def inspect_archives_nm(go_bin: str, archive_paths: list[Path], env: dict[str, str]) -> dict[str, object]:
    archive_bytes = 0
    total_text = 0
    laravelmodel_text = 0
    laravel_model_text = 0
    laravel_pagination_text = 0
    store_types: set[str] = set()
    for archive_path in archive_paths:
        if not archive_path.exists():
            continue
        archive_bytes += archive_path.stat().st_size
        proc = subprocess.run(
            [go_bin, "tool", "nm", "-size", str(archive_path)],
            env=env,
            capture_output=True,
            text=True,
            check=True,
        )
        for line in proc.stdout.splitlines():
            parts = line.split()
            if len(parts) < 4:
                continue
            sym_type = parts[2]
            if sym_type not in ("T", "t"):
                continue
            name = " ".join(parts[3:])
            total_text += 1
            if "internal/laravelmodel." in name:
                laravelmodel_text += 1
                m = STORE_TYPE_RE.search(name)
                if m and not m.group(1).startswith("go.shape."):
                    store_types.add(m.group(1))
            elif "go.laravel.com/model." in name:
                laravel_model_text += 1
            elif "go.laravel.com/pagination." in name:
                laravel_pagination_text += 1
    return {
        "archive_mib": round(archive_bytes / (1024.0 * 1024.0), 2),
        "total_text": total_text,
        "laravelmodel_text": laravelmodel_text,
        "laravel_model_text": laravel_model_text,
        "laravel_pagination_text": laravel_pagination_text,
        "store_types": sorted(store_types),
        "store_type_count": len(store_types),
    }


def summarize_runs(runs: list[dict[str, object]]) -> dict[str, object]:
    def med(key: str) -> float:
        vals = [float(r[key]) for r in runs]
        return round(statistics.median(vals), 2)

    def mx(key: str) -> float:
        vals = [float(r[key]) for r in runs]
        return round(max(vals), 2)

    return {
        "runs": runs,
        "median_compile_rss_mib": med("compile_peak_rss_mib"),
        "max_compile_rss_mib": mx("compile_peak_rss_mib"),
        "median_link_rss_mib": med("link_rss_mib"),
        "max_link_rss_mib": mx("link_rss_mib"),
        "median_compile_wall_s": med("compile_wall_s"),
        "median_total_wall_s": med("total_wall_s"),
        "archive_mib": runs[-1]["archive_mib"],
        "binary_mib": runs[-1]["binary_mib"],
        "nm": runs[-1]["nm"],
    }


def run_build_measurement(
    go_bin: str,
    workdir: Path,
    build_target: str,
    expected_compile_pkgs: set[str],
    nm_pkgs: list[str],
    env: dict[str, str],
    tmp_dir: Path,
    extra_build_flags: list[str],
    run_idx: int,
) -> dict[str, object]:
    log_path = tmp_dir / f"toolexec-{run_idx}.jsonl"
    if log_path.exists():
        log_path.unlink()
    out_bin = tmp_dir / f"bin-{run_idx}"
    if out_bin.exists():
        out_bin.unlink()

    toolexec = f"{sys.executable} -B {Path(__file__).resolve()} --toolexec-log {log_path}"
    cmd = [
        go_bin,
        "build",
        f"-toolexec={toolexec}",
        *extra_build_flags,
        "-o",
        str(out_bin),
        build_target,
    ]
    started = time.perf_counter()
    proc = subprocess.run(cmd, cwd=workdir, env=env, capture_output=True, text=True, check=False)
    total_wall = time.perf_counter() - started
    if proc.returncode != 0:
        raise RuntimeError(f"go build failed ({proc.returncode}) in {workdir}:\n{proc.stderr}\n{proc.stdout}")

    events = [json.loads(line) for line in log_path.read_text(encoding="utf-8").splitlines() if line.strip()]
    compiled_pkgs = {e["pkg"] for e in events if e["tool"] == "compile"}
    missing = expected_compile_pkgs - compiled_pkgs
    if missing:
        raise RuntimeError(
            f"cache hit detected: expected cmd/compile for {sorted(missing)}, saw {sorted(compiled_pkgs)}"
        )

    target_compiles = [e for e in events if e["tool"] == "compile" and e["pkg"] in expected_compile_pkgs]
    all_compiles = [e for e in events if e["tool"] == "compile"]
    links = [e for e in events if e["tool"] == "link"]

    compile_peak_rss = max((float(e["rss_mib"]) for e in target_compiles), default=0.0)
    compile_wall = sum(float(e["wall_s"]) for e in target_compiles)
    link_rss = max((float(e["rss_mib"]) for e in links), default=0.0)
    binary_mib = round(out_bin.stat().st_size / (1024.0 * 1024.0), 2) if out_bin.exists() else 0.0

    # Locate the compiled .a archives via go list -export.
    export_proc = subprocess.run(
        [go_bin, "list", "-export", "-f", "{{.Export}}", *nm_pkgs],
        cwd=workdir,
        env=env,
        capture_output=True,
        text=True,
        check=True,
    )
    archive_paths = [Path(line.strip()) for line in export_proc.stdout.splitlines() if line.strip()]
    nm = inspect_archives_nm(go_bin, archive_paths, env)

    return {
        "run": run_idx,
        "compile_peak_rss_mib": round(compile_peak_rss, 2),
        "compile_invocations": len(all_compiles),
        "compile_wall_s": round(compile_wall, 3),
        "link_rss_mib": round(link_rss, 2),
        "total_wall_s": round(total_wall, 3),
        "archive_mib": nm["archive_mib"],
        "binary_mib": binary_mib,
        "nm": nm,
    }


def benchmark_starter(
    go_bin: str,
    runs: int,
    tmp_root: Path,
    base_env: dict[str, str],
    extra_build_flags: list[str],
    label: str,
) -> dict[str, object]:
    starter_dir = REPO_ROOT / "examples" / "starter"
    run_tmp = tmp_root / f"starter-{label}"
    run_tmp.mkdir(parents=True, exist_ok=True)
    # Warm dependencies once into the isolated GOCACHE.
    warmup_bin = run_tmp / "warmup"
    subprocess.run(
        [go_bin, "build", *extra_build_flags, "-o", str(warmup_bin), "."],
        cwd=starter_dir,
        env=base_env,
        check=True,
    )
    warmup_bin.unlink(missing_ok=True)

    bootstrap_pkg = "github.com/gratiflow/flint-go/examples/starter/bootstrap"
    results = []
    for i in range(1, runs + 1):
        invalidate_gocache_exports(go_bin, starter_dir, base_env, ["./bootstrap", "."])
        res = run_build_measurement(
            go_bin=go_bin,
            workdir=starter_dir,
            build_target=".",
            expected_compile_pkgs={bootstrap_pkg},
            nm_pkgs=["./bootstrap"],
            env=base_env,
            tmp_dir=run_tmp,
            extra_build_flags=extra_build_flags,
            run_idx=i,
        )
        results.append(res)
    summary = summarize_runs(results)
    summary["scenario"] = label
    summary["kind"] = "starter"
    summary["flags"] = extra_build_flags
    return summary


def generate_synthetic_module(
    mod_dir: Path,
    model_count: int,
    with_actions_repeaters: bool,
    split_size: int,
    duplicate_type: bool,
) -> tuple[list[str], list[str]]:
    """Generate a realistic Flint consumer module using root go.mod dependency versions."""
    root_gomod = (REPO_ROOT / "go.mod").read_text(encoding="utf-8")
    go_directive, _ = root_go_versions()
    req_lines = []
    in_req = False
    for line in root_gomod.splitlines():
        stripped = line.strip()
        if stripped.startswith("require ("):
            in_req = True
            req_lines.append(line)
            continue
        if in_req:
            req_lines.append(line)
            if stripped == ")":
                in_req = False
    go_mod = "\n".join([
        "module example.com/flintbench",
        "",
        f"go {go_directive}",
        "",
        "require github.com/gratiflow/flint-go v0.0.0",
        "",
        *req_lines,
        "",
        f"replace github.com/gratiflow/flint-go => {REPO_ROOT}",
        "",
    ])
    (mod_dir / "go.mod").write_text(go_mod, encoding="utf-8")
    shutil.copy2(REPO_ROOT / "go.sum", mod_dir / "go.sum")

    groups: list[list[int]] = []
    if split_size > 0:
        for start in range(0, model_count, split_size):
            groups.append(list(range(start + 1, min(model_count, start + split_size) + 1)))
    else:
        groups.append(list(range(1, model_count + 1)))

    pkg_imports: list[tuple[str, str]] = []
    target_pkgs: list[str] = []

    for g_idx, indices in enumerate(groups, start=1):
        pkg_name = "admin" if len(groups) == 1 else f"domain{g_idx}"
        pkg_rel = pkg_name
        pkg_dir = mod_dir / pkg_rel
        pkg_dir.mkdir(parents=True, exist_ok=True)
        pkg_import = f"example.com/flintbench/{pkg_rel}"
        pkg_imports.append((pkg_name, pkg_import))
        target_pkgs.append(pkg_import)

        uses_excel = any(i % 5 == 1 for i in indices) and not duplicate_type
        uses_ops = uses_excel
        uses_history = any(i % 3 == 1 for i in indices) and not duplicate_type

        lines = [
            f"package {pkg_name}",
            "",
            "import (",
            '\t"context"',
        ]
        if uses_excel:
            lines.append('\texcel "github.com/assurrussa/laravel-go-excel"')
        lines += [
            '\t"go.laravel.com/model"',
            '\t"github.com/gratiflow/flint-go"',
            '\t"github.com/gratiflow/flint-go/crud"',
        ]
        if uses_history:
            lines.append('\t"github.com/gratiflow/flint-go/history"')
        if uses_ops:
            lines.append('\t"github.com/gratiflow/flint-go/operations"')
        lines += [
            '\t"github.com/gratiflow/flint-go/resource"',
            '\t"github.com/gratiflow/flint-go/resource/fields"',
            ")",
            "",
        ]

        if duplicate_type:
            lines += [
                "type SharedRecord struct {",
                '\tID       int64  `db:"id"`',
                '\tTitle    string `db:"title"`',
                '\tStatus   string `db:"status"`',
                '\tRevision int64  `db:"revision"`',
                "}",
                'func (SharedRecord) TableName() string { return "shared_records" }',
                "",
            ]
        else:
            for i in indices:
                lines += [
                    f"type Item{i} struct {{",
                    '\tID       int64  `db:"id"`',
                    '\tTitle    string `db:"title"`',
                    '\tCode     string `db:"code"`',
                    '\tStatus   string `db:"status"`',
                    '\tAmount   int64  `db:"amount"`',
                    '\tRevision int64  `db:"revision"`',
                    f"\t_        [{i}]byte",
                ]
                if with_actions_repeaters and g_idx == 1 and i <= 2:
                    lines.append(f'\tLines    []ItemLine{i} `model:"has_many,foreign_key=item_id"`')
                lines += [
                    "}",
                    f'func (Item{i}) TableName() string {{ return "items_{i}" }}',
                    "",
                ]
                if with_actions_repeaters and g_idx == 1 and i <= 2:
                    lines += [
                        f"type ItemLine{i} struct {{",
                        '\tID       int64  `db:"id"`',
                        '\tItemID   int64  `db:"item_id"`',
                        '\tLabel    string `db:"label"`',
                        '\tQty      int64  `db:"qty"`',
                        '\tPosition int64  `db:"position"`',
                        '\tRevision int64  `db:"revision"`',
                        f"\t_        [{i + 64}]byte",
                        "}",
                        f'func (ItemLine{i}) TableName() string {{ return "item_lines_{i}" }}',
                        "",
                    ]

        if with_actions_repeaters and g_idx == 1:
            for a_idx in range(1, 11):
                lines += [
                    f"type ActionInput{a_idx} struct {{",
                    '\tReason string `db:"reason"`',
                    '\tNote   string `db:"note"`',
                    '\tUrgent bool   `db:"urgent"`',
                    f"\t_      [{a_idx + 128}]byte",
                    "}",
                    "",
                ]

        lines += ["func Register() []flint.Registration {", "\treturn []flint.Registration{"]
        for i in indices:
            model_type = "SharedRecord" if duplicate_type else f"Item{i}"
            lines += [
                f"\t\tflint.Model[{model_type}](flint.Resource[{model_type}]{{",
                f'\t\t\tKey:   "item-{i}",',
                f'\t\t\tTitle: "Item {i}",',
                '\t\t\tConcurrency: flint.Concurrency{RevisionColumn: "revision"},',
                "\t\t\tFields: []flint.Field{",
                '\t\t\t\tfields.Integer("id", "ID"),',
                '\t\t\t\tfields.Text("title", "Title", fields.Editable(), fields.Required(), fields.Searchable(), fields.Sortable()),',
                '\t\t\t\tfields.Select("status", "Status", []resource.Choice{{Value: "draft", Label: "Draft"}, {Value: "live", Label: "Live"}}, fields.Editable(), fields.Filterable()),',
            ]
            if not duplicate_type:
                lines += [
                    '\t\t\t\tfields.Text("code", "Code", fields.Editable()),',
                    '\t\t\t\tfields.Integer("amount", "Amount", fields.Editable()),',
                ]
            lines += [
                "\t\t\t},",
                f"\t\t\tScope: func(_ context.Context, q *model.Builder[{model_type}]) *model.Builder[{model_type}] {{ return q }},",
                f"\t\t\tAuthorize: func(context.Context, resource.Operation, *{model_type}) error {{ return nil }},",
                f'\t\t\tFilters: []crud.Option[{model_type}]{{crud.WithFilters(crud.Exact[{model_type}]("status"))}},',
            ]
            if not duplicate_type:
                action_lines = [
                    f'\t\t\t\tflint.Action[{model_type}]("archive", "Archive").',
                    f"\t\t\t\t\tAuthorize(func(context.Context, {model_type}) error {{ return nil }}).",
                    '\t\t\t\t\tWrites("status").',
                    f'\t\t\t\t\tHandle(func(context.Context, {model_type}) (map[string]any, error) {{ return map[string]any{{"status": "draft"}}, nil }}),',
                ]
                if with_actions_repeaters and g_idx == 1 and i <= 10:
                    action_lines += [
                        f'\t\t\t\tflint.FormAction[{model_type}, ActionInput{i}]("review-{i}", "Review {i}").',
                        f"\t\t\t\t\tAuthorize(func(context.Context, {model_type}) error {{ return nil }}).",
                        '\t\t\t\t\tFields(fields.Text("reason", "Reason", fields.Required()), fields.Text("note", "Note"), fields.Boolean("urgent", "Urgent")).',
                        '\t\t\t\t\tWrites("status").',
                        f'\t\t\t\t\tHandle(func(_ context.Context, _ {model_type}, in ActionInput{i}) (map[string]any, error) {{ return map[string]any{{"status": in.Reason}}, nil }}),',
                    ]
                lines += ["\t\t\tActions: []flint.RecordAction[" + model_type + "]{", *action_lines, "\t\t\t},"]
                if with_actions_repeaters and g_idx == 1 and i <= 2:
                    lines += [
                        f"\t\t\tRepeaters: []flint.Group[{model_type}]{{",
                        f'\t\t\t\tflint.Repeater[{model_type}, ItemLine{i}]("lines", "Lines").',
                        '\t\t\t\t\tRevision("revision").Reorderable("position").',
                        f"\t\t\t\t\tAuthorize(func(context.Context, resource.Operation, {model_type}, *ItemLine{i}) error {{ return nil }}).",
                        '\t\t\t\t\tFields(fields.Text("label", "Label", fields.Editable(), fields.Required()), fields.Integer("qty", "Qty", fields.Editable())),',
                        "\t\t\t},",
                    ]
                if i % 3 == 1:
                    lines.append(f'\t\t\tHistory: history.For[{model_type}]().Fields("title", "status"),')
                if i % 5 == 1:
                    lines.append(
                        f'\t\t\tExport: operations.Export[{model_type}]().Fields("id", "title", "status").Formats(excel.CSV),'
                    )
                    lines.append(
                        f'\t\t\tImport: operations.Import[{model_type}]().Fields("code", "title", "status").MatchBy("code").AllowCreate(),'
                    )
            lines.append("\t\t}),")
        lines += ["\t}", "}", ""]
        (pkg_dir / "register.go").write_text("\n".join(lines), encoding="utf-8")

    main_lines = [
        "package main",
        "",
        "import (",
        '\t"fmt"',
        '\t"github.com/gratiflow/flint-go"',
    ]
    for pkg_name, pkg_import in pkg_imports:
        main_lines.append(f'\t{pkg_name} "{pkg_import}"')
    main_lines += [
        ")",
        "",
        "func main() {",
        "\tvar regs []flint.Registration",
    ]
    for pkg_name, _ in pkg_imports:
        main_lines.append(f"\tregs = append(regs, {pkg_name}.Register()...)")
    main_lines += [
        "\tfmt.Println(len(regs))",
        "}",
        "",
    ]
    (mod_dir / "main.go").write_text("\n".join(main_lines), encoding="utf-8")
    nm_pkgs = [f"./{pkg_name}" for pkg_name, _ in pkg_imports]
    return target_pkgs, nm_pkgs


def benchmark_synthetic(
    go_bin: str,
    runs: int,
    tmp_root: Path,
    base_env: dict[str, str],
    label: str,
    model_count: int,
    with_actions_repeaters: bool,
    split_size: int,
    duplicate_type: bool,
    extra_build_flags: list[str],
) -> dict[str, object]:
    mod_dir = tmp_root / f"synth-{label}"
    mod_dir.mkdir(parents=True, exist_ok=True)
    target_pkgs, nm_pkgs = generate_synthetic_module(
        mod_dir=mod_dir,
        model_count=model_count,
        with_actions_repeaters=with_actions_repeaters,
        split_size=split_size,
        duplicate_type=duplicate_type,
    )
    # Warm dependencies once into the isolated GOCACHE.
    warmup_bin = mod_dir / "warmup"
    subprocess.run(
        [go_bin, "build", *extra_build_flags, "-o", str(warmup_bin), "."],
        cwd=mod_dir,
        env=base_env,
        check=True,
    )
    warmup_bin.unlink(missing_ok=True)

    run_tmp = tmp_root / f"run-{label}"
    run_tmp.mkdir(parents=True, exist_ok=True)
    results = []
    for i in range(1, runs + 1):
        for pkg in target_pkgs:
            rel = pkg.removeprefix("example.com/flintbench/")
            pkg_name = Path(rel).name
            (mod_dir / rel / "bench_nonce_gen.go").write_text(
                f"package {pkg_name}\n\nconst benchNonce = {i}\n",
                encoding="utf-8",
            )
        res = run_build_measurement(
            go_bin=go_bin,
            workdir=mod_dir,
            build_target=".",
            expected_compile_pkgs=set(target_pkgs),
            nm_pkgs=nm_pkgs,
            env=base_env,
            tmp_dir=run_tmp,
            extra_build_flags=extra_build_flags,
            run_idx=i,
        )
        results.append(res)
    summary = summarize_runs(results)
    summary["scenario"] = label
    summary["kind"] = "synthetic"
    summary["models"] = model_count
    summary["split_size"] = split_size
    summary["with_actions_repeaters"] = with_actions_repeaters
    summary["duplicate_type"] = duplicate_type
    summary["flags"] = extra_build_flags
    return summary


def format_markdown(report: dict[str, object], baseline: dict[str, object] | None = None) -> str:
    meta = report["meta"]
    lines = [
        "# Flint Compile Memory Benchmark",
        "",
        f"- Commit: `{meta['sha']}`",
        f"- Go: `{meta['go']}` (`{meta['goos']}/{meta['goarch']}`, {meta['cpus']} CPUs)",
        f"- Laravel Go: `{meta.get('go_laravel', 'unknown')}`",
        f"- Runs per scenario: `{report['runs']}`",
        "",
    ]
    if baseline:
        bmeta = baseline.get("meta", {})
        diffs = [
            f"{k}: `{bmeta.get(k)}` vs `{meta.get(k)}`"
            for k in ("go", "goos", "goarch", "go_laravel")
            if bmeta.get(k) and meta.get(k) and bmeta.get(k) != meta.get(k)
        ]
        if diffs:
            lines += [f"> Warning: baseline metadata differs ({', '.join(diffs)}).", ""]
    base_by_name = {}
    if baseline:
        for item in baseline.get("results", []):
            base_by_name[item["scenario"]] = item

    if baseline:
        lines += [
            "| Scenario | Compile RSS (MiB) | Delta | Compile (s) | Archive (MiB) | `laravelmodel` TEXT | `store[T]` types |",
            "|---|---:|---:|---:|---:|---:|---:|",
        ]
    else:
        lines += [
            "| Scenario | Compile RSS (MiB) | Link RSS (MiB) | Compile (s) | Archive (MiB) | `laravelmodel` TEXT | `store[T]` types |",
            "|---|---:|---:|---:|---:|---:|---:|",
        ]

    for item in report["results"]:
        nm = item["nm"]
        name = item["scenario"]
        rss = item["median_compile_rss_mib"]
        if baseline and name in base_by_name:
            old = base_by_name[name]
            old_rss = old["median_compile_rss_mib"]
            delta_pct = ((rss - old_rss) / old_rss * 100.0) if old_rss else 0.0
            old_sym = old["nm"]["laravelmodel_text"]
            sym_delta = nm["laravelmodel_text"] - old_sym
            lines.append(
                f"| `{name}` | {old_rss:.1f} → **{rss:.1f}** | {delta_pct:+.1f}% | "
                f"{old['median_compile_wall_s']:.2f} → {item['median_compile_wall_s']:.2f} | "
                f"{old['archive_mib']:.1f} → {item['archive_mib']:.1f} | "
                f"{old_sym} → {nm['laravelmodel_text']} ({sym_delta:+d}) | "
                f"{old['nm']['store_type_count']} → {nm['store_type_count']} |"
            )
        elif baseline:
            lines.append(
                f"| `{name}` | **{rss:.1f}** (max {item['max_compile_rss_mib']:.1f}) | "
                f"n/a | {item['median_compile_wall_s']:.2f} | "
                f"{item['archive_mib']:.1f} | {nm['laravelmodel_text']} / {nm['total_text']} | "
                f"{nm['store_type_count']} |"
            )
        else:
            lines.append(
                f"| `{name}` | **{rss:.1f}** (max {item['max_compile_rss_mib']:.1f}) | "
                f"{item['median_link_rss_mib']:.1f} | {item['median_compile_wall_s']:.2f} | "
                f"{item['archive_mib']:.1f} | {nm['laravelmodel_text']} / {nm['total_text']} | "
                f"{nm['store_type_count']} |"
            )
    return "\n".join(lines) + "\n"


def main() -> int:
    parser = argparse.ArgumentParser(description="Benchmark Flint Go compilation RSS and symbol counts.")
    parser.add_argument("--toolexec-log", help=argparse.SUPPRESS)
    parser.add_argument("--runs", type=int, default=3, help="Measured runs per scenario (default: 3).")
    parser.add_argument(
        "--models",
        default="1,10,22",
        help="Comma-separated synthetic model counts (default: 1,10,22).",
    )
    parser.add_argument(
        "--scenarios",
        default="starter,synthetic",
        help="Comma-separated scenario groups: starter,synthetic (default: starter,synthetic).",
    )
    parser.add_argument("--go", dest="go_bin", default=os.environ.get("GO", "go"))
    parser.add_argument("--out", help="Write full JSON report to path.")
    parser.add_argument("--md", help="Write Markdown summary to path.")
    parser.add_argument("--compare", help="Compare against a baseline JSON report.")
    args, remainder = parser.parse_known_args()

    if args.toolexec_log:
        if remainder and remainder[0] == "--":
            remainder = remainder[1:]
        return run_toolexec(args.toolexec_log, remainder)

    if args.runs < 1:
        raise SystemExit("--runs must be >= 1")

    selected = {s.strip() for s in args.scenarios.split(",") if s.strip()}
    model_counts = [int(x.strip()) for x in args.models.split(",") if x.strip()]

    baseline = None
    if args.compare:
        baseline = json.loads(Path(args.compare).read_text(encoding="utf-8"))

    results: list[dict[str, object]] = []
    with tempfile.TemporaryDirectory(prefix="flint-compile-bench.") as tmp:
        tmp_root = Path(tmp)
        gocache = tmp_root / "gocache"
        gocache.mkdir()

        base_env = os.environ.copy()
        base_env["GOCACHE"] = str(gocache)
        base_env["CGO_ENABLED"] = "0"
        base_env["GOWORK"] = "off"

        if "starter" in selected:
            print("Running starter (default)...", file=sys.stderr, flush=True)
            results.append(benchmark_starter(args.go_bin, args.runs, tmp_root, base_env, [], "starter_default"))

        if "synthetic" in selected:
            for count in model_counts:
                print(f"Running synthetic single_pkg_{count}...", file=sys.stderr, flush=True)
                results.append(
                    benchmark_synthetic(
                        args.go_bin, args.runs, tmp_root, base_env,
                        f"synth_single_{count}", count, False, 0, False, [],
                    )
                )
            max_models = max(model_counts)
            if max_models >= 10:
                print(f"Running synthetic actions_repeaters_{max_models}...", file=sys.stderr, flush=True)
                results.append(
                    benchmark_synthetic(
                        args.go_bin, args.runs, tmp_root, base_env,
                        f"synth_actions_repeaters_{max_models}", max_models, True, 0, False, [],
                    )
                )
                print(f"Running synthetic split5_p1_{max_models}...", file=sys.stderr, flush=True)
                results.append(
                    benchmark_synthetic(
                        args.go_bin, args.runs, tmp_root, base_env,
                        f"synth_split5_p1_{max_models}", max_models, False, 5, False, ["-p=1"],
                    )
                )
                print("Running synthetic duplicate_type_10...", file=sys.stderr, flush=True)
                results.append(
                    benchmark_synthetic(
                        args.go_bin, args.runs, tmp_root, base_env,
                        "synth_duplicate_10", 10, False, 0, True, [],
                    )
                )

    report = {
        "meta": host_metadata(args.go_bin),
        "runs": args.runs,
        "results": results,
    }
    md = format_markdown(report, baseline)
    if args.out:
        out_path = Path(args.out)
        out_path.parent.mkdir(parents=True, exist_ok=True)
        out_path.write_text(json.dumps(report, indent=2) + "\n", encoding="utf-8")
    if args.md:
        md_path = Path(args.md)
        md_path.parent.mkdir(parents=True, exist_ok=True)
        md_path.write_text(md, encoding="utf-8")
    sys.stdout.write(md)
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
