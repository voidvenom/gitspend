#!/usr/bin/env python3
"""Import Trivy and Lynis-converted JSON reports into DefectDojo via API v2."""

from __future__ import annotations

import argparse
import json
import os
import sys
import urllib.error
import urllib.request
import uuid
from datetime import datetime, timezone
from pathlib import Path

ALLOWED_GENERIC_FIELDS = {
    "title",
    "date",
    "severity",
    "description",
    "mitigation",
    "impact",
    "references",
    "cwe",
    "cve",
    "cvssv3",
    "cvssv3_score",
    "active",
    "verified",
    "false_p",
    "duplicate",
    "out_of_scope",
    "mitigated",
    "endpoints",
    "components",
    "tags",
    "unique_id_from_tool",
    "vuln_id_from_tool",
    "file_path",
    "line",
    "static_finding",
    "dynamic_finding",
    "steps_to_reproduce",
    "severity_justification",
}


def resolve_token(token_file: Path) -> str:
    """Resolve DefectDojo API v2 token from environment variables or a local chmod-600 token file."""
    for env_name in ("DEFECTDOJO_API_TOKEN", "DD_API_KEY"):
        val = os.environ.get(env_name, "").strip()
        if val:
            return val
    if token_file.is_file():
        return token_file.read_text(encoding="utf-8").strip()
    return ""


def validate_trivy_json(path: Path) -> dict[str, object]:
    """Validate Trivy JSON report structure and summarize counts."""
    data = json.loads(path.read_text(encoding="utf-8"))
    if not isinstance(data, dict) or ("Results" not in data and "SchemaVersion" not in data):
        raise ValueError(f"{path} does not look like a Trivy JSON report")

    vulns = 0
    secrets = 0
    misconfigs = 0
    for result in data.get("Results") or []:
        if not isinstance(result, dict):
            continue
        vulns += len(result.get("Vulnerabilities") or [])
        secrets += len(result.get("Secrets") or [])
        misconfigs += len(result.get("Misconfigurations") or [])

    return {
        "path": str(path),
        "scan_type": "Trivy Scan",
        "results_count": len(data.get("Results") or []),
        "vulnerabilities": vulns,
        "secrets": secrets,
        "misconfigurations": misconfigs,
    }


def validate_generic_json(path: Path) -> dict[str, object]:
    """Validate DefectDojo Generic Findings Import JSON schema strictly."""
    data = json.loads(path.read_text(encoding="utf-8"))
    findings = data.get("findings") if isinstance(data, dict) else None
    if not isinstance(findings, list):
        raise ValueError(f"{path} missing top-level 'findings' list")

    severities = {"High": 0, "Medium": 0, "Low": 0}
    for idx, finding in enumerate(findings):
        if not isinstance(finding, dict):
            raise ValueError(f"{path}: findings[{idx}] must be an object")
        disallowed = set(finding.keys()) - ALLOWED_GENERIC_FIELDS
        if disallowed:
            raise ValueError(f"{path}: findings[{idx}] contains disallowed keys: {sorted(disallowed)}")
        sev = str(finding.get("severity", ""))
        if sev in severities:
            severities[sev] += 1

    return {
        "path": str(path),
        "scan_type": "Generic Findings Import",
        "findings_count": len(findings),
        "severities": severities,
    }


def encode_multipart(fields: dict[str, str], file_field: str, file_path: Path) -> tuple[bytes, str]:
    """Encode multipart/form-data payload using Python stdlib only."""
    boundary = f"----GitSpendDojo{uuid.uuid4().hex}"
    chunks: list[bytes] = []

    for name, value in fields.items():
        chunks.append(f"--{boundary}\r\n".encode("utf-8"))
        chunks.append(f'Content-Disposition: form-data; name="{name}"\r\n\r\n'.encode("utf-8"))
        chunks.append(f"{value}\r\n".encode("utf-8"))

    file_bytes = file_path.read_bytes()
    chunks.append(f"--{boundary}\r\n".encode("utf-8"))
    chunks.append(
        f'Content-Disposition: form-data; name="{file_field}"; filename="{file_path.name}"\r\n'
        "Content-Type: application/json\r\n\r\n".encode("utf-8")
    )
    chunks.append(file_bytes)
    chunks.append(f"\r\n--{boundary}--\r\n".encode("utf-8"))

    return b"".join(chunks), f"multipart/form-data; boundary={boundary}"


def check_reachability(base_url: str) -> dict[str, object]:
    """Verify local DefectDojo web/API reachability without modifying state."""
    url = base_url.rstrip("/") + "/api/v2/"
    req = urllib.request.Request(url, method="GET")
    try:
        with urllib.request.urlopen(req, timeout=10) as resp:
            return {"url": url, "reachable": True, "http_status": resp.status}
    except urllib.error.HTTPError as err:
        return {"url": url, "reachable": True, "http_status": err.code}
    except urllib.error.URLError as err:
        return {"url": url, "reachable": False, "error": str(err.reason)}
    except (TimeoutError, OSError) as err:
        return {"url": url, "reachable": False, "error": str(err)}


def upload_scan(
    base_url: str,
    token: str,
    file_path: Path,
    scan_type: str,
    engagement_name: str,
    test_title: str,
    scan_date: str,
) -> dict[str, object]:
    """Upload or reimport a scan report via DefectDojo API v2 /api/v2/reimport-scan/."""
    fields = {
        "scan_type": scan_type,
        "product_type_name": "GitSpend",
        "product_name": "gitspend",
        "engagement_name": engagement_name,
        "test_title": test_title,
        "scan_date": scan_date,
        "minimum_severity": "Info",
        "active": "true",
        "verified": "false",
        "auto_create_context": "true",
        "close_old_findings": "true",
    }
    body, content_type = encode_multipart(fields, "file", file_path)
    endpoint = base_url.rstrip("/") + "/api/v2/reimport-scan/"
    req = urllib.request.Request(
        endpoint,
        data=body,
        method="POST",
        headers={
            "Authorization": f"Token {token}",
            "Accept": "application/json",
            "Content-Type": content_type,
        },
    )

    try:
        with urllib.request.urlopen(req, timeout=30) as resp:
            payload = json.loads(resp.read().decode("utf-8", errors="replace"))
            return {
                "http_status": resp.status,
                "scan_type": scan_type,
                "engagement_name": engagement_name,
                "test_title": test_title,
                "test": payload.get("test"),
                "finding_count": payload.get("finding_count"),
                "statistics": payload.get("statistics"),
            }
    except urllib.error.HTTPError as err:
        detail = err.read().decode("utf-8", errors="replace")[:500]
        if err.code in (401, 403):
            raise RuntimeError(
                f"DefectDojo returned HTTP {err.code} for {endpoint}. "
                "Verify your API v2 key from /api/key-v2 is stored in DEFECTDOJO_API_TOKEN or ~/.config/gitspend/defectdojo.token."
            ) from err
        raise RuntimeError(f"DefectDojo import failed (HTTP {err.code}) for {scan_type}: {detail}") from err


def main() -> int:
    default_token_file = Path.home() / ".config" / "gitspend" / "defectdojo.token"
    parser = argparse.ArgumentParser(description="Import Trivy and Lynis scan outputs into DefectDojo.")
    parser.add_argument("--url", default=os.environ.get("DEFECTDOJO_URL", "http://127.0.0.1:18080"), help="DefectDojo base URL")
    parser.add_argument("--token-file", type=Path, default=default_token_file, help="Path to file containing API v2 token")
    parser.add_argument("--trivy", type=Path, help="Path to Trivy JSON report")
    parser.add_argument("--lynis", type=Path, help="Path to Lynis-converted DefectDojo Generic Findings JSON")
    parser.add_argument(
        "--date",
        default=datetime.now(timezone.utc).strftime("%Y-%m-%d"),
        help="Scan date in YYYY-MM-DD (default: today UTC)",
    )
    parser.add_argument("--dry-run", action="store_true", help="Validate inputs and reachability without uploading")
    args = parser.parse_args()

    if not args.trivy and not args.lynis:
        parser.error("at least one of --trivy or --lynis must be provided")

    jobs: list[tuple[Path, str, str, str, dict[str, object]]] = []
    if args.trivy:
        if not args.trivy.is_file():
            print(f"error: Trivy report not found: {args.trivy}", file=sys.stderr)
            return 1
        summary = validate_trivy_json(args.trivy)
        jobs.append((args.trivy, "Trivy Scan", "GitSpend Repo (Trivy)", "Trivy Filesystem Scan", summary))

    if args.lynis:
        if not args.lynis.is_file():
            print(f"error: Lynis DefectDojo JSON not found: {args.lynis}", file=sys.stderr)
            return 1
        summary = validate_generic_json(args.lynis)
        jobs.append((args.lynis, "Generic Findings Import", "Oracle VPS Hardening (Lynis)", "Lynis System Audit", summary))

    reachability = check_reachability(args.url)
    if args.dry_run:
        print(
            json.dumps(
                {
                    "dry_run": True,
                    "defectdojo": reachability,
                    "validated": [job[4] for job in jobs],
                },
                indent=2,
            )
        )
        return 0 if reachability.get("reachable") else 1

    token = resolve_token(args.token_file)
    if not token:
        print(
            json.dumps(
                {
                    "error": "missing_api_token",
                    "message": (
                        f"No DEFECTDOJO_API_TOKEN/DD_API_KEY env var or token file at {args.token_file}. "
                        f"Copy your API v2 key from {args.url.rstrip('/')}/api/key-v2 into {args.token_file} (chmod 600)."
                    ),
                    "defectdojo": reachability,
                    "validated": [job[4] for job in jobs],
                },
                indent=2,
            ),
            file=sys.stderr,
        )
        return 2

    if not reachability.get("reachable"):
        print(f"error: DefectDojo unreachable at {args.url}: {reachability}", file=sys.stderr)
        return 1

    results = []
    for file_path, scan_type, engagement_name, test_title, _ in jobs:
        results.append(
            upload_scan(
                base_url=args.url,
                token=token,
                file_path=file_path,
                scan_type=scan_type,
                engagement_name=engagement_name,
                test_title=test_title,
                scan_date=args.date,
            )
        )

    print(json.dumps({"uploaded": results}, indent=2))
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
