#!/usr/bin/env python3
"""Parse cached Wowhead Forever tooltips (<item>_<bonus>.json) into item records shaped like
ItemData.lua's items/variants: item_id, bonus, name, quality, ilvl, req_level, sell (copper),
bind, slot, subclass, stats (whparse keys), lines. Usage: whitems.py <tt dir> <whparse.py> > out.jsonl"""
import html, importlib.util, json, os, re, sys

spec = importlib.util.spec_from_file_location("whparse", sys.argv[2])
src = open(sys.argv[2]).read().replace("\nmain()\n", "\n")  # whparse runs main() at import
wp = importlib.util.module_from_spec(spec)
exec(compile(src, sys.argv[2], "exec"), wp.__dict__)

MONEY = {"moneygold": 10000, "moneysilver": 100, "moneycopper": 1}
BIND = ["Binds when picked up", "Binds when equipped", "Binds when used", "Quest Item", "Binds to account"]

for f in sorted(os.listdir(sys.argv[1])):
    if not f.endswith(".json"):
        continue
    item, bonus = f[:-5].split("_")
    j = json.load(open(os.path.join(sys.argv[1], f)))
    tt = j.get("tooltip", "")
    sell = None
    m = re.search(r'whtt-sellprice">(.*?)</div>', tt)
    if m:
        sell = sum(int(v) * MONEY[c] for c, v in re.findall(r'class="(money\w+)">(\d+)<', m.group(1)))
    slot = re.search(r'<table width="100%"><tr><td>([^<]+)</td><th>(.*?)</th>', tt)
    il = re.search(r"<!--ilvl-->(\d+)", tt)
    req = re.search(r"Requires Level (?:<!--rlvl-->)?(\d+)", tt)
    name = re.search(r'<b class="q\d">([^<]*)</b>', tt)
    lines = wp.lines(tt)
    stats, _ = wp.parse(tt)
    print(json.dumps({
        "item_id": int(item), "bonus": int(bonus),
        "name": name.group(1) if name else j.get("name"), "base_name": j.get("name"),
        "quality": j.get("quality"), "ilvl": int(il.group(1)) if il else None,
        "req_level": int(req.group(1)) if req else None, "sell": sell,
        "bind": next((b for b in BIND if b in lines), None),
        "slot": slot.group(1) if slot else None,
        "subclass": html.unescape(re.sub(r"<[^>]+>", "", slot.group(2))) if slot else None,
        "stats": stats, "lines": lines, "source": "wowhead_tooltip",
    }))
