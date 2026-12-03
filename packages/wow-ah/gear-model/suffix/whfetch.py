#!/usr/bin/env python3
"""Fetch Wowhead Forever tooltips for (item, bonus) pairs from a CSV; cache as JSON."""
import csv, json, os, sys, time, urllib.request

UA = "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120 Safari/537.36"
src, outdir = sys.argv[1], sys.argv[2]
os.makedirs(outdir, exist_ok=True)
n = 0
with open(src) as f:
    for row in csv.DictReader(f):
        item, bonus = row["item_id"], row["bonus"]
        path = os.path.join(outdir, f"{item}_{bonus}.json")
        if os.path.exists(path):
            continue
        url = f"https://nether.wowhead.com/forever/tooltip/item/{item}" + (f"?bonus={bonus}" if bonus and bonus != "0" else "")
        req = urllib.request.Request(url, headers={"User-Agent": UA})
        try:
            with urllib.request.urlopen(req, timeout=20) as r:
                data = r.read()
            json.loads(data)
            with open(path, "wb") as o:
                o.write(data)
        except Exception as e:
            print("ERR", item, bonus, e, file=sys.stderr)
        n += 1
        time.sleep(1.1)
print("fetched", n)
