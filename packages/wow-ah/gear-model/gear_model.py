#!/usr/bin/env python3
# Gear demand model for WoW Forever: scores every listed gear item+suffix the way the CheapUpgrades addon does for the popular levelling specs, fits a per-listing sell model on houses 110 and 116, and lists gear flips (candidates_all.csv, read by wow-trade gear).
#
# See README.md next to this file for inputs, how to run it and what it writes.

import argparse
import json
import math
import os
import re
import sys
import time

import duckdb
import numpy as np
import pandas as pd
from sklearn.linear_model import LogisticRegression, LinearRegression
from sklearn.preprocessing import StandardScaler

HERE = os.path.dirname(os.path.abspath(__file__))

# ---------------------------------------------------------------------------
# Population: who is shopping. Every number here is an assumption.

CLASS_SHARE = {  # 60.tools census, level 10+, 10 Nov - 2 Dec 2026 (percent)
    'HUNTER': 14.7, 'PALADIN': 13.7, 'DRUID': 12.0, 'WARRIOR': 11.4, 'MAGE': 10.5,
    'SHAMAN': 9.9, 'PRIEST': 9.8, 'WARLOCK': 9.2, 'ROGUE': 8.9,
}


def spec_share(cls, L):
    """Share of a class's characters at level L that use each CheapUpgrades spec table.
    Main specs from Raider.IO talent shares (specs-research.md); the rest of each class
    is split over the other specs by hand. Players are assumed to set the addon to the
    spec they play (the addon's own default is the class's first spec)."""
    if cls == 'HUNTER':
        return {'BM': .74, 'MM': .14, 'SV': .12}
    if cls == 'PALADIN':
        return {'RET': .63, 'PROT': .24, 'HOLY': .13}
    if cls == 'DRUID':  # Cat Form at 20: ferals level as casters or bears before that
        return {'BEAR': .35, 'BALANCE': .49, 'RESTO': .16} if L < 20 else \
               {'CAT': .55, 'BEAR': .15, 'BALANCE': .15, 'RESTO': .15}
    if cls == 'WARRIOR':  # Prot to ~40, then Arms/Fury
        return {'PROT': .57, 'ARMS': .25, 'FURY': .18} if L < 40 else \
               {'ARMS': .45, 'FURY': .35, 'PROT': .20}
    if cls == 'MAGE':
        return {'FROST': .56, 'ARCANE': .28, 'FIRE': .16}
    if cls == 'SHAMAN':
        return {'ENH': .74, 'ELE': .13, 'RESTO': .13}
    if cls == 'PRIEST':  # many respec Disc -> Shadow at 40 (Shadowform)
        return {'DISC': .41, 'SHADOW': .35, 'HOLY': .24} if L < 40 else \
               {'SHADOW': .50, 'DISC': .30, 'HOLY': .20}
    if cls == 'WARLOCK':
        return {'AFFLI': .63, 'DEMO': .29, 'DESTRO': .08}
    if cls == 'ROGUE':
        return {'COMBAT': .71, 'ASSA': .15, 'SUB': .14}
    raise KeyError(cls)


def level_prior():
    """Share of characters at each level 1..60 (index 0 = level 1):
    Raider.IO median level 22 (level 10+ characters), 5% at 60, an
    exponential fall-off from 10 fitted to that median; levels 5-9 at half the
    level-10 density (they shop little); levels 1-4 zero."""
    L = np.arange(1, 61)
    at60, median, low = 0.05, 22, 0.5

    def build(tau):
        d = np.where((L >= 10) & (L < 60), np.exp(-(L - 10) / tau), 0.0)
        d = d / d.sum() * (1 - at60)
        d[59] = at60
        return d

    # fit tau so the median of levels 10..60 is `median`
    lo, hi = 1.0, 200.0
    for _ in range(60):
        tau = (lo + hi) / 2
        d = build(tau)
        if np.searchsorted(np.cumsum(d), 0.5) + 1 < median:
            lo = tau
        else:
            hi = tau
    d = build(tau)
    d[4:9] = d[9] * low
    return d / d.sum()

# Weapon handling per spec (CheapUpgrades WeaponRules, simplified):
NO_2H = {'WARRIOR.PROT', 'PALADIN.PROT'}  # Shield Slam / Holy Shield: shield, no two-hander


def dual_wield(spec, L):
    if spec.startswith('ROGUE.'):
        return True
    if spec == 'WARRIOR.FURY' or spec.startswith('HUNTER.'):
        return L >= 20
    return False


# Slot groups: what CheapUpgrades shows one headline pick for.
GROUP = {
    'HEAD': 'HEAD', 'NECK': 'NECK', 'SHOULDER': 'SHOULDER', 'CLOAK': 'CLOAK', 'CHEST': 'CHEST', 'ROBE': 'CHEST',
    'WRIST': 'WRIST', 'HAND': 'HAND', 'WAIST': 'WAIST', 'LEGS': 'LEGS', 'FEET': 'FEET', 'FINGER': 'FINGER',
    'TRINKET': 'TRINKET', 'TWOHWEAPON': 'MAIN', 'WEAPON': 'MAIN', 'WEAPONMAINHAND': 'MAIN',
    'SHIELD': 'OFF', 'HOLDABLE': 'OFF', 'WEAPONOFFHAND': 'OFF', 'RANGED': 'RANGED', 'RANGEDRIGHT': 'RANGED',
    'THROWN': 'RANGED',
}
GROUPS = sorted(set(GROUP.values()))
RANGED_SLOTS = {'RANGED', 'RANGEDRIGHT', 'THROWN'}

# ---------------------------------------------------------------------------
# Stats -> CheapUpgrades stat keys (percent stats in %, as the addon scores them).

RATING_PER_PCT = {'CRIT_RATING': ('CRIT', 14), 'HIT_RATING': ('HIT', 10), 'HASTE_RATING': ('HASTE', 10),
                  'EXPERTISE_RATING': ('EXPERTISE', 10), 'DODGE_RATING': ('DODGE', 12),
                  'PARRY_RATING': ('PARRY', 15), 'BLOCK_RATING': ('BLOCK', 5)}
BNET_DIRECT = {'STAMINA': 'STAMINA', 'STRENGTH': 'STRENGTH', 'AGILITY': 'AGILITY', 'INTELLECT': 'INTELLECT',
               'SPIRIT': 'SPIRIT', 'ATTACK_POWER': 'ATTACK_POWER', 'RANGED_ATTACK_POWER': 'RANGED_ATTACK_POWER',
               'BLOCK_VALUE': 'BLOCK_VALUE', 'MANA_REGENERATION': 'MP5', 'EXTRA_ARMOR': 'ARMOR',
               'DEFENSE_SKILL_RATING': 'DEFENSE', 'SPELL_DAMAGE_DONE': 'SPELL_POWER',
               'SPELL_HEALING_DONE': 'HEALING', 'HEALTH_REGENERATION': 'HP5'}
GQ_DIRECT = {'sta': 'STAMINA', 'int': 'INTELLECT', 'spi': 'SPIRIT', 'str': 'STRENGTH', 'agi': 'AGILITY',
             'ap': 'ATTACK_POWER', 'rap': 'RANGED_ATTACK_POWER', 'crit': 'CRIT', 'hit': 'HIT', 'dodge': 'DODGE',
             'parry': 'PARRY', 'blockRating': 'BLOCK', 'blockValue': 'BLOCK_VALUE', 'defense': 'DEFENSE',
             'expertise': 'EXPERTISE', 'mp5': 'MP5', 'hp5': 'HP5', 'damageDone': 'SPELL_POWER', 'heal': 'HEALING',
             'feralCombat': 'FERAL_ATTACK_POWER', 'haste': 'HASTE'}
SCHOOLS = ['SHADOW', 'FIRE', 'FROST', 'ARCANE', 'NATURE', 'HOLY']
# suffix_stats.parquet `stats` (lower-case names, percent stats in %)
SUFFIX_DIRECT = {'stamina': 'STAMINA', 'intellect': 'INTELLECT', 'spirit': 'SPIRIT', 'strength': 'STRENGTH',
                 'agility': 'AGILITY', 'attack_power': 'ATTACK_POWER', 'healing_power': 'HEALING',
                 'spell_damage': 'SPELL_POWER', 'dodge_pct': 'DODGE', 'parry_pct': 'PARRY', 'crit_pct': 'CRIT',
                 'hit_pct': 'HIT', 'block_pct': 'BLOCK'}
SUFFIX_DIRECT.update({s.lower() + '_spell_power': s + '_DAMAGE_DONE' for s in SCHOOLS})
SUFFIX_DIRECT.update({'mp5': 'MP5', 'hp5': 'HP5', 'armor_bonus': 'ARMOR'})


def client_key(k):
    """The game client's C_Item.GetItemStats keys (item-data export) -> Battle.net-style keys:
    ITEM_MOD_STAMINA_SHORT -> STAMINA, ITEM_MOD_FIRE_DAMAGE_DONE_SHORT -> BONUS_STAT_FIRE_DAMAGE_DONE,
    RESISTANCE0_NAME (armor) -> EXTRA_ARMOR. Ratings stay ratings (14 crit rating = 1 %)."""
    if k == 'RESISTANCE0_NAME':
        return 'EXTRA_ARMOR'
    if not (k.startswith('ITEM_MOD_') and k.endswith('_SHORT')):
        return None
    k = k[len('ITEM_MOD_'):-len('_SHORT')]
    if k == 'HEALTH_REGEN':
        return 'HEALTH_REGENERATION'
    if k.endswith('_DAMAGE_DONE') and k[:-len('_DAMAGE_DONE')] in SCHOOLS:
        return 'BONUS_STAT_' + k
    return k


def map_stats(stats):
    """Battle.net (UPPER_CASE, ratings) or GearQuest (lower case, percent) stat map -> CU keys."""
    out = {}

    def add(k, v):
        out[k] = out.get(k, 0.0) + float(v)

    if not stats:
        return out
    items = stats.items() if isinstance(stats, dict) else stats
    keys = {k for k, _ in items}
    for k, v in (stats.items() if isinstance(stats, dict) else stats):
        if v is None:
            continue
        if k in RATING_PER_PCT:
            key, per = RATING_PER_PCT[k]
            add(key, v / per)
        elif k in SUFFIX_DIRECT:
            add(SUFFIX_DIRECT[k], v)
        elif k in ('SPELL_POWER', 'spell_power'):
            add('SPELL_POWER', v)
            add('HEALING', v)
        elif k in BNET_DIRECT:
            add(BNET_DIRECT[k], v)
        elif k.startswith('BONUS_STAT_') and k.endswith('_DAMAGE_DONE'):
            school = k[len('BONUS_STAT_'):-len('_DAMAGE_DONE')]
            if school in SCHOOLS:
                add(school + '_DAMAGE_DONE', v)
        elif k in GQ_DIRECT:
            add(GQ_DIRECT[k], v)
        elif k == 'sp' and 'damageDone' not in keys:
            add('SPELL_POWER', v)
            add('HEALING', v)
        elif k.startswith('sp') and k[2:].upper() in SCHOOLS:
            add(k[2:].upper() + '_DAMAGE_DONE', v)
    return out


def roll_midpoint_factor(text):
    """GearQuest roll text '+10-11 Stamina, +10-11 Strength': its stats are the top
    of each range; the mean roll is the midpoint."""
    if not text:
        return 1.0
    f = [(int(a) + int(b)) / 2 / int(b) for a, b in re.findall(r'\+(\d+)-(\d+)', text) if int(b) > 0]
    return float(np.mean(f)) if f else 1.0


def as_dict(m):
    if m is None:
        return {}
    if isinstance(m, dict):
        return m
    try:
        return dict(m)
    except Exception:
        return {}


# ---------------------------------------------------------------------------

def log(*a):
    print(time.strftime('%H:%M:%S'), *a, flush=True)


def parse_args():
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument('--gear-dir', required=True, help='inputs: gear_items.parquet, gear_sources.parquet, '
                   'gq_item_rolls.parquet, cheapupgrades-weights.json, optional suffix_stats.parquet')
    p.add_argument('--out', required=True, help='output directory')
    p.add_argument('--wowah-root', default=os.path.expanduser('~/wow-ah'))
    p.add_argument('--wowgd-root', default=os.path.expanduser('~/wow-gamedata'))
    p.add_argument('--since', default='2026-11-29 00:00:00+00')
    p.add_argument('--split', default='2026-12-01 16:00:00+00', help='train before, test from (UTC)')
    p.add_argument('--owned-window', type=int, default=6, help='owned item = free gear with req level in [L-w, L]')
    p.add_argument('--owned-quantile', type=float, default=0.5)
    p.add_argument('--drop-min-chance', type=float, default=10.0,
                   help='drops count as free gear only at >= this drop chance (%%), so world-drop greens do not')
    p.add_argument('--level-window', type=int, default=10, help='levels req..req+N are scored')
    p.add_argument('--max-price', type=int, default=500000, help='CheapUpgrades max price (copper)')
    p.add_argument('--min-gain-pct', type=float, default=2.0)
    p.add_argument('--sell-model', choices=['market', 'xgb', 'dnn'], default='dnn',
                   help='dnn: score candidates with the deep sell model (nn/dnnsell.py), xgb: with the XGBoost one '
                        '(nn/xgbsell.py), either written as xgb_p_sell_8h, and keep those it puts at break-even or '
                        'better; market: keep those whose own record does')
    p.add_argument('--margin', type=float, default=None, help='if set, the model sell prob must beat break-even by this (absolute); wow-trade judges candidates itself and leaves it unset')
    p.add_argument('--item-data', help='`wow-addons item-data export` directory (items.parquet, variants.parquet); '
                   'default <gear-dir>/itemdata')
    p.add_argument('--wowhead-items', default=os.path.join(HERE, 'itemdata', 'wowhead-missing.jsonl'),
                   help='Wowhead tooltips of items the game client never loaded (plain items only)')
    p.add_argument('--models-dir', help='checkpoints of the sell and price networks (nn/ckpt.py): each run starts '
                   'from them and fine-tunes, and saves its own there; default <gear-dir>/models')
    p.add_argument('--fresh', action='store_true', help='train the networks from random weights, ignoring checkpoints')
    p.add_argument('--max-lineage-days', type=float, default=7,
                   help='train fresh once the chain of warm starts began this many days before the data')
    p.add_argument('--drift-limit', type=float, default=0.10,
                   help='train fresh when a checkpoint\'s validation skill today is under (1 - this) x its saved skill')
    a = p.parse_args()
    a.item_data = a.item_data or os.path.join(a.gear_dir, 'itemdata')
    a.models_dir = a.models_dir or os.path.join(a.gear_dir, 'models')
    return a


def load_item_data(a, con):
    """Tables item_sell (item_id, sell, sell_source) and variant_stats (item_id, bonus, stats, stats_source):
    the game client's own data (item-data export) first, then the Wowhead supplement for items it lacks."""
    parts_sell, parts_var = [], []
    ip, vp = os.path.join(a.item_data, 'items.parquet'), os.path.join(a.item_data, 'variants.parquet')
    if os.path.exists(ip):
        parts_sell.append(f"SELECT item_id, sell, 'ingame' AS sell_source, 1 AS pri FROM read_parquet('{ip}') WHERE sell IS NOT NULL")
    if os.path.exists(vp):
        parts_var.append(f"""SELECT item_id, bonus, stats, 'ingame' AS stats_source,
                                  stats['ITEM_MOD_DAMAGE_PER_SECOND_SHORT'] AS dps, 1 AS pri
                             FROM read_parquet('{vp}')""")
    if a.wowhead_items and os.path.exists(a.wowhead_items):
        wh = f"""read_json('{a.wowhead_items}', format = 'newline_delimited',
                 columns = {{item_id: 'INTEGER', bonus: 'INTEGER', sell: 'BIGINT', stats: 'MAP(VARCHAR, DOUBLE)'}})"""
        parts_sell.append(f"SELECT item_id, sell, 'wowhead' AS sell_source, 2 AS pri FROM {wh} WHERE sell IS NOT NULL")
        parts_var.append(f"""SELECT item_id, bonus, stats, 'wowhead' AS stats_source, NULL::DOUBLE AS dps, 2 AS pri
                             FROM {wh} WHERE cardinality(stats) > 0""")
    if not parts_sell:
        parts_sell.append("SELECT NULL::INTEGER AS item_id, NULL::BIGINT AS sell, NULL::VARCHAR AS sell_source, 1 AS pri WHERE false")
    if not parts_var:
        parts_var.append("SELECT NULL::INTEGER AS item_id, NULL::INTEGER AS bonus, NULL::MAP(VARCHAR, DOUBLE) AS stats, "
                         "NULL::VARCHAR AS stats_source, NULL::DOUBLE AS dps, 1 AS pri WHERE false")
    con.execute(f"""CREATE OR REPLACE TABLE item_sell AS SELECT item_id, sell, sell_source FROM ({' UNION ALL '.join(parts_sell)})
                     QUALIFY row_number() OVER (PARTITION BY item_id ORDER BY pri) = 1""")
    con.execute(f"""CREATE OR REPLACE TABLE variant_stats AS SELECT item_id, bonus, stats, stats_source, dps
                     FROM ({' UNION ALL '.join(parts_var)})
                     QUALIFY row_number() OVER (PARTITION BY item_id, bonus ORDER BY pri) = 1""")
    n = con.sql("SELECT (SELECT count(*) FROM item_sell), (SELECT count(*) FROM variant_stats)").fetchone()
    return f'{n[0]} sell prices, {n[1]} variant stat sets ({a.item_data}; {a.wowhead_items})'


def main():
    a = parse_args()
    os.makedirs(a.out, exist_ok=True)
    con = duckdb.connect(os.path.join(a.out, 'work.duckdb'))
    con.execute("SET TimeZone = 'UTC'")
    con.execute(f"SET VARIABLE wowah_root = '{a.wowah_root}'")
    con.execute(f"SET VARIABLE wowgd_root = '{a.wowgd_root}'")
    con.execute(f"SET VARIABLE since = TIMESTAMPTZ '{a.since}'")
    item_data_info = load_item_data(a, con)
    log('item data:', item_data_info)
    log('auctions.sql')
    con.execute(open(os.path.join(HERE, 'auctions.sql')).read())
    hist = None
    sys.path.insert(0, os.path.join(HERE, 'nn'))
    import ckpt
    a.warm = ckpt.Warm(a.models_dir, con.sql("SELECT max(snapshot_time) FROM snaps").fetchone()[0], fresh=a.fresh,
                       max_lineage=pd.Timedelta(days=a.max_lineage_days), drift_limit=a.drift_limit, log=log)
    if a.sell_model in ('xgb', 'dnn'):
        import xgbsell
        # the sell model's history queries need only the auctions: run them while items are scored
        hist = xgbsell.start_history(con)

    W, specs, K = load_weights(a)
    items, variants, suffix_info = load_items(a, con, K)
    P = population(specs)
    log(f'{len(items)} items, {len(variants)} listed variants; suffix source: {suffix_info}')

    U = score_all(a, W, specs, K, items, variants)
    log(f'{len(U)} upgrade rows')
    vfeat = variant_features(U, P, specs, variants)
    variants = variants.merge(vfeat, on='vid', how='left')
    for c in vfeat.columns:
        if c not in ('vid', 'top_spec'):
            variants[c] = variants[c].fillna(0)

    d_top(a, con, U, P, specs, variants)
    models = train_models(a, con, variants)
    sm = None
    if a.sell_model == 'xgb':
        sm = xgbsell.SellModel(sys.modules[__name__], a, con, variants, hist)
    elif a.sell_model == 'dnn':
        import dnnsell
        sm = dnnsell.DnnSellModel(sys.modules[__name__], a, con, variants, hist)
    candidates(a, con, variants, U, P, models, sm)
    with open(os.path.join(a.out, 'sell_model.txt'), 'w') as f:
        f.write(a.sell_model + '\n')
    a.warm.commit()
    with open(os.path.join(a.out, 'training.json'), 'w') as f:
        json.dump(a.warm.report, f, indent=1)
    log('done')


# ---------------------------------------------------------------------------

def load_weights(a):
    d = json.load(open(os.path.join(a.gear_dir, 'cheapupgrades-weights.json')))
    keys = set()
    for s in d['specs'].values():
        for w in s['effective_by_level'].values():
            keys |= set(w)
    K = sorted(keys)
    specs = []
    W = []  # [spec][L-1][k]
    for name, s in sorted(d['specs'].items()):
        cls, key = name.split('.')
        shares = {L: spec_share(cls, L).get(key, 0.0) for L in range(1, 61)}
        if max(shares.values()) == 0:
            continue
        m = np.zeros((60, len(K)), dtype=np.float32)
        for L in range(1, 61):
            src = s['effective_by_level_no_talents'] if L < 10 else s['effective_by_level']
            for k, v in src[str(L)].items():
                m[L - 1, K.index(k)] = v
        specs.append({'spec': name, 'cls': cls, 'key': key, 'is_caster': bool(s['is_caster']), 'shares': shares})
        W.append(m)
    perms = d['permissions']['by_class_and_level']
    for sp in specs:
        sp['perm'] = perms[sp['cls']]
    bits = d['class_data']['class_bits']
    for sp in specs:
        sp['bit'] = int(bits[sp['cls']])
    return np.stack(W), specs, K


def population(specs):
    lp = level_prior()
    tot = sum(CLASS_SHARE.values())
    P = np.zeros((len(specs), 60))
    for i, sp in enumerate(specs):
        for L in range(1, 61):
            P[i, L - 1] = CLASS_SHARE[sp['cls']] / tot * sp['shares'][L] * lp[L - 1]
    return P / P.sum()


def load_items(a, con, K):
    g = a.gear_dir
    con.execute(f"CREATE OR REPLACE TABLE gear_items AS SELECT * FROM read_parquet('{g}/gear_items.parquet')")
    con.execute(f"CREATE OR REPLACE TABLE gear_sources AS SELECT * FROM read_parquet('{g}/gear_sources.parquet')")
    items = con.sql("""
        SELECT gi.item_id, gi.name, gi.quality, gi.slot, gi.armor_class, gi.weapon_type,
               d.class AS iclass, d.subclass, coalesce(gi.required_level, d.required_level, 0) AS req,
               gi.item_level AS ilvl, d.allowable_class, gi.armor, gi.dps, gi.bnet_stats, gi.gq_stats,
               gi.stats_source, v.vendor_price, v.vendor_source,
               coalesce(s.quest_count, 0) AS quest_count, coalesce(s.drop_max_chance_pct, 0) AS drop_chance,
               s.crafted_by
        FROM gear_items gi JOIN gd_item d USING (item_id)
        LEFT JOIN gear_sources s USING (item_id)
        LEFT JOIN vendor v USING (item_id)
    """).df()
    items = items[items.slot.isin(GROUP.keys())].reset_index(drop=True)
    for c in ['iclass', 'subclass', 'req', 'ilvl', 'allowable_class', 'armor', 'dps', 'vendor_price',
              'quest_count', 'drop_chance']:
        items[c] = items[c].astype('float64')
    kidx = {k: i for i, k in enumerate(K)}
    X = np.zeros((len(items), len(K)), dtype=np.float32)
    has_stats = np.zeros(len(items), dtype=bool)
    for i, r in enumerate(items.itertuples()):
        st = map_stats(as_dict(r.bnet_stats)) if r.stats_source == 'bnet' else map_stats(as_dict(r.gq_stats))
        if not pd.isna(r.armor) and r.armor:
            st['ARMOR'] = st.get('ARMOR', 0) + r.armor
        for k, v in st.items():
            if k in kidx:
                X[i, kidx[k]] += v
        has_stats[i] = r.stats_source is not None and not pd.isna(r.stats_source)

    # Full stats of an item+bonus from the game client (or Wowhead, plain items only; its stats leave out
    # the base armor), which replace the item's base stats and any suffix estimate.
    def full_stats(r, base_armor):
        st = as_dict(r.stats)
        if r.stats_source == 'ingame':
            st = {client_key(k): v for k, v in st.items() if client_key(k)}
        v = np.zeros(len(K), dtype=np.float32)
        for k, x in map_stats(st).items():
            if k in kidx:
                v[kidx[k]] += x
        if r.stats_source != 'ingame' and 'ARMOR' in kidx:
            v[kidx['ARMOR']] += base_armor
        return v

    vs = con.sql("SELECT item_id, bonus, stats, stats_source, dps FROM variant_stats").df()
    vstats = {(int(r.item_id), int(r.bonus)): r for r in vs.itertuples()}
    base_source = items.stats_source.where(items.stats_source.notna(), None).astype(object).to_numpy(copy=True)
    # Items without Battle.net or GearQuest stats take the plain item's client stats.
    for i, r in enumerate(items.itertuples()):
        s = vstats.get((int(r.item_id), 0))
        if s is None:
            continue
        if (pd.isna(r.dps) or not r.dps) and not pd.isna(s.dps):
            items.loc[i, 'dps'] = s.dps
        if has_stats[i]:
            continue
        X[i] = full_stats(s, 0 if pd.isna(r.armor) else r.armor)
        has_stats[i] = True
        base_source[i] = s.stats_source
    items['stats_source'] = base_source
    items['dps'] = items['dps'].fillna(0).astype(np.float32)
    items['has_stats'] = has_stats
    items['iidx'] = np.arange(len(items))

    # listed variants (item + bonus) on either house
    # in a fixed order, so vids (and the float rounding of what is computed per vid) repeat run to run
    var = con.sql("SELECT item_id, bonus, count(*) AS snap_rows FROM snap_var GROUP BY ALL ORDER BY item_id, bonus").df()
    var = var.merge(items[['item_id', 'iidx']], on='item_id', how='inner').reset_index(drop=True)
    var['vid'] = np.arange(len(var))

    # suffix stats: suffix_stats.parquet if present, else GearQuest's chance-weighted mean roll
    Xs = np.zeros((len(var), len(K)), dtype=np.float32)
    src = np.where(var.bonus == 0, 'none', 'unknown').astype(object)
    suffix_name = np.full(len(var), None, dtype=object)
    sfile = os.path.join(g, 'suffix_stats.parquet')
    info = 'gq_item_rolls mean roll (suffix_stats.parquet absent)'
    if os.path.exists(sfile):
        ss = con.sql(f"SELECT * FROM read_parquet('{sfile}')").df()
        bcol = 'bonus_id' if 'bonus_id' in ss.columns else 'bonus'
        look = {(int(r.item_id), int(getattr(r, bcol))): r for r in ss.itertuples()}
        hit = 0
        for j, r in enumerate(var.itertuples()):
            if r.bonus == 0:
                continue
            s = look.get((int(r.item_id), int(r.bonus)))
            if s is None or s.stats is None:
                continue
            for k, v in map_stats(as_dict(s.stats)).items():
                if k in kidx:
                    Xs[j, kidx[k]] += v
            src[j] = 'suffix_stats:' + str(getattr(s, 'source', ''))
            suffix_name[j] = getattr(s, 'suffix_name', None)
            hit += 1
        info = f'suffix_stats.parquet ({hit} of {(var.bonus != 0).sum()} suffixed variants matched; rest GearQuest mean roll)'
    rolls = con.sql(f"SELECT * FROM read_parquet('{g}/gq_item_rolls.parquet')").df()
    avg = {}
    for item_id, grp in rolls.groupby('item_id'):
        tot = grp.c.fillna(0).sum()
        acc = {}
        for r in grp.itertuples():
            w = (r.c if r.c and not pd.isna(r.c) else 0) / tot if tot > 0 else 1 / len(grp)
            f = roll_midpoint_factor(r.r)
            for k, v in map_stats(as_dict(r.stats)).items():
                acc[k] = acc.get(k, 0) + w * f * v
        avg[item_id] = acc
    for j, r in enumerate(var.itertuples()):
        if r.bonus == 0 or src[j] != 'unknown':
            continue
        acc = avg.get(r.item_id)
        if acc is None:
            continue
        for k, v in acc.items():
            if k in kidx:
                Xs[j, kidx[k]] += v
        src[j] = 'gq_mean_roll'
    # Client (or Wowhead) stats of the exact item+bonus, where recorded, replace base + suffix estimate.
    vstat_src = np.full(len(var), None, dtype=object)
    for j, r in enumerate(var.itertuples()):
        s = vstats.get((int(r.item_id), int(r.bonus)))
        if s is None:
            continue
        armor = items.armor.iat[r.iidx]
        Xs[j] = full_stats(s, 0 if pd.isna(armor) else armor) - X[r.iidx]
        vstat_src[j] = s.stats_source
        if r.bonus != 0:
            src[j] = s.stats_source
    suffixed = var.bonus.values != 0
    has_client = np.array([s is not None for s in vstat_src], dtype=bool)
    n_bonus = int(suffixed.sum())
    info += f'; client/Wowhead stats for {int((suffixed & has_client).sum())} of {n_bonus} suffixed and ' \
            f'{int((~suffixed & has_client).sum())} of {len(var) - n_bonus} plain variants'
    var['suffix_source'] = src
    var['suffix_name'] = suffix_name
    var['variant_stats_source'] = vstat_src
    it = items.set_index('iidx')
    var = var.join(it[['name', 'quality', 'slot', 'iclass', 'subclass', 'req', 'ilvl', 'vendor_price', 'vendor_source',
                       'has_stats', 'armor_class', 'weapon_type', 'allowable_class', 'dps']], on='iidx')
    var['scored'] = (var.has_stats | var.variant_stats_source.notna()) & (var.suffix_source != 'unknown')
    items.attrs['X'] = X
    var.attrs['Xs'] = Xs
    return items, var, info


# ---------------------------------------------------------------------------
# CheapUpgrades rules

def step_lookup(table, L):
    ks = sorted(int(k) for k in table)
    k = max([x for x in ks if x <= L] or [ks[0]])
    return table[str(k)]


def allowed_matrix(sp, df):
    """(n, 60) bool: can this spec's class wear/use the item at level L (CU CanUse + strict armor + ability rules)."""
    n = len(df)
    out = np.zeros((n, 60), dtype=bool)
    ac = df.allowable_class.fillna(-1).astype(np.int64).values
    cls_ok = (ac <= 0) | ((ac & sp['bit']) != 0) | (ac >= 32767)
    iclass = df.iclass.values
    sub = df.subclass.fillna(-1).astype(int).values
    slot = df.slot.values
    req = df.req.fillna(0).astype(int).values
    is_cloak = slot == 'CLOAK'
    strict = (iclass == 4) & np.isin(sub, [1, 2, 3, 4]) & ~is_cloak
    staff_1h = (sub == 14) & np.isin(slot, ['WEAPON', 'WEAPONMAINHAND', 'TWOHWEAPON'])
    ok_rng = ~np.isin(slot, list(RANGED_SLOTS)) | np.isin(sub, [2, 3, 16, 18, 19])
    # the permissions change at a few levels only: one mask per distinct set
    by_perm = {}
    for L in range(1, 61):
        armor = frozenset(step_lookup(sp['perm']['armor'], L))
        pref = step_lookup(sp['perm']['preferred_armor'], L)
        weap = frozenset(step_lookup(sp['perm']['weapons'], L))
        ok = by_perm.get((armor, pref, weap))
        if ok is None:
            ok_arm = (iclass == 4) & (np.isin(sub, list(armor)) | is_cloak | (sub == 0))
            if not sp['is_caster']:
                ok_arm &= ~strict | (sub == pref)
            ok_wep = (iclass == 2) & np.isin(sub, list(weap)) & (sub != 20)
            if sp['cls'] in ('WARRIOR', 'PALADIN', 'HUNTER', 'ROGUE', 'SHAMAN'):
                ok_wep &= ~staff_1h
            if sp['cls'] == 'HUNTER':
                ok_wep &= sub != 16
            ok = by_perm[(armor, pref, weap)] = cls_ok & (ok_arm | ok_wep) & ok_rng
        out[:, L - 1] = ok & (req <= L)
        if sp['spec'] in NO_2H:
            out[:, L - 1] &= slot != 'TWOHWEAPON'
        if not dual_wield(sp['spec'], L):
            out[:, L - 1] &= slot != 'WEAPONOFFHAND'
    return out


def scores(Wsp, K, X, dps, slot):
    """(n, 60) scores: main hand / ranged / off-hand weapon DPS keys by slot; plus the off-hand score of 1H weapons."""
    S = X @ Wsp.T
    wd = Wsp[:, K.index('DPS')] if 'DPS' in K else np.zeros(60)
    wo = Wsp[:, K.index('OFFHAND_DPS')] if 'OFFHAND_DPS' in K else np.zeros(60)
    wr = Wsp[:, K.index('RANGED_DPS')] if 'RANGED_DPS' in K else np.zeros(60)
    rng = np.isin(slot, list(RANGED_SLOTS))
    oh = slot == 'WEAPONOFFHAND'
    wsel = np.where(rng[:, None], wr[None, :], np.where(oh[:, None], wo[None, :], wd[None, :]))
    Smain = S + dps[:, None] * wsel
    Soff = S + dps[:, None] * wo[None, :]
    return Smain.astype(np.float32), Soff.astype(np.float32)


def score_all(a, W, specs, K, items, var):
    X = items.attrs['X']
    # free gear: quest rewards and targeted drops, not random-suffix items
    suffixed = set(var.loc[var.bonus != 0, 'item_id'])
    pool = items[((items.quest_count > 0) | (items.drop_chance >= a.drop_min_chance)) & items.has_stats
                 & ~items.item_id.isin(suffixed)].reset_index(drop=True)
    Xp = X[pool.iidx.values]
    Xv = X[var.iidx.values] + var.attrs['Xs']
    vslot = var.slot.values
    vgroup = np.array([GROUP[s] for s in vslot])
    vreq = var.req.fillna(0).astype(int).values
    vscored = var.scored.values
    Ls = np.arange(1, 61)
    lvl_win = (Ls[None, :] >= np.maximum(vreq, 1)[:, None]) & (Ls[None, :] <= (vreq + a.level_window)[:, None])
    rows = []
    preq = pool.req.fillna(0).astype(int).values
    pslot = pool.slot.values
    pgroup = np.array([GROUP[s] for s in pslot])
    for si, sp in enumerate(specs):
        Wsp = W[si]
        allow_p = allowed_matrix(sp, pool)
        Sp, Sp_off = scores(Wsp, K, Xp, pool.dps.values, pslot)
        # owned per group and level: quantile of positive scores of free gear in [L-w, L]
        own = {k: np.zeros(60, dtype=np.float32) for k in ['HEAD', 'NECK', 'SHOULDER', 'CLOAK', 'CHEST', 'WRIST',
                                                           'HAND', 'WAIST', 'LEGS', 'FEET', 'FINGER', 'TRINKET',
                                                           '2H', 'MH', 'OH', 'RANGED']}
        for L in Ls:
            inwin = (preq <= L) & (preq >= L - a.owned_window) & allow_p[:, L - 1]
            for k in own:
                if k == '2H':
                    m = inwin & (pslot == 'TWOHWEAPON')
                    vals = Sp[m, L - 1]
                elif k == 'MH':
                    m = inwin & np.isin(pslot, ['WEAPON', 'WEAPONMAINHAND'])
                    vals = Sp[m, L - 1]
                elif k == 'OH':
                    m = inwin & np.isin(pslot, ['SHIELD', 'HOLDABLE', 'WEAPONOFFHAND'])
                    vals = Sp[m, L - 1]
                    if dual_wield(sp['spec'], L):
                        vals = np.concatenate([vals, Sp_off[inwin & (pslot == 'WEAPON'), L - 1]])
                else:
                    m = inwin & (pgroup == k)
                    vals = Sp[m, L - 1]
                vals = vals[vals > 0]
                own[k][L - 1] = np.quantile(vals, a.owned_quantile) if len(vals) else 0.0
        # no free item in the window: the character still wears what it had at a lower level
        # (free-gear data is sparse for some slot/level/armor combinations); a slot never
        # filled stays empty (early neck, rings, trinkets, off-hand)
        for k in own:
            for L in Ls[1:]:
                if own[k][L - 1] == 0:
                    own[k][L - 1] = own[k][L - 2]
        can2h = sp['spec'] not in NO_2H
        o2h = own['2H'] if can2h else np.zeros(60, dtype=np.float32)
        pair = own['MH'] + own['OH']
        worn2h = can2h & (o2h > pair)
        oset = np.maximum(o2h, pair)

        allow_v = allowed_matrix(sp, var) & lvl_win & vscored[:, None]
        Sv, Sv_off = scores(Wsp, K, Xv, var.dps.values, vslot)
        old = np.zeros_like(Sv)
        gain = np.full_like(Sv, -np.inf)
        for g in ['HEAD', 'NECK', 'SHOULDER', 'CLOAK', 'CHEST', 'WRIST', 'HAND', 'WAIST', 'LEGS', 'FEET',
                  'FINGER', 'TRINKET', 'RANGED']:
            m = vgroup == g
            old[m] = own[g][None, :]
            gain[m] = Sv[m] - own[g][None, :]
        m = vslot == 'TWOHWEAPON'
        old[m] = oset[None, :]
        gain[m] = Sv[m] - oset[None, :]
        m = np.isin(vslot, ['WEAPON', 'WEAPONMAINHAND'])
        o1 = np.where(worn2h, o2h, own['MH'])
        old[m] = o1[None, :]
        gain[m] = Sv[m] - o1[None, :]
        if any(dual_wield(sp['spec'], L) for L in Ls):
            dw = np.array([dual_wield(sp['spec'], L) for L in Ls]) & ~worn2h
            m1 = vslot == 'WEAPON'
            g2 = np.where(dw[None, :], Sv_off[m1] - own['OH'][None, :], -np.inf)
            better = g2 > gain[m1]
            gain[m1] = np.where(better, g2, gain[m1])
            old[m1] = np.where(better, own['OH'][None, :], old[m1])
        m = np.isin(vslot, ['SHIELD', 'HOLDABLE', 'WEAPONOFFHAND'])
        old[m] = own['OH'][None, :]
        gain[m] = np.where(worn2h[None, :], -np.inf, Sv[m] - own['OH'][None, :])
        pct = np.where(old > 0, 100 * gain / np.where(old > 0, old, 1), 100.0)
        up = allow_v & (Sv > 0) & (gain > 0.001) & (pct >= a.min_gain_pct)
        vi, li = np.nonzero(up)
        rows.append(pd.DataFrame({'vid': vi.astype(np.int32), 'sid': np.int16(si), 'L': (li + 1).astype(np.int32),
                                  'gain': gain[vi, li].astype(np.float32),
                                  'pct': np.minimum(pct[vi, li], 1000).astype(np.float32),
                                  'score': Sv[vi, li].astype(np.float32)}))
        log(f"  {sp['spec']}: {len(vi)} upgrade rows")
    U = pd.concat(rows, ignore_index=True)
    U['grp'] = pd.Categorical([GROUP[s] for s in vslot[U.vid.values]], categories=GROUPS).codes.astype(np.int8)
    return U


def variant_features(U, P, specs, var):
    cls_of = np.array([sp['cls'] for sp in specs])
    f = pd.DataFrame({'vid': U.vid})
    f['d_any_default'] = P[U.sid.values, U.L.values - 1]
    pw = f['d_any_default'].values
    f['gainw'] = pw * np.minimum(U.pct.values, 100)
    f['cls'] = cls_of[U.sid.values]
    agg = f.groupby('vid').agg(d_any_default=('d_any_default', 'sum'),
                               gainw=('gainw', 'sum'), n_classes=('cls', 'nunique')).reset_index()
    agg['gain_pct'] = agg.gainw / agg.d_any_default.where(agg.d_any_default > 0)
    best = U.assign(p=P[U.sid.values, U.L.values - 1]).groupby(['vid', 'sid']).p.sum().reset_index()
    best = best.sort_values('p').groupby('vid').tail(1)
    best['top_spec'] = [specs[s]['spec'] for s in best.sid]
    agg = agg.merge(best[['vid', 'top_spec']], on='vid', how='left')
    return agg.drop(columns='gainw')


# ---------------------------------------------------------------------------

def d_top(a, con, U, P, specs, var):
    """Headline picks: per house, snapshot, spec, level and slot group, the upgrade with the best
    gain per gold (CheapUpgrades' ranking) among variants listed at that snapshot."""
    log('d_top')
    con.register('U_df', U[['vid', 'sid', 'L', 'grp', 'gain']])
    con.execute("CREATE OR REPLACE TABLE U AS SELECT * FROM U_df")
    con.unregister('U_df')
    pop_rows = []
    for si in range(len(specs)):
        for L in range(1, 61):
            pop_rows.append([si, L, P[si, L - 1]])
    con.register('pop_df', pd.DataFrame(pop_rows, columns=['sid', 'L', 'p_default']))
    con.execute("CREATE OR REPLACE TABLE pop AS SELECT * FROM pop_df")
    con.register('var_df', var[['vid', 'item_id', 'bonus']])
    con.execute("CREATE OR REPLACE TABLE vmap AS SELECT * FROM var_df")
    con.execute(f"""
        CREATE OR REPLACE TABLE sv AS
        SELECT s.house, s.snapshot_time, m.vid, s.min_price, s.n_auctions
        FROM snap_var s JOIN vmap m USING (item_id, bonus)
        WHERE s.min_price IS NOT NULL AND s.min_price <= {a.max_price}""")
    con.execute(f"""
        CREATE OR REPLACE TABLE cell_best AS
        SELECT s.house, s.snapshot_time, u.sid, u.L, u.grp,
               arg_max(u.vid, u.gain / ((s.min_price + 0.15 * greatest(5000, u.L * u.L * 250)) / 10000.0)) AS vid,
               max(u.gain / ((s.min_price + 0.15 * greatest(5000, u.L * u.L * 250)) / 10000.0)) AS best_value
        FROM sv s JOIN U u USING (vid)
        GROUP BY ALL""")
    con.execute("""
        CREATE OR REPLACE TABLE dtop AS
        SELECT c.house, c.snapshot_time, c.vid, sum(p.p_default) AS d_top_default, count(*) AS top_cells
        FROM cell_best c JOIN pop p USING (sid, L)
        GROUP BY ALL""")
    n = con.sql("SELECT count(*) FROM dtop").fetchone()[0]
    log(f'dtop rows {n}')


# ---------------------------------------------------------------------------

def design(df, cols, cats):
    X = df[cols].astype(float).copy()
    for c in cats:
        X = X.join(pd.get_dummies(df[c].astype(str), prefix=c, dtype=float))
    return X


def listing_frame(a, con, var):
    """One row per new auction with its features at its first snapshot and its outcome."""
    vf = var[['vid', 'item_id', 'bonus', 'req', 'ilvl', 'quality', 'slot', 'vendor_price', 'scored',
              'd_any_default', 'n_classes', 'gain_pct']]
    con.register('vf_df', vf)
    con.execute("CREATE OR REPLACE TABLE vf AS SELECT * FROM vf_df")
    df = con.sql("""
        WITH ia AS (SELECT house, snapshot_time, item_id, sum(n_auctions) AS n_item FROM snap_var GROUP BY ALL)
        SELECT x.house, x.auction_id, x.first_seen, x.unit_price, x.sale_strict, x.sale_8h, x.p_sale_8h,
               x.last_seen, x.van_long, v.*,
               sv.min_price AS var_min, sv.n_auctions AS n_var, ia.n_item,
               (x.unit_price <= sv.min_price) AS is_cheapest,
               coalesce(d.d_top_default, 0) AS d_top_default
        FROM auctions x
        JOIN snaps s ON s.house = x.house AND s.snapshot_time = x.first_seen
        JOIN vf v USING (item_id, bonus)
        LEFT JOIN snap_var sv ON sv.house = x.house AND sv.snapshot_time = x.first_seen
                             AND sv.item_id = x.item_id AND sv.bonus = x.bonus
        LEFT JOIN ia ON ia.house = x.house AND ia.snapshot_time = x.first_seen AND ia.item_id = x.item_id
        LEFT JOIN dtop d ON d.house = x.house AND d.snapshot_time = x.first_seen AND d.vid = v.vid
        WHERE x.is_new AND x.first_seen <= s.last_snap - INTERVAL 8 HOUR
    """).df()
    df['d_top_default'] = np.where(df.is_cheapest.fillna(False), df['d_top_default'], 0.0)
    return add_feats(df)


def add_feats(df):
    df['log_price'] = np.log(df.unit_price.clip(lower=1))
    df['vendor_missing'] = df.vendor_price.isna().astype(float)
    df['log_vendor'] = np.log(df.vendor_price.fillna(0).clip(lower=1))
    df['log_n_var'] = np.log1p(df.n_var.fillna(1))
    df['log_n_item'] = np.log1p(df.n_item.fillna(1))
    df['price_rel'] = np.log(df.unit_price / df.var_min.where(df.var_min > 0)).fillna(0).clip(0, 5)
    df['req'] = df.req.fillna(0)
    df['ilvl'] = df.ilvl.fillna(df.req)
    df['unscored'] = (~df.scored.astype(bool)).astype(float)
    for c in ('d_any_default', 'd_top_default'):
        df['l' + c] = np.log10(df[c].astype(float) + 1e-5)
    df['gain_pct'] = df.gain_pct.fillna(0)
    df['n_classes'] = df.n_classes.fillna(0)
    return df


BASE = ['req', 'ilvl', 'log_price', 'log_vendor', 'vendor_missing', 'log_n_var', 'log_n_item', 'price_rel']
BASE_CATS = ['quality', 'slot']
MODEL_FEATS = ['ld_any_default', 'ld_top_default', 'n_classes', 'gain_pct', 'unscored']
SUFFIX_PREMIUM_116 = 0.5  # share of the cross-house suffix premium that shows in 116's prices


def fit(train, cols, cats, target, sample=400000, seed=1):
    """Standardised logistic regression on (at most `sample` rows of) train: (model, scaler, columns)."""
    tr = train.sample(n=min(sample, len(train)), random_state=seed) if len(train) > sample else train
    Xtr = design(tr, cols, cats)
    sc = StandardScaler().fit(Xtr)
    m = LogisticRegression(max_iter=2000, C=1.0).fit(sc.transform(Xtr), tr[target].astype(int))
    return m, sc, list(Xtr.columns)


def train_models(a, con, var):
    """Per house: p(strict sale within 8h of listing) from the base and demand features, fitted on the
    listings first seen before --split."""
    log('sell model: listings')
    split = pd.Timestamp(a.split)
    lf = listing_frame(a, con, var)
    models = {}
    for house in (110, 116):
        d = lf[lf.house == house]
        models[house] = fit(d[d.first_seen < split], BASE + MODEL_FEATS, BASE_CATS, 'sale_8h')
    return models

# ---------------------------------------------------------------------------

def candidates(a, con, var, U, P, models, sm=None):
    """Gear flips from the latest snapshots: buy on 110, list on 116 (or relist on 110)."""
    log('candidates')
    # deposit estimate where Battle.net has no vendor price: 1.25x a fit on item level, quality and slot
    vp = var[var.vendor_price.notna() & (var.vendor_price > 0)].drop_duplicates('item_id')
    Xv = design(vp.assign(ilvl=vp.ilvl.fillna(vp.req)), ['ilvl'], ['quality', 'slot'])
    lr = LinearRegression().fit(Xv, np.log(vp.vendor_price))
    allv = var.assign(ilvl=var.ilvl.fillna(var.req))
    est = np.exp(lr.predict(design(allv, ['ilvl'], ['quality', 'slot']).reindex(columns=Xv.columns, fill_value=0)))
    var = var.assign(vendor_est=np.where(var.vendor_price.notna(), var.vendor_price, 1.25 * est),
                     vendor_is_est=var.vendor_price.isna())

    latest = con.sql("""SELECT * FROM sv WHERE (house, snapshot_time) IN
                        (SELECT house, max(snapshot_time) FROM sv GROUP BY house)""").df()
    hist = con.sql("""
        SELECT a.house, m.vid,
               count(*) FILTER (a.sale_strict) AS strict_sales,
               count(*) FILTER (a.sale_8h) AS sales_8h,
               count(*) FILTER (a.is_new) AS new_listings,
               median(a.unit_price) FILTER (a.sale_strict) AS sale_med,
               min(a.unit_price) FILTER (a.sale_strict) AS sale_min,
               max(a.unit_price) FILTER (a.sale_strict) AS sale_max,
               quantile_cont(a.unit_price, 0.25) FILTER (a.sale_strict) AS sale_p25
        FROM auctions a JOIN vmap m USING (item_id, bonus) GROUP BY ALL""").df()
    # Suffix premium: a suffix's mean log price relative to its item's mean, over strict sales of
    # items with >= 5 suffixed sales (both houses; 110 dominates). On 116 it holds at about half
    # strength (out-of-sample slope 0.5, r 0.32, 2026-12-04), hence SUFFIX_PREMIUM_116.
    prem = con.sql("""
        WITH s AS (SELECT house, item_id, bonus, ln(unit_price) AS lp FROM auctions
                   WHERE sale_strict AND bonus <> 0 AND unit_price > 0),
        d AS (SELECT *, lp - avg(lp) OVER (PARTITION BY house, item_id) AS dev,
                     count(*) OVER (PARTITION BY house, item_id) AS ni FROM s)
        SELECT bonus, avg(dev) AS prem FROM d WHERE ni >= 5 GROUP BY bonus""").df()
    prem = dict(zip(prem.bonus.astype(int), prem.prem.astype(float)))
    con.register('prem_df', pd.DataFrame({'bonus': list(prem), 'prem': list(prem.values())}))
    # 116 history of a suffixed item pooled over its suffixes, prices normalised to a neutral suffix
    hist_item = con.sql(f"""
        SELECT a.item_id,
               count(*) FILTER (a.sale_strict) AS strict_sales,
               count(*) FILTER (a.sale_8h) AS sales_8h,
               count(*) FILTER (a.is_new) AS new_listings,
               count(DISTINCT a.bonus) FILTER (a.sale_strict) AS sold_suffixes,
               median(a.unit_price / exp({SUFFIX_PREMIUM_116} * coalesce(p.prem, 0))) FILTER (a.sale_strict) AS sale_med,
               min(a.unit_price / exp({SUFFIX_PREMIUM_116} * coalesce(p.prem, 0))) FILTER (a.sale_strict) AS sale_min,
               max(a.unit_price / exp({SUFFIX_PREMIUM_116} * coalesce(p.prem, 0))) FILTER (a.sale_strict) AS sale_max,
               quantile_cont(a.unit_price / exp({SUFFIX_PREMIUM_116} * coalesce(p.prem, 0)), 0.25)
                 FILTER (a.sale_strict) AS sale_p25
        FROM auctions a LEFT JOIN prem_df p USING (bonus)
        WHERE a.house = 116 AND a.bonus <> 0 GROUP BY ALL""").df().set_index('item_id')
    # second cheapest on each house now, and the item's auction count
    second = con.sql("""
        WITH l AS (SELECT g.house, m.vid, a.unit_price FROM auctions a JOIN vmap m USING (item_id, bonus)
                   JOIN (SELECT house, max(last_seen) AS t FROM auctions GROUP BY house) g
                     ON g.house = a.house AND a.last_seen = g.t)
        SELECT house, vid, list(unit_price ORDER BY unit_price)[2] AS second_price FROM l GROUP BY ALL""").df()
    nitem = con.sql("""SELECT house, item_id, sum(n_auctions) AS n_item FROM snap_var
                       WHERE (house, snapshot_time) IN (SELECT house, max(snapshot_time) FROM snap_var GROUP BY house)
                       GROUP BY ALL""").df()
    # best headline value per cell now, excluding each variant itself: value of the best other variant
    cells = con.sql("""
        WITH l AS (SELECT * FROM sv WHERE (house, snapshot_time) IN (SELECT house, max(snapshot_time) FROM sv GROUP BY house)),
        v AS (SELECT l.house, u.sid, u.L, u.grp, u.vid,
                     u.gain / ((l.min_price + 0.15 * greatest(5000, u.L * u.L * 250)) / 10000.0) AS value
              FROM l JOIN U u USING (vid)),
        r AS (SELECT *, row_number() OVER (PARTITION BY house, sid, L, grp ORDER BY value DESC) AS rn FROM v)
        SELECT house, sid, L, grp, max(value) FILTER (rn = 1) AS best, max(vid) FILTER (rn = 1) AS best_vid,
               coalesce(max(value) FILTER (rn = 2), 0) AS second
        FROM r WHERE rn <= 2 GROUP BY ALL""").df()
    cells_h = {h: c for h, c in cells.groupby('house')}
    Pdef = P

    # pandas rows as plain dicts: the loop below looks up a few hundred thousand of them
    b110 = latest[latest.house == 110].set_index('vid').to_dict('index')
    l116 = latest[latest.house == 116].set_index('vid').to_dict('index')
    h116 = hist[hist.house == 116].set_index('vid').to_dict('index')
    h110 = hist[hist.house == 110].set_index('vid').to_dict('index')
    s110 = second[second.house == 110].set_index('vid').to_dict('index')
    hist_item = hist_item.to_dict('index')
    ni = {(r.house, r.item_id): r.n_item for r in nitem.itertuples()}
    vv = var.set_index('vid').to_dict('index')
    rows, feats, xrows, xrows_med, med_prices = [], [], [], [], []
    # (route, vid, buy): every variant listed on 110 for 110->116 and 110->110,
    # and every variant listed on 116 for 116->110 (bought at Booty Bay)
    starts = []
    for vid, r in b110.items():
        if not pd.isna(r['min_price']):
            starts += [('110->116', vid, float(r['min_price'])), ('110->110', vid, float(r['min_price']))]
    for vid, r in l116.items():
        if not pd.isna(r['min_price']):
            starts.append(('116->110', vid, float(r['min_price'])))

    # each variant's upgrade rows joined to the house's cells once, as arrays, for d_top_at
    # (every variant: values.csv prices those not listed now too)
    need = U[U.vid.isin(set(vv))]
    dt_rows = {}
    for house, ch in cells_h.items():
        j = need.merge(ch, on=['sid', 'L', 'grp'], how='left')
        other = np.nan_to_num(np.where(j.best_vid == j.vid, j.second, j.best).astype(float), nan=0.0)
        gain, lv, sid = j.gain.values, j.L.values, j.sid.values
        for vid, idx in j.groupby('vid').indices.items():
            dt_rows[(house, vid)] = (gain[idx], lv[idx], sid[idx], other[idx])

    def d_top_at(house, vid, price):
        r = dt_rows.get((house, vid))
        if r is None:
            return 0.0
        gain, lv, sid, other = r
        val = gain / ((price + 0.15 * np.maximum(5000, lv * lv * 250)) / 10000.0)
        win = (val >= other) & (price <= a.max_price)
        return float(Pdef[sid[win], lv[win] - 1].sum())

    def history_for(route, vid, v):
        """The sell house's history of a variant for a route, the cheapest competing copy there
        (cur), and the route's cut, deposit rate, house and copies listed now; None when the
        history is too thin for the route."""
        hist_src = 'variant'
        if route == '110->116':
            if vid in h116 and h116[vid]['strict_sales'] >= 3:
                h = h116[vid]
            elif v['bonus'] != 0 and v['item_id'] in hist_item and hist_item[v['item_id']]['strict_sales'] >= 3:
                # too few sales of this suffix: the item's 116 history over all its suffixes,
                # priced for this suffix with its premium
                scale = math.exp(SUFFIX_PREMIUM_116 * prem.get(int(v['bonus']), 0.0))
                hi = hist_item[v['item_id']]
                h = dict(hi)
                for col in ('sale_med', 'sale_min', 'sale_max', 'sale_p25'):
                    h[col] = hi[col] * scale
                hist_src = f"item ({int(hi['sold_suffixes'])} suffixes, x{scale:.2f})"
            else:
                return None
            cur = float(l116[vid]['min_price']) if vid in l116 and not pd.isna(l116[vid]['min_price']) else None
            return dict(h=h, hist_src=hist_src, cur=cur, cut=0.15, dep_rate=1.0, house=116,
                        n_now=(l116[vid]['n_auctions'] if vid in l116 else 0))
        if vid not in h110 or h110[vid]['strict_sales'] < 5:
            return None
        if route == '116->110':
            # sold on 110 (5% cut, 20% deposit at 8h): the variant's own 110 sales,
            # listed 1c under the cheapest copy there
            cur = float(b110[vid]['min_price']) if vid in b110 and not pd.isna(b110[vid]['min_price']) else None
            n_now = b110[vid]['n_auctions'] if vid in b110 else 0
        else:
            # resold on 110: 1c under the second cheapest copy, the cheapest being the one bought
            sec = s110[vid]['second_price'] if vid in s110 else None
            cur = float(sec) if sec is not None and not pd.isna(sec) else None
            n_now = (b110[vid]['n_auctions'] - 1) if vid in b110 else 0
        return dict(h=h110[vid], hist_src=hist_src, cur=cur, cut=0.05, dep_rate=0.2, house=110, n_now=n_now)

    def feat_for(route, vid, v, house, price, n_now):
        dt = d_top_at(house, vid, price)
        vp = v['vendor_price']
        return dt, {
            'req': v['req'] if not pd.isna(v['req']) else 0, 'ilvl': v['ilvl'] if not pd.isna(v['ilvl']) else v['req'],
            'log_price': math.log(max(price, 1)), 'log_vendor': math.log(max(vp or 1, 1)) if not pd.isna(vp) else 0.0,
            'vendor_missing': float(pd.isna(vp)), 'log_n_var': math.log1p(n_now + 1),
            'log_n_item': math.log1p(ni.get((house, v['item_id']), 0) + (1 if route != '110->110' else 0)),
            'price_rel': 0.0, 'ld_any_default': math.log10(v['d_any_default'] + 1e-5),
            'ld_top_default': math.log10(dt + 1e-5), 'n_classes': v['n_classes'], 'gain_pct': v['gain_pct'],
            'unscored': float(not v['scored']), 'quality': v['quality'], 'slot': v['slot']}

    def describe(route, vid, v, hs):
        h = hs['h']
        return {'route': route, 'vid': vid, 'item_id': v['item_id'], 'bonus': v['bonus'], 'name': v['name'],
                'suffix': v['suffix_name'] if isinstance(v['suffix_name'], str) else
                          ('—' if v['bonus'] == 0 else f"bonus {v['bonus']}"),
                'suffix_source': v['suffix_source'], 'req': v['req'], 'ilvl': v['ilvl'], 'quality': v['quality'],
                'slot': v['slot'], 'deposit': hs['dep_rate'] * float(v['vendor_est']),
                'deposit_est': bool(v['vendor_is_est']),
                'top_spec': ('unscored' if not v['scored'] else v['top_spec'] if isinstance(v['top_spec'], str)
                             else 'no upgrade'),
                'emp_8h': h['sales_8h'] / max(1, h['new_listings']), 'strict_sales': int(h['strict_sales']),
                'sales_8h': int(h['sales_8h']), 'new_listings': int(h['new_listings']), 'hist_source': hs['hist_src'],
                'sale_min': h['sale_min'], 'sale_p25': h['sale_p25'], 'sale_med': h['sale_med'],
                'sale_max': h['sale_max'], 'n_now_dest': int(hs['n_now'])}

    for route, vid, buy in starts:
        v = vv[vid]
        hs = history_for(route, vid, v)
        if hs is None:
            continue
        h = hs['h']
        price = float(h['sale_p25'])
        if hs['cur'] is not None:
            price = min(price, hs['cur'] - 1)
        if route == '116->110' and buy > 0.7 * price:
            continue
        if route == '110->110' and buy > 0.7 * float(h['sale_med']):
            continue
        cut, house = hs['cut'], hs['house']
        net = price * (1 - cut) - buy
        if net <= 0:
            continue
        row = describe(route, vid, v, hs)
        be = row['deposit'] / (row['deposit'] + net)
        dt, feat = feat_for(route, vid, v, house, price, hs['n_now'])
        feats.append(feat)
        if sm is not None:
            base = dict(feat, house=house, item_id=int(v['item_id']), bonus=int(v['bonus']),
                        route=route, sale_med=float(h['sale_med']))
            xrows.append(dict(base, unit_price=price))
            # also at the median sale, where wow-trade may list instead
            med = max(price, float(h['sale_med'])) if not pd.isna(h['sale_med']) else price
            med_prices.append(med)
            xrows_med.append(dict(base, unit_price=med, log_price=math.log(max(med, 1)),
                                  ld_top_default=math.log10(d_top_at(house, vid, med) + 1e-5)))
        row.update(buy=buy, list_price=price, net=net, p_sell_8h=0.0, break_even=be, exp_profit=0.0,
                   d_any=v['d_any_default'], d_top_at_price=dt, house=house)
        rows.append(row)
    # the logistic model's p, one batch per house
    p_log = np.zeros(len(rows))
    fh = np.array([r['house'] for r in rows])
    for house in np.unique(fh):
        idx = np.nonzero(fh == house)[0]
        m, sc, cols = models[house]
        Xc = design(pd.DataFrame([feats[i] for i in idx]), BASE + MODEL_FEATS, BASE_CATS).reindex(columns=cols, fill_value=0)
        p_log[idx] = m.predict_proba(sc.transform(Xc))[:, 1]
    for r, p in zip(rows, p_log):
        del r['house']
        r['p_sell_8h'] = float(p)
        r['exp_profit'] = r['p_sell_8h'] * r['net'] - (1 - r['p_sell_8h']) * r['deposit']
    pricer = peer_pricer(a, con)

    # values.csv, the bargain table's input (wow-trade values): every variant with enough history
    # on a route's sell house, listed at what similar gear sells for there (the lower of the peer
    # and network prices, at most the highest strict sale, 1c under a cheaper copy on 116), with
    # the sell model's p at that price. The buy is unknown: the user's scan finds it.
    vrows, vcur = [], []
    for vid, v in vv.items():
        for route in ('110->116', '110->110', '116->110'):
            hs = history_for(route, vid, v)
            if hs is not None:
                vrows.append(describe(route, vid, v, hs))
                vcur.append(hs['cur'] if route == '110->116' else None)
    if vrows:
        d = pricer(pd.DataFrame(vrows))
        fair = np.fmin(d.peer_fair.astype(float).fillna(np.inf), d.net_fair.astype(float).fillna(np.inf))
        lst = np.fmin(fair, d.sale_max.astype(float).fillna(np.inf))
        cur = np.array([np.inf if x is None else x - 1 for x in vcur])
        d['list_price'] = np.floor(np.fmin(lst, cur))
        d = d[np.isfinite(d.list_price) & (d.list_price > 0)].reset_index(drop=True)
        vx = []
        for r in d.itertuples(index=False):
            v = vv[r.vid]
            house = int(r.route.split('->')[1])
            _, feat = feat_for(r.route, r.vid, v, house, float(r.list_price), r.n_now_dest)
            vx.append(dict(feat, house=house, item_id=int(r.item_id), bonus=int(r.bonus), route=r.route,
                           sale_med=float(r.sale_med), unit_price=float(r.list_price)))
        d['p_sell_8h'] = sm.score(vx) if sm is not None else d.emp_8h
        d.to_csv(os.path.join(a.out, 'values.csv'), index=False)
        log(f'values: {len(d)} variant routes priced for the bargain table')

    c = pd.DataFrame(rows)
    if c.empty:
        return
    # the destination's own record (8h sales / new listings of this item+bonus over
    # the window) must clear break-even, or with --sell-model xgb or dnn that model's p;
    # with --margin the logistic model's p must clear it by the margin too
    if sm is not None:
        c['xgb_p_sell_8h'] = sm.score(xrows)
        c['xgb_med_price'] = med_prices
        c['xgb_p_sell_8h_med'] = sm.score(xrows_med)
        c = c[c.xgb_p_sell_8h >= c.break_even].copy()
    else:
        c = c[c.emp_8h >= c.break_even].copy()
    if a.margin is not None:
        c = c[c.p_sell_8h >= c.break_even + a.margin].copy()
    c['roi_8h'] = c.exp_profit / c.buy
    c = pricer(c)
    c = c.sort_values('exp_profit', ascending=False)
    c.to_csv(os.path.join(a.out, 'candidates_all.csv'), index=False)


NET_K = 3  # the key's own sales' weight against the price network (deploy-research/gear/pricebench.py)


def peer_pricer(a, con):
    """Returns add(c), which gives each row (route, item_id, bonus) two prices of what similar gear
    sells for on its route's sell house, as of the latest snapshot, for wow-trade's list-price limits
    and the bargain table; the price network is trained once here:
    - peer_fair (nn/peers.py; empty when no group prices it), with peer_level (0 the item's other
      suffixes, 1-3 wider groups of similar gear, -1 the key's own sales alone), peer_n_key and
      peer_dropped (own sales counted, and dropped as one-off outliers);
    - net_fair (nn/pricenet.py): the key's own median sale shrunk toward the price network's estimate
      from its stats and the specs that want it, (n x own + NET_K x network) / (n + NET_K), the mean
      of two trainings."""
    sys.path.insert(0, os.path.join(HERE, 'nn'))
    import peers
    import pricenet
    peers.prepare(con, os.path.join(a.gear_dir, 'suffix_names.parquet'))
    now = pd.Timestamp(con.sql("SELECT max(snapshot_time) FROM snaps").fetchone()[0])
    f = peers.fair_asof(con, now)[['house', 'item_id', 'bonus', 'fair', 'peer_level', 'n_key', 'n_dropped']]
    f = f.rename(columns={'fair': 'peer_fair', 'n_key': 'peer_n_key', 'n_dropped': 'peer_dropped'})
    for k in ('item_id', 'bonus', 'house'):
        f[k] = f[k].astype('int64')
    T = pricenet.item_table(con)
    S = pricenet.sales(con)
    fs = [pricenet.fit(S, T, seed=s, epochs=150, patience=10, warm=getattr(a, 'warm', None), name=f'pricenet-seed{s}')
          for s in (1, 2)]
    own = S.groupby(['house', 'item_id', 'bonus']).lp.agg(['median', 'size']).reset_index()
    import addonnet
    try:
        log(addonnet.write(con, a.item_data, a.out, T, lambda rows: np.mean([fn(rows) for fn in fs], axis=0), own,
                           NET_K, pricenet.STATS, time.time()))
    except Exception as e:  # the addon's network is a side output: the model's own results stand without it
        log(f'addon network failed: {e!r}')

    def add(c):
        c = c.drop(columns=[x for x in ('house',) if x in c]).copy()
        c['house'] = c.route.str.split('->').str[1].astype(int)
        for k in ('item_id', 'bonus', 'house'):
            c[k] = c[k].astype('int64')
        c = c.merge(f, on=['house', 'item_id', 'bonus'], how='left')
        net = np.mean([fn(c) for fn in fs], axis=0)
        o = c[['house', 'item_id', 'bonus']].merge(own, on=['house', 'item_id', 'bonus'], how='left')
        n = o['size'].fillna(0).values
        c['net_fair'] = np.exp((n * o['median'].fillna(0).values + NET_K * net) / (n + NET_K))
        log(f'peer price: {c.peer_fair.notna().sum()} of {len(c)} rows priced by similar gear; network price for all')
        return c.drop(columns='house')
    return add

if __name__ == '__main__':
    main()
