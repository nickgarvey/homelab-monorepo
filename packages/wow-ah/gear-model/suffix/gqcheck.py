import re, sys, collections, duckdb
G = sys.argv[1]
con = duckdb.connect()
rows = con.execute(f"select s.source, s.stats, s.gq_roll_text, s.item_name, s.suffix_name, s.item_level, s.slot from '{G}/suffix_stats.parquet' s where gq_roll_text is not null").fetchall()
M = {"Stamina": "stamina", "Strength": "strength", "Agility": "agility", "Intellect": "intellect", "Spirit": "spirit",
     "Healing": "healing_power", "Attack Power": "attack_power", "Defense": "defense",
     "Fire Spell Power": "fire_spell_power", "Frost Spell Power": "frost_spell_power", "Shadow Spell Power": "shadow_spell_power",
     "Nature Spell Power": "nature_spell_power", "Arcane Spell Power": "arcane_spell_power", "Holy Spell Power": "holy_spell_power"}
c = collections.Counter()
for src, st, txt, iname, sname, il, slot in rows:
    for part in txt.split(", "):
        m = re.match(r"\+(\d+)(?:-(\d+))? (.+)$", part)
        if not m or m.group(3) not in M:
            continue
        lo, hi = int(m.group(1)), int(m.group(2) or m.group(1))
        v = (st or {}).get(M[m.group(3)])
        if v is None:
            c[(src, "missing")] += 1
            continue
        d = 0 if lo <= v <= hi else (v - hi if v > hi else v - lo)
        c[(src, "in" if d == 0 else ("off1" if abs(d) == 1 else "off2+"))] += 1
for k in sorted(c):
    print(k, c[k])
