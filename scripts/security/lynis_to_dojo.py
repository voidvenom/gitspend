#!/usr/bin/env python3
"""Convert a Lynis report (.dat) into DefectDojo Generic Findings Import JSON."""

from __future__ import annotations

import argparse
import hashlib
import json
import sys
from datetime import datetime, timezone
from pathlib import Path

HIGH_PRIORITY_PREFIXES = (
    "SSH-",
    "AUTH-",
    "FIRE-",
    "NETW-",
    "KRNL-",
    "CRYP-",
    "PKGS-",
    "FILE-",
    "MACF-",
    "MALW-",
    "TOOL-",
)


def parse_lynis_record(raw_value: str) -> tuple[str, str, str, str]:
    """Parse a pipe-delimited Lynis warning/suggestion value into (test_id, desc, details, solution)."""
    parts = raw_value.split("|")
    test_id = parts[0].strip() if len(parts) > 0 and parts[0].strip() else "UNKNOWN"
    desc = parts[1].strip() if len(parts) > 1 and parts[1].strip() else raw_value.strip()
    details = parts[2].strip() if len(parts) > 2 else ""
    solution = parts[3].strip() if len(parts) > 3 else ""
    return test_id, desc, details, solution


def parse_lynis_dat(path: Path) -> tuple[dict[str, str], list[str], list[str]]:
    """Read key=value metadata plus raw warning[] and suggestion[] entries from a Lynis .dat file."""
    meta: dict[str, str] = {}
    warnings: list[str] = []
    suggestions: list[str] = []

    for line in path.read_text(encoding="utf-8", errors="replace").splitlines():
        stripped = line.strip()
        if not stripped or stripped.startswith("#") or "=" not in stripped:
            continue
        key, val = stripped.split("=", 1)
        key = key.strip()
        val = val.strip()
        if key == "warning[]":
            warnings.append(val)
        elif key == "suggestion[]":
            suggestions.append(val)
        else:
            meta[key] = val

    return meta, warnings, suggestions


def suggestion_severity(test_id: str) -> str:
    """Classify Lynis suggestions as Medium for security-critical test categories, else Low."""
    upper_id = test_id.upper()
    if upper_id.startswith(HIGH_PRIORITY_PREFIXES):
        return "Medium"
    return "Low"


def build_finding(
    kind: str,
    raw_entry: str,
    target_label: str,
    scan_date: str,
    meta: dict[str, str],
) -> dict[str, object]:
    """Build a strict DefectDojo Generic Findings Import finding object."""
    test_id, desc, details, solution = parse_lynis_record(raw_entry)
    severity = "High" if kind == "warning" else suggestion_severity(test_id)

    os_name = meta.get("os_fullname") or meta.get("os_name") or "unknown"
    os_version = meta.get("os_version", "").strip()
    kernel = (
        meta.get("os_kernel_version_full")
        or meta.get("os_kernel_version")
        or meta.get("linux_kernel_release")
        or meta.get("kernel_version")
        or "unknown"
    )
    hardening_index = meta.get("hardening_index", "unknown")
    lynis_ver = meta.get("lynis_version", "unknown")

    if details and details != "-":
        title = f"[Lynis {test_id}] {desc}: {details}"
    else:
        title = f"[Lynis {test_id}] {desc}"
    if len(title) > 500:
        title = title[:497] + "..."

    desc_lines = [
        f"Target: {target_label}",
        f"Lynis Type: {kind}",
        f"Test ID: {test_id}",
        f"OS: {os_name} {os_version}".strip(),
        f"Kernel: {kernel}",
        f"Lynis Version: {lynis_ver}",
        f"Hardening Index: {hardening_index}/100",
        "",
        f"Summary: {desc}",
    ]
    if details and details != "-":
        desc_lines.extend(["", f"Details: {details}"])

    mitigation = solution if solution and solution != "-" else f"Inspect and remediate check {test_id}: sudo lynis show details {test_id}"
    category = test_id.split("-", 1)[0].lower() if "-" in test_id else "general"
    digest = hashlib.sha256(f"{target_label}|{kind}|{test_id}|{desc}|{details}".encode("utf-8")).hexdigest()[:12]

    return {
        "title": title,
        "date": scan_date,
        "severity": severity,
        "description": "\n".join(desc_lines),
        "mitigation": mitigation,
        "active": True,
        "verified": False,
        "tags": ["lynis", target_label, category],
        "unique_id_from_tool": f"lynis-{target_label}-{test_id}-{digest}",
        "vuln_id_from_tool": test_id,
    }


def main() -> int:
    parser = argparse.ArgumentParser(description="Convert Lynis .dat report to DefectDojo Generic Findings JSON.")
    parser.add_argument("input", type=Path, help="Path to Lynis report (.dat)")
    parser.add_argument("--out", type=Path, required=True, help="Output DefectDojo JSON path")
    parser.add_argument("--target-label", default="oracle-vps", help="Target label tag (default: oracle-vps)")
    parser.add_argument(
        "--date",
        default=datetime.now(timezone.utc).strftime("%Y-%m-%d"),
        help="Scan date in YYYY-MM-DD (default: today UTC)",
    )
    args = parser.parse_args()

    if not args.input.is_file():
        print(f"error: input Lynis report not found: {args.input}", file=sys.stderr)
        return 1

    meta, warnings, suggestions = parse_lynis_dat(args.input)
    findings: list[dict[str, object]] = []
    counts = {"High": 0, "Medium": 0, "Low": 0}

    for entry in warnings:
        f = build_finding("warning", entry, args.target_label, args.date, meta)
        counts[str(f["severity"])] += 1
        findings.append(f)

    for entry in suggestions:
        f = build_finding("suggestion", entry, args.target_label, args.date, meta)
        counts[str(f["severity"])] += 1
        findings.append(f)

    args.out.parent.mkdir(parents=True, exist_ok=True)
    args.out.write_text(json.dumps({"findings": findings}, indent=2) + "\n", encoding="utf-8")

    summary = {
        "hardening_index": int(meta["hardening_index"]) if meta.get("hardening_index", "").isdigit() else meta.get("hardening_index", ""),
        "lynis_version": meta.get("lynis_version", ""),
        "os": f"{meta.get('os_fullname', '')} {meta.get('os_version', '')}".strip(),
        "kernel_version": (
            meta.get("os_kernel_version_full")
            or meta.get("os_kernel_version")
            or meta.get("linux_kernel_release")
            or meta.get("kernel_version")
            or ""
        ),
        "lynis_tests_done": int(meta["lynis_tests_done"]) if meta.get("lynis_tests_done", "").isdigit() else meta.get("lynis_tests_done", ""),
        "warnings_count": len(warnings),
        "suggestions_count": len(suggestions),
        "high": counts["High"],
        "medium": counts["Medium"],
        "low": counts["Low"],
        "output_path": str(args.out),
    }
    print(json.dumps(summary, indent=2))
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
