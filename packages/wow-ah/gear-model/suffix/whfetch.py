#!/usr/bin/env python3
"""Fetch Wowhead Forever tooltips for (item, bonus) pairs from a CSV, politely; cache as JSON forever.

A last-resort fallback for a handful of items: the in-game item-data collector is
the primary source. One request at a time, at least 3 s apart, under a generic
User-Agent; a cached file is never fetched again; the run stops on the first
HTTP 403, 429 or 5xx; more than --max-requests (default 50) uncached requests
are refused before any request is made.
"""
import argparse, csv, json, os, sys, time, urllib.error, urllib.request

UA = "homelab-gear-model/1.0"
DELAY = 3.0
DEFAULT_MAX = 50


def url_for(item, bonus):
    return f"https://nether.wowhead.com/forever/tooltip/item/{item}" + (
        f"?bonus={bonus}" if bonus and bonus != "0" else ""
    )


def main(argv=None):
    ap = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    ap.add_argument("csv", help="CSV with item_id and bonus columns")
    ap.add_argument("outdir", help="cache directory, one <item>_<bonus>.json per tooltip")
    ap.add_argument("--max-requests", type=int, default=None, metavar="N",
                    help=f"allow up to N uncached requests in this run (default {DEFAULT_MAX})")
    args = ap.parse_args(argv)
    cap = DEFAULT_MAX if args.max_requests is None else args.max_requests

    os.makedirs(args.outdir, exist_ok=True)
    todo, seen = [], set()
    with open(args.csv) as f:
        for row in csv.DictReader(f):
            item, bonus = row["item_id"], row["bonus"]
            path = os.path.join(args.outdir, f"{item}_{bonus}.json")
            if path in seen or os.path.exists(path):
                continue
            seen.add(path)
            todo.append((item, bonus, path))

    print(f"{len(todo)} uncached requests needed (cap {cap})", file=sys.stderr)
    if len(todo) > cap:
        print(f"refusing: {len(todo)} > {cap}; pass --max-requests {len(todo)} to allow it", file=sys.stderr)
        return 2

    n = 0
    for i, (item, bonus, path) in enumerate(todo):
        if i:
            time.sleep(DELAY)
        url = url_for(item, bonus)
        req = urllib.request.Request(url, headers={"User-Agent": UA})
        n += 1
        try:
            with urllib.request.urlopen(req, timeout=20) as r:
                data = r.read()
        except urllib.error.HTTPError as e:
            if e.code in (403, 429) or e.code >= 500:
                print(f"stopping: HTTP {e.code} {e.reason} for {url} after {n} requests", file=sys.stderr)
                return 1
            print("ERR", item, bonus, f"HTTP {e.code}", file=sys.stderr)
            continue
        except Exception as e:
            print("ERR", item, bonus, e, file=sys.stderr)
            continue
        try:
            json.loads(data)
        except ValueError as e:
            print("ERR", item, bonus, "bad JSON:", e, file=sys.stderr)
            continue
        with open(path, "wb") as o:
            o.write(data)
    print("fetched", n)
    return 0


if __name__ == "__main__":
    sys.exit(main())
