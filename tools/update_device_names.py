#!/usr/bin/env python3
"""Sync and compile offline Android device marketing names TSV for app/src/main/assets.

Primary source:
  Google Play supported devices catalog:
  https://storage.googleapis.com/play_public/supported_devices.csv

Supplement source:
  Curated mainland-China models missing from Play certification (e.g., Huawei HarmonyOS /
  mainland-only editions) verified against manufacturer model designations.

Output format (UTF-8, Unix newlines, sorted by (MODEL_UPPER, BRAND_UPPER)):
  BRAND_UPPER<TAB>MODEL_UPPER<TAB>MARKETING_NAME
"""

from __future__ import annotations

import argparse
import collections
import csv
import io
import os
import re
import urllib.request
from pathlib import Path

PLAY_SUPPORTED_DEVICES_URL = "https://storage.googleapis.com/play_public/supported_devices.csv"

DEFAULT_OUTPUT_REL = Path("app/src/main/assets/device_marketing_names.tsv")

# Curated supplement for widely used mainland-China devices absent from Google Play CSV
# (notably Huawei post-2019 HarmonyOS/EMUI releases and selected domestic SKUs).
# Only add confirmed hardware model numbers -> official marketing names.
CHINA_SUPPLEMENT_ENTRIES: tuple[tuple[str, str, str], ...] = (
    ("HUAWEI", "NOH-AN00", "HUAWEI Mate 40 Pro"),
    ("HUAWEI", "CET-AL00", "HUAWEI Mate 50"),
    ("HUAWEI", "BRA-AL00", "HUAWEI Mate 60"),
    ("HUAWEI", "ALN-AL00", "HUAWEI Mate 60 Pro"),
    ("HUAWEI", "ALN-AL10", "HUAWEI Mate 60 Pro+"),
    ("HUAWEI", "ALN-AL80", "HUAWEI Mate 60 Pro"),
    ("HUAWEI", "CLS-AN00", "HUAWEI Mate 70"),
    ("HUAWEI", "PLR-AL00", "HUAWEI Mate 70 Pro"),
    ("HUAWEI", "PLU-AL10", "HUAWEI Mate 70 RS Ultimate Design"),
    ("HUAWEI", "ADY-AL00", "HUAWEI Pura 70"),
    ("HUAWEI", "HBN-AL00", "HUAWEI Pura 70 Pro"),
    ("HUAWEI", "HBP-AL00", "HUAWEI Pura 70 Ultra"),
    ("HUAWEI", "VDE-AL00", "HUAWEI Pura X"),
    ("HUAWEI", "ALT-AL10", "HUAWEI Mate X5"),
    ("HUAWEI", "ICL-AL10", "HUAWEI Mate X6"),
    ("HUAWEI", "ICL-LX9", "HUAWEI Mate X6"),
    ("HUAWEI", "WGR-W09", "HUAWEI MatePad Pro 12.6"),
    ("HUAWEI", "WGR-W19", "HUAWEI MatePad Pro 12.6"),
    ("HUAWEI", "WGRR-W09", "HUAWEI MatePad Pro 12.6"),
    ("ONEPLUS", "PKR110", "OnePlus Ace 5 Pro"),
)

GENERIC_MARKETING_NAMES = {
    "android",
    "android tv",
    "google tv",
    "smart tv",
    "4k smart tv",
    "4k android tv",
    "2k android tv",
    "qled tv",
    "oled tv",
    "led tv",
    "uhd tv",
    "fhd tv",
    "hd tv",
    "interactive flat panel",
    "stb",
    "ott box",
    "set top box",
    "unknown",
    "未知",
}

REGIONAL_SUFFIX_RE = re.compile(r"(?:_EEA|_US|_EU|_ROW|_RU|_TR|_IN|_WIFI|_GSM|_LTE)$", re.IGNORECASE)
PURE_CODE_RE = re.compile(r"^[A-Za-z0-9._/-]{2,}$")
SERIES_PLACEHOLDER_RE = re.compile(r"^[A-Za-z0-9\u4e00-\u9fff]{1,8}系列$")


def normalize_space(text: str) -> str:
    return re.sub(r"[\t\r\n]+", " ", re.sub(r"\s+", " ", text or "")).strip()


def normalize_brand_key(brand: str) -> str:
    # Normalize parenthetical carrier/OEM aliases slightly only by whitespace/case; keep exact brand uppercase.
    return normalize_space(brand).upper()


def normalize_model_key(model: str) -> str:
    return normalize_space(model).upper()


def is_informative_marketing_name(name: str, model: str, device: str) -> bool:
    if not name:
        return False
    lowered = name.lower()
    if lowered in GENERIC_MARKETING_NAMES:
        return False
    # Skip entries where Google Play CSV merely echoed the internal opaque model/device code.
    if PURE_CODE_RE.fullmatch(name):
        if model and lowered == model.lower():
            return False
        if device and lowered == device.lower():
            return False
    return True


def score_candidate(name: str, count: int, device: str) -> tuple[int, int, int, str]:
    score = 0
    if SERIES_PLACEHOLDER_RE.fullmatch(name):
        score -= 100
    if device and name.lower() == device.lower():
        score -= 30
    if "_" in name:
        score -= 15
    if REGIONAL_SUFFIX_RE.search(name):
        score -= 20
    if "(" in name or ")" in name:
        score -= 5
    # Prefer entries repeated more often across Play CSV SKUs, then concise readable names.
    return (score, count, -len(name), name)


def decode_csv_bytes(raw: bytes) -> str:
    if raw.startswith((b"\xff\xfe", b"\xfe\xff")):
        return raw.decode("utf-16")
    for enc in ("utf-8-sig", "utf-16-le", "utf-8"):
        try:
            return raw.decode(enc)
        except UnicodeDecodeError:
            continue
    return raw.decode("utf-8", errors="replace")


def parse_play_csv(csv_text: str) -> dict[tuple[str, str], str]:
    candidates: dict[tuple[str, str], collections.Counter[str]] = collections.defaultdict(
        collections.Counter
    )
    device_hints: dict[tuple[str, str], str] = {}

    reader = csv.DictReader(io.StringIO(csv_text))
    for row in reader:
        brand = normalize_brand_key(row.get("Retail Branding") or "")
        model = normalize_model_key(row.get("Model") or "")
        device = normalize_space(row.get("Device") or "")
        name = normalize_space(row.get("Marketing Name") or "")
        if not brand or not model:
            continue
        if not is_informative_marketing_name(name, model, device):
            continue
        key = (brand, model)
        candidates[key][name] += 1
        if key not in device_hints and device:
            device_hints[key] = device

    resolved: dict[tuple[str, str], str] = {}
    for key, counter in candidates.items():
        # Filter out pure "系列" placeholders if a more specific name exists for the same key.
        specific = {k: v for k, v in counter.items() if not SERIES_PLACEHOLDER_RE.fullmatch(k)}
        pool = specific if specific else dict(counter)
        device = device_hints.get(key, "")
        best_name = max(pool.items(), key=lambda item: score_candidate(item[0], item[1], device))[0]
        if SERIES_PLACEHOLDER_RE.fullmatch(best_name):
            # Drop placeholder-only rows rather than showing generic "A系列" over real device fallback.
            continue
        resolved[key] = best_name
    return resolved


def download_play_csv(url: str) -> bytes:
    req = urllib.request.Request(
        url,
        headers={"User-Agent": "ldq-remote-device-sync/1.0"},
    )
    with urllib.request.urlopen(req, timeout=60) as resp:
        return resp.read()


def write_tsv(entries: dict[tuple[str, str], str], out_path: Path) -> int:
    out_path.parent.mkdir(parents=True, exist_ok=True)
    sorted_items = sorted(entries.items(), key=lambda kv: (kv[0][1], kv[0][0]))
    with out_path.open("w", encoding="utf-8", newline="\n") as fh:
        for (brand, model), name in sorted_items:
            fh.write(f"{brand}\t{model}\t{name}\n")
    return len(sorted_items)


def main() -> int:
    parser = argparse.ArgumentParser(description="Generate Android offline device name TSV.")
    parser.add_argument(
        "--input",
        type=Path,
        default=None,
        help="Optional local supported_devices.csv path instead of downloading.",
    )
    parser.add_argument(
        "--output",
        type=Path,
        default=None,
        help=f"Output TSV path (default: <repo>/{DEFAULT_OUTPUT_REL.as_posix()}).",
    )
    args = parser.parse_args()

    repo_root = Path(__file__).resolve().parent.parent
    out_path = args.output or (repo_root / DEFAULT_OUTPUT_REL)

    if args.input is not None:
        raw_bytes = args.input.read_bytes()
    else:
        print(f"Downloading {PLAY_SUPPORTED_DEVICES_URL} ...")
        raw_bytes = download_play_csv(PLAY_SUPPORTED_DEVICES_URL)

    csv_text = decode_csv_bytes(raw_bytes)
    entries = parse_play_csv(csv_text)
    play_count = len(entries)

    supplement_added = 0
    for brand, model, name in CHINA_SUPPLEMENT_ENTRIES:
        key = (normalize_brand_key(brand), normalize_model_key(model))
        clean_name = normalize_space(name)
        if clean_name and key not in entries:
            entries[key] = clean_name
            supplement_added += 1

    total = write_tsv(entries, out_path)
    size_kb = out_path.stat().st_size / 1024.0
    print(
        f"Wrote {total} entries (Play CSV: {play_count}, China supplement: +{supplement_added}) "
        f"-> {out_path} ({size_kb:.1f} KiB)"
    )
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
