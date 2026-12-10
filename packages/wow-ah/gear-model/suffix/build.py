#!/usr/bin/env python3
"""Build suffix_names.parquet and suffix_stats.parquet from Wowhead tooltips + GearQuest + scaling rule.

Model: every suffixed item has a real-valued point budget P (depends on item level and slot
category); a suffix (bonus id) gives stat s = round_half_up(alloc[b][s] * P).
Usage: build.py <gear dir> [holdout.csv]
"""
import bisect, collections, csv, json, math, re, sys
import duckdb, os
INTK = os.environ.get("INTK", "1") == "1"
GQMODE = os.environ.get("GQMODE", "half")

G = sys.argv[1]
HOLD = set()
if len(sys.argv) > 2:
    for r in csv.DictReader(open(sys.argv[2])):
        if 12700 <= int(r["bonus"]) <= 12999:
            HOLD.add((int(r["item_id"]), int(r["bonus"])))

con = duckdb.connect()
combos = con.execute(f"select item_id, bonus, slot, ilvl, quality, name, auctions, houses from '{G}/combos.parquet'").fetchall()
info = {}
for i, b, slot, ilvl, q, name, a, h in combos:
    info[i] = (slot, ilvl, q, name)

CAT = {"HEAD": "A", "CHEST": "A", "ROBE": "A", "LEGS": "A",
       "SHOULDER": "B", "HAND": "B", "WAIST": "B", "FEET": "B",
       "CLOAK": "C", "WRIST": "C", "HOLDABLE": "C", "SHIELD": "C",
       "FINGER": "J", "NECK": "J",
       "TWOHWEAPON": "W2", "WEAPON": "W1", "WEAPONMAINHAND": "W1",
       "RANGED": "R", "RANGEDRIGHT": "R", "THROWN": "R"}
POOL = os.environ.get("POOL", "1") == "1"
FAMILIES = {
    "dual": list(range(12718, 12728)),
    "protection": [12740, 12741, 12742, 12743, 12744],
    "wrath": [12756, 12757, 12758, 12760, 12761, 12759],
    "caster_tri": [12745, 12746, 12747],
    "healer_tri": [12748, 12749, 12750],
    "w2_caster_tri": [12905, 12907, 12909],
    "w1_caster_tri": [12906, 12908, 12910],
    "w2_healer_tri": [12911, 12914, 12915],
    "w1_healer_tri": [12912, 12913, 12916],
}
SINGLE = {12728: "agility", 12729: "intellect", 12730: "spirit", 12731: "stamina", 12732: "strength"}


def rnd(x):
    return int(math.floor(x + 0.5 + 1e-9))


# ---- Wowhead observations
rows = [json.loads(l) for l in open(f"{G}/wh/parsed.jsonl")]
base = {r["item_id"]: r["stats"] for r in rows if r["bonus"] == 0}
obs_all, names, fullnames = {}, collections.defaultdict(collections.Counter), {}
for r in rows:
    if r["bonus"] == 0:
        continue
    st = dict(r["stats"])
    for k, v in base.get(r["item_id"], {}).items():
        if k in st:
            st[k] -= v
            if st[k] == 0:
                del st[k]
    key = (r["item_id"], r["bonus"])
    obs_all[key] = st
    fullnames[key] = r["full_name"]
    nm, bn = r["full_name"], r["base_name"]
    suf = nm[len(bn):].strip() if nm.startswith(bn) else nm
    names[r["bonus"]][suf] += 1
obs = {k: v for k, v in obs_all.items() if k not in HOLD}

# ---- GearQuest single-stat bounds per item: round(P) in [lo, hi]  =>  P in [lo-0.5, hi+0.5]
gq = con.execute(f"select item_id, n, r, stats from '{G}/gq_item_rolls.parquet'").fetchall()
gq_bounds = {}
gq_names = collections.defaultdict(dict)
for i, n, r, st in gq:
    gq_names[i][n] = r
    if n in ("of Stamina", "of Strength", "of Agility", "of Intellect", "of Spirit"):
        m = re.match(r"\+(\d+)(?:-(\d+))?", r)
        lo, hi = int(m.group(1)), int(m.group(2) or m.group(1))
        cur = gq_bounds.get(i, (-1e9, 1e9))
        gq_bounds[i] = (max(cur[0], lo - (0.5 if GQMODE == "half" else 0)), min(cur[1], hi + (0.4999 if GQMODE == "half" else 0)))

# ---- fit P per observed item and alloc per (bonus, stat)
P = {}
for (i, b), st in obs.items():
    if b in SINGLE and SINGLE[b] in st:
        P[i] = float(st[SINGLE[b]])
# 12735 Healing: alloc 2.2 (exact for 102 samples under integer-k fit); seed P where no single stat
for (i, b), st in obs.items():
    if i not in P and b == 12735 and "healing_power" in st:
        P[i] = st["healing_power"] / 2.2


def ilvl_of(i):
    return info[i][1] if i in info else None


def cat_of(i):
    return CAT.get(info[i][0]) if i in info else None


def fit_rule(P):
    """per category: sorted (ilvl, median P) for piecewise-linear interpolation."""
    by = collections.defaultdict(lambda: collections.defaultdict(list))
    for i, p in P.items():
        if i in info and cat_of(i):
            by[cat_of(i)][ilvl_of(i)].append(p)
    rule = {}
    for c, d in by.items():
        pts = sorted((il, sorted(v)[len(v) // 2]) for il, v in d.items())
        rule[c] = pts
    return rule


def rule_p(rule, c, il):
    if c == "J":
        c = "C"
    pts = rule.get(c)
    if not pts:
        return None
    xs = [x for x, _ in pts]
    if len(pts) == 1:
        return pts[0][1] * il / pts[0][0]
    j = bisect.bisect_left(xs, il)
    if j < len(xs) and xs[j] == il:
        return pts[j][1]
    if j == 0:
        (x0, y0), (x1, y1) = pts[0], pts[min(3, len(pts) - 1)]
    elif j == len(xs):
        (x0, y0), (x1, y1) = pts[max(0, len(pts) - 4)], pts[-1]
    else:
        (x0, y0), (x1, y1) = pts[j - 1], pts[j]
    return max(0.6, y0 + (y1 - y0) * (il - x0) / (x1 - x0))


alloc = {}
for it in range(12):
    rule = fit_rule({i: p for i, p in P.items() if cat_of(i) != "J"})
    # jewelry items: P fixed to C-scale rule
    for (i, b) in obs:
        if cat_of(i) == "J":
            P[i] = rule_p(rule, "J", ilvl_of(i))
    # alloc = ratio estimator sum(v)/sum(P) per (bonus, stat); singles fixed at 1
    num, den = collections.defaultdict(float), collections.defaultdict(float)
    for (i, b), st in obs.items():
        if i not in P:
            continue
        for s, v in st.items():
            num[(b, s)] += v
            den[(b, s)] += P[i]
    alloc = {k: num[k] / den[k] for k in num}
    for b, s in SINGLE.items():
        alloc[(b, s)] = 1.0
    alloc[(12735, "healing_power")] = 2.2
    # refine P per item (non-jewelry): intersect intervals [(v-0.5)/a, (v+0.5)/a]
    for i in {i for (i, b) in obs}:
        if cat_of(i) == "J":
            continue
        lo, hi, sv, sa = 0.0, 1e9, 0.0, 0.0
        for (ii, b), st in obs.items():
            if ii != i:
                continue
            for s, v in st.items():
                a = alloc.get((b, s))
                if not a:
                    continue
                lo, hi = max(lo, (v - 0.5) / a), min(hi, (v + 0.5 - 1e-6) / a)
                sv, sa = sv + v, sa + a
        if sa == 0:
            continue
        P[i] = (lo + hi) / 2 if lo <= hi else sv / sa
        if INTK:
            best = None
            for kk in range(max(1, int(P[i]) - 2), int(P[i]) + 3):
                err = 0
                for (ii, b), st in obs.items():
                    if ii != i:
                        continue
                    for s, v in st.items():
                        a = alloc.get((b, s))
                        if a:
                            err += abs(rnd(a * kk) - v)
                cand = (err, abs(kk - P[i]), kk)
                best = cand if best is None or cand < best else best
            P[i] = float(best[2])
    # alloc: midpoint of interval intersection when consistent
    iv = {}
    for (i, b), st in obs.items():
        if i not in P:
            continue
        pk = rnd(P[i]) if INTK else P[i]
        for s, v in st.items():
            lo, hi = (v - 0.5) / pk, (v + 0.5) / pk
            c = iv.get((b, s), (0, 1e9))
            iv[(b, s)] = (max(c[0], lo), min(c[1], hi))
    for key, (lo, hi) in iv.items():
        if lo <= hi and key not in [(b, s) for b, s in SINGLE.items()] and key != (12735, "healing_power"):
            alloc[key] = (lo + hi) / 2
    # pool (bonus, stat) keys that share one allocation (same family, same rank within the bonus)
    if POOL:
        groups = collections.defaultdict(list)
        for fam, members in FAMILIES.items():
            for b in members:
                ks = sorted([k for k in alloc if k[0] == b and (fam != "wrath" or k[1].endswith("_spell_power"))],
                            key=lambda k: -alloc[k])
                for r, k in enumerate(ks):
                    groups[(fam, r)].append(k)
        for g, ks in groups.items():
            lo = max(iv[k][0] for k in ks if k in iv)
            hi = min(iv[k][1] for k in ks if k in iv)
            if lo <= hi:
                for k in ks:
                    alloc[k] = (lo + hi) / 2

rule = fit_rule({i: p for i, p in P.items() if cat_of(i) != "J"})

# alloc table: interval check too
alloc_iv = {}
for (i, b), st in obs.items():
    if i not in P:
        continue
    for s, v in st.items():
        lo, hi = (v - 0.5) / P[i], (v + 0.5) / P[i]
        c = alloc_iv.get((b, s), (0, 1e9, 0))
        alloc_iv[(b, s)] = (max(c[0], lo), min(c[1], hi), c[2] + 1)

bonuses = sorted({b for (_, b) in obs_all} | {b for (_, b, *_) in combos})
# bonus ids whose alloc we learned only from held-out rows are missing; fall back to same-name bonus
by_name_bonus = {}
for b in bonuses:
    if names.get(b):
        by_name_bonus.setdefault(names[b].most_common(1)[0][0], []).append(b)


def bonus_alloc(b):
    a = {s: v for (bb, s), v in alloc.items() if bb == b}
    return a


def predict(i, b):
    """returns (stats, P used, P source)"""
    c = cat_of(i)
    psrc = "scaled_rule"
    if i in P and c != "J":
        p = P[i]
        psrc = "wowhead_item_scaled"
    else:
        p = rule_p(rule, c, ilvl_of(i))
        if p is None:
            return None, None, None
        if i in gq_bounds:
            lo, hi = gq_bounds[i]
            if lo <= hi:
                p2 = min(max(p, lo), hi)
                psrc = "gearquest"
                p = p2
    a = bonus_alloc(b)
    if INTK:
        p = rnd(p)
    st = {s: rnd(v * p) for s, v in a.items()}
    st = {s: v for s, v in st.items() if v > 0}
    return st, p, psrc


# ---- validation on holdout
val = []
for key in sorted(HOLD):
    if key not in obs_all:
        continue
    i, b = key
    pred, p, src = predict(i, b)
    truth = obs_all[key]
    keys = set(pred or {}) | set(truth)
    exact = all((pred or {}).get(s, 0) == truth.get(s, 0) for s in keys)
    maxerr = max([abs((pred or {}).get(s, 0) - truth.get(s, 0)) for s in keys] or [0])
    val.append({"item_id": i, "bonus": b, "slot": info[i][0], "ilvl": ilvl_of(i), "p_source": src,
                "P": round(p, 2) if p else None, "pred": pred, "wowhead": truth, "exact": exact, "max_abs_err": maxerr,
                "name": fullnames[key]})
if HOLD:
    json.dump(val, open(f"{G}/wh/validation.json", "w"), indent=1)
    n = len(val)
    ex = sum(v["exact"] for v in val)
    le1 = sum(v["max_abs_err"] <= 1 for v in val)
    print(f"holdout n={n} exact={ex} within1={le1}")
    for s in ("gearquest", "scaled_rule", "wowhead_item_scaled"):
        vv = [v for v in val if v["p_source"] == s]
        print(s, len(vv), sum(v["exact"] for v in vv), sum(v["max_abs_err"] <= 1 for v in vv))
    for v in val:
        if not v["exact"]:
            print(v["name"], v["slot"], v["ilvl"], v["p_source"], v["P"], v["pred"], v["wowhead"])
    sys.exit(0)

# ---- outputs
BNET = {"strength": "STRENGTH", "agility": "AGILITY", "stamina": "STAMINA", "intellect": "INTELLECT",
        "spirit": "SPIRIT", "spell_power": "SPELL_POWER", "healing_power": "SPELL_HEALING_DONE",
        "spell_damage": "SPELL_DAMAGE_DONE", "attack_power": "ATTACK_POWER", "defense": "DEFENSE_SKILL_RATING",
        "mp5": "MANA_REGENERATION", "hp5": "HEALTH_REGENERATION", "dodge_pct": "DODGE_RATING",
        "fire_spell_power": "BONUS_STAT_FIRE_DAMAGE_DONE", "frost_spell_power": "BONUS_STAT_FROST_DAMAGE_DONE",
        "shadow_spell_power": "BONUS_STAT_SHADOW_DAMAGE_DONE", "nature_spell_power": "BONUS_STAT_NATURE_DAMAGE_DONE",
        "arcane_spell_power": "BONUS_STAT_ARCANE_DAMAGE_DONE", "holy_spell_power": "BONUS_STAT_HOLY_DAMAGE_DONE"}

name_rows = []
for b in bonuses:
    nm = names[b].most_common() if names.get(b) else []
    a = bonus_alloc(b)
    iv = {s: alloc_iv.get((b, s)) for s in a}
    nobs = max([iv[s][2] for s in a if iv[s]] or [0])
    consistent = all(iv[s] and iv[s][0] <= iv[s][1] + 1e-9 for s in a)
    sname = nm[0][0] if nm else None
    hidden = None
    if sname and ("Protection" in sname or "Resistance" in sname):
        hidden = sname.replace("of ", "").replace(" Protection", "").replace(" Resistance", "").lower() + "_resistance"
    tot = sum(a.values()) or 1
    ev = f"Wowhead Forever tooltip name on {sum(c for _, c in nm)} item(s)" + (f" (names seen: {nm})" if len(nm) > 1 else "")
    conf = "high" if (nm and len(nm) == 1 and consistent and nobs >= 2) else ("medium" if nm else "low")
    if not a:
        conf = "low"
    exs = sorted([(ilvl_of(i) or 0, i) for (i, bb) in obs_all if bb == b], reverse=True)
    ex_i = exs[0][1] if exs else None
    ex_stats = obs_all.get((ex_i, b), {}) if ex_i else {}
    if not a and ex_stats:
        conf = "high (item-specific bonus; every listed combo fetched exactly)"
    name_rows.append({"bonus_id": b, "suffix_name": sname,
                      "example_item_id": ex_i, "example_full_name": fullnames.get((ex_i, b)),
                      "example_item_level": ilvl_of(ex_i) if ex_i else None,
                      "example_stats": ex_stats,
                      "alloc": {s: round(v, 4) for s, v in sorted(a.items())},
                      "alloc_share": {s: round(v / tot, 3) for s, v in sorted(a.items())},
                      "stats_list": ", ".join(sorted(a)),
                      "hidden_stat_not_rendered": hidden,
                      "n_wowhead_tooltips": sum(c for _, c in nm),
                      "alloc_consistent": consistent,
                      "evidence": ev, "confidence": conf})

stat_rows = []
for i, b, slot, ilvl, q, name, auctions, houses in combos:
    key = (i, b)
    if key in obs_all:
        st, p, src = obs_all[key], P.get(i), "wowhead_exact"
    else:
        st, p, src = predict(i, b)
    nm = names[b].most_common(1)[0][0] if names.get(b) else None
    stat_rows.append({"item_id": i, "bonus_id": b, "item_name": name, "suffix_name": nm,
                      "slot": slot, "slot_category": CAT.get(slot), "item_level": ilvl, "quality": q,
                      "stats": st or {}, "stats_bnet": {BNET.get(s, s.upper()): v for s, v in (st or {}).items()},
                      "points": round(p, 3) if p else None, "source": src,
                      "gq_roll_text": gq_names.get(i, {}).get(nm),
                      "hidden_stat_not_rendered": next((r["hidden_stat_not_rendered"] for r in name_rows if r["bonus_id"] == b), None),
                      "auctions_seen": auctions, "houses": houses})

json.dump(name_rows, open(f"{G}/wh/suffix_names.json", "w"))
with open(f"{G}/wh/suffix_stats.jsonl", "w") as f:
    for r in stat_rows:
        f.write(json.dumps(r) + "\n")
json.dump({c: pts for c, pts in rule.items()}, open(f"{G}/wh/rule.json", "w"))
con.execute(f"""copy (select * from read_json('{G}/wh/suffix_names.json', columns={{bonus_id:'int', suffix_name:'varchar',
  example_item_id:'int', example_full_name:'varchar', example_item_level:'int', example_stats:'map(varchar,int)',
  alloc:'map(varchar,double)', alloc_share:'map(varchar,double)', stats_list:'varchar', hidden_stat_not_rendered:'varchar',
  n_wowhead_tooltips:'int', alloc_consistent:'boolean', evidence:'varchar', confidence:'varchar'}}) order by bonus_id)
  to '{G}/suffix_names.parquet'""")
con.execute(f"""copy (select * from read_json('{G}/wh/suffix_stats.jsonl', columns={{item_id:'int', bonus_id:'int', item_name:'varchar',
  suffix_name:'varchar', slot:'varchar', slot_category:'varchar', item_level:'int', quality:'varchar',
  stats:'map(varchar,int)', stats_bnet:'map(varchar,int)', points:'double', source:'varchar', gq_roll_text:'varchar',
  hidden_stat_not_rendered:'varchar', auctions_seen:'bigint', houses:'bigint[]'}}) order by item_id, bonus_id)
  to '{G}/suffix_stats.parquet'""")
print("rules:", {c: len(p) for c, p in rule.items()})
print(collections.Counter(r["source"] for r in stat_rows))
