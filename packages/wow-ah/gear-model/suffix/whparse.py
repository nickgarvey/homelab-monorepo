#!/usr/bin/env python3
"""Parse cached Wowhead tooltips into name, ilvl, stat dict. Usage: whparse.py <dir> > out.jsonl"""
import html, json, os, re, sys

STATS = [
    (r"^\+(\d+) Strength$", "strength"),
    (r"^\+(\d+) Agility$", "agility"),
    (r"^\+(\d+) Stamina$", "stamina"),
    (r"^\+(\d+) Intellect$", "intellect"),
    (r"^\+(\d+) Spirit$", "spirit"),
    (r"^\+(\d+) Armor$", "armor_bonus"),
    (r"^\+(\d+) (Arcane|Fire|Frost|Nature|Shadow|Holy) Resistance$", "{1}_resistance"),
    (r"^\+(\d+) All Resistances$", "all_resistance"),
    (r"^Equip: Increases damage and healing done by magical spells and effects by up to (\d+)\.?$", "spell_power"),
    (r"^Equip: Increases healing done by up to (\d+)\.?$", "healing_power"),
    (r"^Equip: Increases healing done by spells and effects by up to (\d+)\.?$", "healing_power"),
    (r"^Equip: Increases damage done by (Arcane|Fire|Frost|Nature|Shadow|Holy) spells and effects by up to (\d+)\.?$", "{0}_spell_power"),
    (r"^Equip: \+(\d+) Attack Power\.?$", "attack_power"),
    (r"^Equip: \+(\d+) ranged Attack Power\.?$", "ranged_attack_power"),
    (r"^Equip: Increased Defense \+(\d+)\.?$", "defense"),
    (r"^Equip: Restores (\d+) mana per 5 sec\.?$", "mp5"),
    (r"^Equip: Restores \+?(\d+) mana every 5 sec\.?$", "mp5"),
    (r"^Restores \+?(\d+) mana per 5 sec\.?$", "mp5"),
    (r"^Restores \+?(\d+) health per 5 sec\.?$", "hp5"),
    (r"^Equip: Restores (\d+) health (?:every|per) 5 sec\.?$", "hp5"),
    (r"^Equip: Increases your chance to dodge an attack by (\d+)%\.?$", "dodge_pct"),
    (r"^Equip: Improves your chance to get a critical strike by (\d+)%\.?$", "crit_pct"),
    (r"^Equip: Improves your chance to hit by (\d+)%\.?$", "hit_pct"),
    (r"^Equip: Increases your chance to block attacks with a shield by (\d+)%\.?$", "block_pct"),
    (r"^Equip: Increases your chance to parry an attack by (\d+)%\.?$", "parry_pct"),
    (r"^Equip: Increases the block value of your shield by (\d+)\.?$", "block_value"),
]


def lines(tt):
    t = re.sub(r"<br\s*/?>|</tr>|</table>|<table[^>]*>|</div>|<div[^>]*>", "\n", tt)
    t = re.sub(r"<[^>]+>", "", t)
    t = html.unescape(t)
    return [l.strip() for l in t.split("\n") if l.strip()]


def parse(tt):
    stats, other = {}, []
    for l in lines(tt):
        for pat, key in STATS:
            m = re.match(pat, l)
            if m:
                g = m.groups()
                nums = [x for x in g if x.isdigit()]
                words = [x for x in g if not x.isdigit()]
                k = key.format(*[w.lower() for w in g]) if "{" in key else key
                stats[k] = stats.get(k, 0) + int(nums[0])
                break
        else:
            m = re.match(r"^Equip: Increases healing done by up to (\d+) and damage done by up to (\d+) for all magical spells and effects\.?$", l)
            if m:
                stats["healing_power"] = stats.get("healing_power", 0) + int(m.group(1))
                stats["spell_damage"] = stats.get("spell_damage", 0) + int(m.group(2))
                continue
            other.append(l)
    return stats, other


def main():
    d = sys.argv[1]
    for f in sorted(os.listdir(d)):
        if not f.endswith(".json"):
            continue
        item, bonus = f[:-5].split("_")
        j = json.load(open(os.path.join(d, f)))
        tt = j["tooltip"]
        m = re.search(r'<b class="q\d">([^<]*)</b>', tt)
        il = re.search(r"<!--ilvl-->(\d+)", tt)
        stats, other = parse(tt)
        print(json.dumps({"item_id": int(item), "bonus": int(bonus), "full_name": m.group(1) if m else None,
                          "base_name": j.get("name"), "ilvl": int(il.group(1)) if il else None,
                          "stats": stats, "other": other}))


main()
