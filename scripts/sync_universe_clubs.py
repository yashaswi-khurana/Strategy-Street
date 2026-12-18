#!/usr/bin/env python3
"""Generate the web app's index/sector club presets from official NSE lists.

Usage: python3 scripts/sync_universe_clubs.py
Sources: nsearchives.nseindia.com and niftyindices.com constituent CSVs.
Industry clubs come from the Industry column of the NIFTY 1000 list.
"""

from __future__ import annotations

import csv
import datetime as dt
import io
import json
import pathlib
import sys
import urllib.request

NSE = "https://nsearchives.nseindia.com/content/indices/"
NI = "https://www.niftyindices.com/IndexConstituent/"

CLUBS = [
    ("nifty50", "NIFTY 50", "Broad Index", NSE + "ind_nifty50list.csv"),
    ("niftynext50", "NIFTY Next 50", "Broad Index", NSE + "ind_niftynext50list.csv"),
    ("nifty100", "NIFTY 100", "Broad Index", NSE + "ind_nifty100list.csv"),
    ("nifty200", "NIFTY 200", "Broad Index", NSE + "ind_nifty200list.csv"),
    ("nifty500", "NIFTY 500", "Broad Index", NSE + "ind_nifty500list.csv"),
    ("nifty1000", "NIFTY 1000", "Broad Index", NI + "ind_nifty1000_list.csv"),
    ("niftymidcap150", "NIFTY Midcap 150", "Broad Index", NSE + "ind_niftymidcap150list.csv"),
    ("niftysmallcap250", "NIFTY Smallcap 250", "Broad Index", NSE + "ind_niftysmallcap250list.csv"),
    ("niftymicrocap250", "NIFTY Microcap 250", "Broad Index", NSE + "ind_niftymicrocap250_list.csv"),
    ("niftytotalmarket", "NIFTY Total Market", "Broad Index", NSE + "ind_niftytotalmarket_list.csv"),
    ("niftybank", "NIFTY Bank", "Sectoral Index", NSE + "ind_niftybanklist.csv"),
    ("niftyit", "NIFTY IT", "Sectoral Index", NSE + "ind_niftyitlist.csv"),
    ("niftyauto", "NIFTY Auto", "Sectoral Index", NSE + "ind_niftyautolist.csv"),
    ("niftypharma", "NIFTY Pharma", "Sectoral Index", NSE + "ind_niftypharmalist.csv"),
    ("niftyfmcg", "NIFTY FMCG", "Sectoral Index", NSE + "ind_niftyfmcglist.csv"),
    ("niftymetal", "NIFTY Metal", "Sectoral Index", NSE + "ind_niftymetallist.csv"),
    ("niftyenergy", "NIFTY Energy", "Sectoral Index", NSE + "ind_niftyenergylist.csv"),
    ("niftyrealty", "NIFTY Realty", "Sectoral Index", NSE + "ind_niftyrealtylist.csv"),
    ("niftypsubank", "NIFTY PSU Bank", "Sectoral Index", NSE + "ind_niftypsubanklist.csv"),
    ("niftymedia", "NIFTY Media", "Sectoral Index", NSE + "ind_niftymedialist.csv"),
    ("niftyinfra", "NIFTY Infra", "Sectoral Index", NSE + "ind_niftyinfralist.csv"),
    ("niftyfinancial", "NIFTY Financial Services", "Sectoral Index", NSE + "ind_niftyfinancelist.csv"),
    ("niftyhealthcare", "NIFTY Healthcare", "Sectoral Index", NSE + "ind_niftyhealthcarelist.csv"),
    ("niftyconsumerdurables", "NIFTY Consumer Durables", "Sectoral Index", NSE + "ind_niftyconsumerdurableslist.csv"),
    ("niftyoilgas", "NIFTY Oil & Gas", "Sectoral Index", NSE + "ind_niftyoilgaslist.csv"),
]

TARGET = (
    pathlib.Path(__file__).resolve().parents[1]
    / "web/src/app/core/data/universes.generated.ts"
)


def fetch(url: str) -> list[dict[str, str]]:
    req = urllib.request.Request(url, headers={"User-Agent": "Mozilla/5.0"})
    with urllib.request.urlopen(req, timeout=45) as resp:
        text = resp.read().decode("utf-8-sig")
    return list(csv.DictReader(io.StringIO(text)))


def slug(raw: str) -> str:
    out = "".join(c.lower() if c.isalnum() else "-" for c in raw)
    return "-".join(part for part in out.split("-") if part)


def main() -> int:
    fetched: dict[str, list[tuple[str, str]]] = {}
    for club_id, _name, _cat, url in CLUBS:
        rows = fetch(url)
        items = []
        for row in rows:
            symbol = (row.get("Symbol") or "").strip().upper()
            industry = (row.get("Industry") or "").strip()
            if symbol:
                items.append((symbol, industry))
        fetched[club_id] = items
        print(f"{club_id}: {len(items)}", file=sys.stderr)

    symbols: set[str] = set()
    for items in fetched.values():
        for symbol, _industry in items:
            symbols.add(symbol)
    sorted_symbols = sorted(symbols)
    index_of = {s: i for i, s in enumerate(sorted_symbols)}

    # Prefer NIFTY 1000 industries; merge punctuation variants by slug.
    industry_by_symbol: dict[str, str] = {}
    for symbol, industry in fetched["nifty1000"]:
        if industry:
            industry_by_symbol[symbol] = industry
    for items in fetched.values():
        for symbol, industry in items:
            if industry and symbol not in industry_by_symbol:
                industry_by_symbol[symbol] = industry

    clubs = []
    for club_id, name, category, _url in CLUBS:
        idxs = sorted({index_of[s] for s, _ in fetched[club_id]})
        clubs.append({"id": club_id, "name": name, "category": category, "indices": idxs})
    by_slug: dict[str, list[int]] = {}
    name_by_slug: dict[str, str] = {}
    for symbol, industry in industry_by_symbol.items():
        key = slug(industry)
        by_slug.setdefault(key, []).append(index_of[symbol])
        name_by_slug.setdefault(key, industry)
    for key in sorted(by_slug):
        clubs.append(
            {
                "id": "industry-" + key,
                "name": name_by_slug[key],
                "category": "Industry",
                "indices": sorted(by_slug[key]),
            }
        )

    def wrap(nums: list[int], indent: str = "    ") -> str:
        lines, line = [], indent
        for n in nums:
            chunk = f"{n},"
            if len(line) + len(chunk) > 86:
                lines.append(line.rstrip())
                line = indent
            line += chunk + " "
        if line.strip():
            lines.append(line.rstrip())
        return "\n".join(lines)

    out = [
        "// Generated by scripts/sync_universe_clubs.py - do not edit by hand.",
        "// Source: official NSE / NIFTY Indices constituent CSVs.",
        "",
        "export type UniverseClubCategory = 'Broad Index' | 'Sectoral Index' | 'Industry';",
        "",
        "export interface UniverseClub {",
        "  readonly id: string;",
        "  readonly name: string;",
        "  readonly category: UniverseClubCategory;",
        "  readonly symbols: readonly string[];",
        "}",
        "",
        "export interface UniverseClubGroup {",
        "  readonly category: UniverseClubCategory;",
        "  readonly clubs: readonly UniverseClub[];",
        "}",
        "",
        f"export const UNIVERSE_SOURCE_DATE = {json.dumps(dt.date.today().isoformat())};",
        "",
        "const UNIVERSE_SYMBOLS: readonly string[] = [",
    ]
    for s in sorted_symbols:
        out.append(f"  {json.dumps(s)},")
    out += ["];", "", "const UNIVERSE_CLUBS: readonly UniverseClub[] = ["]
    for club in clubs:
        out += [
            "  {",
            f"    id: {json.dumps(club['id'])},",
            f"    name: {json.dumps(club['name'])},",
            f"    category: {json.dumps(club['category'])},",
            "    symbols: [",
            wrap([int(i) for i in club["indices"]]),
            "    ].map((i) => UNIVERSE_SYMBOLS[i] ?? ''),",
            "  },",
        ]
    out += [
        "];",
        "",
        "export const UNIVERSE_CLUB_GROUPS: readonly UniverseClubGroup[] = [",
        "  'Broad Index',",
        "  'Sectoral Index',",
        "  'Industry',",
        "].map((category) => ({",
        "  category: category as UniverseClubCategory,",
        "  clubs: UNIVERSE_CLUBS.filter((club) => club.category === category),",
        "}));",
        "",
    ]
    TARGET.parent.mkdir(parents=True, exist_ok=True)
    TARGET.write_text("\n".join(out), encoding="utf-8")
    print(f"wrote {TARGET} ({len(sorted_symbols)} symbols, {len(clubs)} clubs)")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
