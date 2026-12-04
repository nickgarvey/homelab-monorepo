#!/usr/bin/env python3
# Gear demand model for WoW Forever: scores every listed gear item+suffix the way the CheapUpgrades addon does for the popular levelling specs, backtests the demand features against sales and price moves on houses 110 and 116, and lists gear flips.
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
from scipy.stats import spearmanr
from sklearn.ensemble import HistGradientBoostingClassifier
from sklearn.linear_model import LogisticRegression, PoissonRegressor, LinearRegression
from sklearn.metrics import roc_auc_score
from sklearn.preprocessing import StandardScaler

HERE = os.path.dirname(os.path.abspath(__file__))

# ---------------------------------------------------------------------------
# Population: who is shopping. Every number here is an assumption; the report
# prints them and the prior sensitivity runs swap the level prior.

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


def level_prior(kind):
    """Share of characters at each level 1..60 (index 0 = level 1).
    default: Raider.IO median level 22 (level 10+ characters), 5% at 60, an
    exponential fall-off from 10 fitted to that median; levels 5-9 at half the
    level-10 density (they shop little); levels 1-4 zero."""
    L = np.arange(1, 61)
    at60, median, low = 0.05, 22, 0.5
    if kind == 'flat':
        p = np.where(L >= 10, 1.0, 0.0)
        return p / p.sum()
    if kind == 'at60_15':
        at60 = 0.15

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
    if kind == 'steep':
        tau /= 2
    elif kind == 'shallow':
        tau *= 2
    d = build(tau)
    d[4:9] = d[9] * low
    return d / d.sum()


PRIORS = ['default', 'flat', 'steep', 'shallow', 'at60_15']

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
    p.add_argument('--budget-min', type=int, default=50000)
    p.add_argument('--budget-max', type=int, default=100000)
    p.add_argument('--margin', type=float, default=0.10, help='sell prob must beat break-even by this (absolute)')
    p.add_argument('--item-data', help='`wow-addons item-data export` directory (items.parquet, variants.parquet); '
                   'default <gear-dir>/itemdata')
    p.add_argument('--wowhead-items', default=os.path.join(HERE, 'itemdata', 'wowhead-missing.jsonl'),
                   help='Wowhead tooltips of items the game client never loaded (plain items only)')
    a = p.parse_args()
    a.item_data = a.item_data or os.path.join(a.gear_dir, 'itemdata')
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

    W, specs, K = load_weights(a)
    items, variants, suffix_info = load_items(a, con, K)
    pops = {k: population(specs, k) for k in PRIORS}
    log(f'{len(items)} items, {len(variants)} listed variants; suffix source: {suffix_info}')

    U, owned = score_all(a, W, specs, K, items, variants)
    log(f'{len(U)} upgrade rows')
    vfeat = variant_features(U, pops, specs, variants)
    variants = variants.merge(vfeat, on='vid', how='left')
    for c in vfeat.columns:
        if c not in ('vid', 'top_spec'):
            variants[c] = variants[c].fillna(0)
    variants.to_parquet(os.path.join(a.out, 'variants.parquet'))
    owned.to_parquet(os.path.join(a.out, 'owned_baseline.parquet'))

    d_top(a, con, U, pops, specs, variants)
    results = backtest(a, con, variants)
    cands = candidates(a, con, variants, U, pops, specs, results)
    write_outputs(a, results, cands, variants, specs, pops, suffix_info)
    write_report(a, con, results, cands, variants, len(U), suffix_info)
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


def population(specs, prior):
    lp = level_prior(prior)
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
    var = con.sql("SELECT item_id, bonus, count(*) AS snap_rows FROM snap_var GROUP BY ALL").df()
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
    n_bonus = int((var.bonus != 0).sum())
    n_client = int(sum(1 for j in range(len(var)) if var.bonus.iat[j] != 0 and vstat_src[j] is not None))
    info += f'; client/Wowhead stats for {n_client} of {n_bonus} suffixed and ' \
            f'{int(sum(1 for j in range(len(var)) if var.bonus.iat[j] == 0 and vstat_src[j] is not None))} ' \
            f'of {len(var) - n_bonus} plain variants'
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
    for L in range(1, 61):
        armor = set(step_lookup(sp['perm']['armor'], L))
        pref = step_lookup(sp['perm']['preferred_armor'], L)
        weap = set(step_lookup(sp['perm']['weapons'], L))
        ok_arm = (iclass == 4) & (np.isin(sub, list(armor)) | is_cloak | (sub == 0))
        if not sp['is_caster']:
            strict = (iclass == 4) & np.isin(sub, [1, 2, 3, 4]) & ~is_cloak
            ok_arm &= ~strict | (sub == pref)
        ok_wep = (iclass == 2) & np.isin(sub, list(weap)) & (sub != 20)
        if sp['cls'] in ('WARRIOR', 'PALADIN', 'HUNTER', 'ROGUE', 'SHAMAN'):
            ok_wep &= ~((sub == 14) & np.isin(slot, ['WEAPON', 'WEAPONMAINHAND', 'TWOHWEAPON']))
        if sp['cls'] == 'HUNTER':
            ok_wep &= sub != 16
        ok_rng = ~np.isin(slot, list(RANGED_SLOTS)) | np.isin(sub, [2, 3, 16, 18, 19])
        out[:, L - 1] = cls_ok & (ok_arm | ok_wep) & ok_rng & (req <= L)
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
    owned_rows = []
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
        for k, v in own.items():
            for L in Ls:
                owned_rows.append((sp['spec'], int(L), k, float(v[L - 1])))
        for L in Ls:
            owned_rows.append((sp['spec'], int(L), 'SET', float(oset[L - 1])))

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
    owned = pd.DataFrame(owned_rows, columns=['spec', 'L', 'slot', 'owned_score'])
    return U, owned


def variant_features(U, pops, specs, var):
    cls_of = np.array([sp['cls'] for sp in specs])
    f = pd.DataFrame({'vid': U.vid})
    for k, P in pops.items():
        f[f'd_any_{k}'] = P[U.sid.values, U.L.values - 1]
    pw = f['d_any_default'].values
    f['gainw'] = pw * np.minimum(U.pct.values, 100)
    f['cls'] = cls_of[U.sid.values]
    agg = f.groupby('vid').agg(**{f'd_any_{k}': (f'd_any_{k}', 'sum') for k in pops},
                               gainw=('gainw', 'sum'), n_classes=('cls', 'nunique')).reset_index()
    agg['gain_pct'] = agg.gainw / agg.d_any_default.where(agg.d_any_default > 0)
    best = U.assign(p=pops['default'][U.sid.values, U.L.values - 1]).groupby(['vid', 'sid']).p.sum().reset_index()
    best = best.sort_values('p').groupby('vid').tail(1)
    best['top_spec'] = [specs[s]['spec'] for s in best.sid]
    agg = agg.merge(best[['vid', 'top_spec']], on='vid', how='left')
    return agg.drop(columns='gainw')


# ---------------------------------------------------------------------------

def d_top(a, con, U, pops, specs, var):
    """Headline picks: per house, snapshot, spec, level and slot group, the upgrade with the best
    gain per gold (CheapUpgrades' ranking) among variants listed at that snapshot."""
    log('d_top')
    con.register('U_df', U[['vid', 'sid', 'L', 'grp', 'gain']])
    con.execute("CREATE OR REPLACE TABLE U AS SELECT * FROM U_df")
    con.unregister('U_df')
    pop_rows = []
    for si in range(len(specs)):
        for L in range(1, 61):
            pop_rows.append([si, L] + [pops[k][si, L - 1] for k in PRIORS])
    con.register('pop_df', pd.DataFrame(pop_rows, columns=['sid', 'L'] + [f'p_{k}' for k in PRIORS]))
    con.execute("CREATE OR REPLACE TABLE pop AS SELECT * FROM pop_df")
    con.register('var_df', var[['vid', 'item_id', 'bonus']])
    con.execute("CREATE OR REPLACE TABLE vmap AS SELECT * FROM var_df")
    con.execute(f"""
        CREATE OR REPLACE TABLE sv AS
        SELECT s.house, s.snapshot_time, m.vid, s.min_price, s.n_auctions
        FROM snap_var s JOIN vmap m USING (item_id, bonus)
        WHERE s.min_price IS NOT NULL AND s.min_price <= {a.max_price}""")
    psum = ', '.join(f'sum(p.p_{k}) AS d_top_{k}' for k in PRIORS)
    con.execute(f"""
        CREATE OR REPLACE TABLE cell_best AS
        SELECT s.house, s.snapshot_time, u.sid, u.L, u.grp,
               arg_max(u.vid, u.gain / ((s.min_price + 0.15 * greatest(5000, u.L * u.L * 250)) / 10000.0)) AS vid,
               max(u.gain / ((s.min_price + 0.15 * greatest(5000, u.L * u.L * 250)) / 10000.0)) AS best_value
        FROM sv s JOIN U u USING (vid)
        GROUP BY ALL""")
    con.execute(f"""
        CREATE OR REPLACE TABLE dtop AS
        SELECT c.house, c.snapshot_time, c.vid, {psum}, count(*) AS top_cells
        FROM cell_best c JOIN pop p USING (sid, L)
        GROUP BY ALL""")
    n = con.sql("SELECT count(*) FROM dtop").fetchone()[0]
    log(f'dtop rows {n}')


# ---------------------------------------------------------------------------

def auc(y, p):
    try:
        return roc_auc_score(y, p)
    except ValueError:
        return float('nan')


def top_decile(y, p):
    if len(y) < 20:
        return float('nan')
    k = max(1, len(y) // 10)
    idx = np.argsort(-p, kind='stable')[:k]
    return float(np.mean(y[idx]))


def design(df, cols, cats):
    X = df[cols].astype(float).copy()
    for c in cats:
        X = X.join(pd.get_dummies(df[c].astype(str), prefix=c, dtype=float))
    return X


def listing_frame(a, con, var):
    """One row per new auction with its features at its first snapshot and its outcome."""
    vf = var[['vid', 'item_id', 'bonus', 'req', 'ilvl', 'quality', 'slot', 'vendor_price', 'scored',
              'd_any_default', 'n_classes', 'gain_pct'] + [f'd_any_{k}' for k in PRIORS if k != 'default']]
    con.register('vf_df', vf)
    con.execute("CREATE OR REPLACE TABLE vf AS SELECT * FROM vf_df")
    dt_cols = ', '.join(f'coalesce(d.d_top_{k}, 0) AS d_top_{k}' for k in PRIORS)
    df = con.sql(f"""
        WITH ia AS (SELECT house, snapshot_time, item_id, sum(n_auctions) AS n_item FROM snap_var GROUP BY ALL)
        SELECT x.house, x.auction_id, x.first_seen, x.unit_price, x.sale_strict, x.sale_8h,
               x.last_seen, x.van_long, v.*,
               sv.min_price AS var_min, sv.n_auctions AS n_var, ia.n_item,
               (x.unit_price <= sv.min_price) AS is_cheapest,
               sv.min_price <= {a.max_price} AS under_max,
               {dt_cols}
        FROM auctions x
        JOIN snaps s ON s.house = x.house AND s.snapshot_time = x.first_seen
        JOIN vf v USING (item_id, bonus)
        LEFT JOIN snap_var sv ON sv.house = x.house AND sv.snapshot_time = x.first_seen
                             AND sv.item_id = x.item_id AND sv.bonus = x.bonus
        LEFT JOIN ia ON ia.house = x.house AND ia.snapshot_time = x.first_seen AND ia.item_id = x.item_id
        LEFT JOIN dtop d ON d.house = x.house AND d.snapshot_time = x.first_seen AND d.vid = v.vid
        WHERE x.is_new AND x.first_seen <= s.last_snap - INTERVAL 8 HOUR
    """).df()
    for k in PRIORS:
        df[f'd_top_{k}'] = np.where(df.is_cheapest.fillna(False), df[f'd_top_{k}'], 0.0)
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
    for c in [c for c in df.columns if c.startswith('d_any_') or c.startswith('d_top_')]:
        df['l' + c] = np.log10(df[c].astype(float) + 1e-5)
    df['gain_pct'] = df.gain_pct.fillna(0)
    df['n_classes'] = df.n_classes.fillna(0)
    return df


BASE = ['req', 'ilvl', 'log_price', 'log_vendor', 'vendor_missing', 'log_n_var', 'log_n_item']
BASE_CATS = ['quality', 'slot']
BASE_PLUS = BASE + ['price_rel']
SUFFIX_PREMIUM_116 = 0.5  # share of the cross-house suffix premium that shows in 116's prices


def model_feats(prior='default'):
    return [f'ld_any_{prior}', f'ld_top_{prior}', 'n_classes', 'gain_pct', 'unscored']


def fit_eval(train, test, cols, cats, target, sample=400000, seed=1):
    tr = train.sample(n=min(sample, len(train)), random_state=seed) if len(train) > sample else train
    Xtr = design(tr, cols, cats)
    Xte = design(test, cols, cats).reindex(columns=Xtr.columns, fill_value=0)
    sc = StandardScaler().fit(Xtr)
    m = LogisticRegression(max_iter=2000, C=1.0).fit(sc.transform(Xtr), tr[target].astype(int))
    p = m.predict_proba(sc.transform(Xte))[:, 1]
    y = test[target].astype(int).values
    return {'auc': auc(y, p), 'top10_rate': top_decile(y, p), 'base_rate': float(y.mean()),
            'n_test': int(len(y)), 'n_train': int(len(tr))}, (m, sc, list(Xtr.columns)), p


def backtest(a, con, var):
    log('backtest: listings')
    split = pd.Timestamp(a.split)
    lf = listing_frame(a, con, var)
    lf.to_parquet(os.path.join(a.out, 'listing_features.parquet'))
    R = {'listing': {}, 'item': {}, 'price': {}, 'prior': {}, 'models': {}}
    for house in (110, 116):
        d = lf[lf.house == house]
        tr, te = d[d.first_seen < split], d[d.first_seen >= split]
        res = {}
        for target in ('sale_8h', 'sale_strict'):
            sets = {
                'baseline': (BASE, BASE_CATS),
                'baseline+price_rel': (BASE_PLUS, BASE_CATS),
                'model_only (+log_price)': (model_feats() + ['log_price'], []),
                'baseline+model': (BASE + model_feats(), BASE_CATS),
                'baseline+price_rel+model': (BASE_PLUS + model_feats(), BASE_CATS),
            }
            r = {}
            for name, (cols, cats) in sets.items():
                r[name], mdl, p = fit_eval(tr, te, cols, cats, target)
                if target == 'sale_8h' and name in ('baseline+price_rel+model', 'baseline+price_rel'):
                    R['models'][(house, name)] = mdl
                if target == 'sale_8h' and name == 'baseline+price_rel+model':
                    R['listing'][f'{house}_coef'] = dict(zip(mdl[2], map(float, mdl[0].coef_[0])))
                    te = te.assign(pred=p)
                    cal = te.groupby(pd.qcut(te.pred, 10, duplicates='drop'), observed=True).agg(
                        pred=('pred', 'mean'), actual=(target, 'mean'), n=(target, 'size')).reset_index(drop=True)
                    R['listing'][f'{house}_calibration'] = cal.to_dict('records')
            y = te[target].astype(int).values
            single = {}
            for c in ['req', 'ilvl', 'log_price', 'log_vendor', 'log_n_var', 'log_n_item', 'price_rel',
                      'ld_any_default', 'ld_top_default', 'n_classes', 'gain_pct']:
                rho = spearmanr(te[c], y).statistic if te[c].nunique() > 1 else float('nan')
                single[c] = {'spearman': float(rho), 'auc': auc(y, te[c].values)}
            r['single_feature'] = single
            res[target] = r
        # prior sensitivity: same model with each prior's features
        pri = {}
        for k in PRIORS:
            pri[k], _, _ = fit_eval(tr, te, BASE_PLUS + model_feats(k), BASE_CATS, 'sale_8h')
            pri[k]['model_only_auc'] = fit_eval(tr, te, model_feats(k) + ['log_price'], [], 'sale_8h')[0]['auc']
        R['prior'][house] = pri
        # scored-only subset (suffix-unknown listings out)
        sc_tr, sc_te = tr[tr.unscored == 0], te[te.unscored == 0]
        R['listing'][f'{house}_scored_only'] = {
            'baseline+price_rel': fit_eval(sc_tr, sc_te, BASE_PLUS, BASE_CATS, 'sale_8h')[0],
            'baseline+price_rel+model': fit_eval(sc_tr, sc_te, BASE_PLUS + model_feats(), BASE_CATS, 'sale_8h')[0]}
        # non-linear check: gradient boosting on the same features
        gb = {}
        for name, cols in {'baseline+price_rel': BASE_PLUS, 'baseline+price_rel+model': BASE_PLUS + model_feats()}.items():
            trs = tr.sample(n=min(400000, len(tr)), random_state=1)
            Xtr = design(trs, cols, BASE_CATS)
            Xte = design(te, cols, BASE_CATS).reindex(columns=Xtr.columns, fill_value=0)
            m = HistGradientBoostingClassifier(max_iter=300, learning_rate=0.05, random_state=1).fit(Xtr, trs.sale_8h)
            p = m.predict_proba(Xte)[:, 1]
            y = te.sale_8h.astype(int).values
            gb[name] = {'auc': auc(y, p), 'top10_rate': top_decile(y, p), 'base_rate': float(y.mean())}
        R['listing'][f'{house}_gbm'] = gb
        R['listing'][house] = res
        log(f'  house {house}: ' + json.dumps({k: round(v['auc'], 3) for k, v in res['sale_8h'].items()
                                               if isinstance(v, dict) and 'auc' in v}))

    log('backtest: item level')
    R['item'] = item_level(a, con, var, split)
    log('backtest: price moves')
    R['price'] = price_moves(a, con, var, split)
    return R


def item_level(a, con, var, split):
    """Per item+bonus and house: strict sales in the test window from features of the train window."""
    df = con.sql(f"""
        WITH s AS (
          SELECT a.house, m.vid,
                 count(*) FILTER (a.first_seen < TIMESTAMPTZ '{split}') AS listed_tr,
                 count(*) FILTER (a.sale_strict AND a.last_seen < TIMESTAMPTZ '{split}') AS sales_tr,
                 count(*) FILTER (a.sale_strict AND a.last_seen >= TIMESTAMPTZ '{split}') AS sales_te,
                 median(a.unit_price) FILTER (a.first_seen < TIMESTAMPTZ '{split}') AS med_price_tr
          FROM auctions a JOIN vmap m USING (item_id, bonus) GROUP BY ALL),
        t AS (SELECT house, vid, avg(d_top_default) AS d_top_tr FROM dtop
              WHERE snapshot_time < TIMESTAMPTZ '{split}' GROUP BY ALL),
        p AS (SELECT house, vid, count(*) AS snaps_listed_tr FROM sv
              WHERE snapshot_time < TIMESTAMPTZ '{split}' GROUP BY ALL)
        SELECT s.*, coalesce(t.d_top_tr, 0) AS d_top_tr, coalesce(p.snaps_listed_tr, 0) AS snaps_listed_tr
        FROM s LEFT JOIN t USING (house, vid) LEFT JOIN p USING (house, vid)
        WHERE s.listed_tr > 0
    """).df()
    df = df.merge(var[['vid', 'req', 'ilvl', 'quality', 'slot', 'vendor_price', 'd_any_default', 'n_classes',
                       'gain_pct', 'scored']], on='vid')
    out = {}
    for house in (110, 116):
        d = df[df.house == house].copy()
        d['log_listed'] = np.log1p(d.listed_tr)
        d['log_sales_tr'] = np.log1p(d.sales_tr)
        d['log_price'] = np.log(d.med_price_tr.clip(lower=1))
        d['log_vendor'] = np.log(d.vendor_price.fillna(0).clip(lower=1))
        d['vendor_missing'] = d.vendor_price.isna().astype(float)
        d['ld_any'] = np.log10(d.d_any_default + 1e-5)
        d['ld_top'] = np.log10(d.d_top_tr + 1e-5)
        d['unscored'] = (~d.scored.astype(bool)).astype(float)
        d['ilvl'] = d.ilvl.fillna(d.req)
        d['req'] = d.req.fillna(0)
        d['gain_pct'] = d.gain_pct.fillna(0)
        y = d.sales_te.values
        single = {c: float(spearmanr(d[c], y).statistic) for c in
                  ['req', 'ilvl', 'log_price', 'log_vendor', 'log_listed', 'log_sales_tr', 'ld_any', 'ld_top',
                   'n_classes', 'gain_pct']}
        # half the keys to fit, half to test (the time split is already in the target)
        rng = np.random.default_rng(1)
        fold = rng.random(len(d)) < 0.5
        res = {'n_keys': int(len(d)), 'sales_te_total': int(y.sum()), 'spearman': single}
        sets = {'baseline': ['req', 'ilvl', 'log_price', 'log_vendor', 'vendor_missing', 'log_listed'],
                'baseline+past_sales': ['req', 'ilvl', 'log_price', 'log_vendor', 'vendor_missing', 'log_listed',
                                        'log_sales_tr'],
                'baseline+model': ['req', 'ilvl', 'log_price', 'log_vendor', 'vendor_missing', 'log_listed',
                                   'ld_any', 'ld_top', 'n_classes', 'gain_pct', 'unscored'],
                'baseline+past_sales+model': ['req', 'ilvl', 'log_price', 'log_vendor', 'vendor_missing',
                                              'log_listed', 'log_sales_tr', 'ld_any', 'ld_top', 'n_classes',
                                              'gain_pct', 'unscored']}
        for name, cols in sets.items():
            Xa = design(d, cols, ['quality', 'slot'])
            sc = StandardScaler().fit(Xa[fold])
            m = PoissonRegressor(alpha=1e-3, max_iter=3000).fit(sc.transform(Xa[fold]), y[fold])
            p = m.predict(sc.transform(Xa[~fold]))
            yt = y[~fold]
            k = max(1, len(yt) // 10)
            top = np.argsort(-p)[:k]
            res[name] = {'spearman_pred': float(spearmanr(p, yt).statistic),
                         'top10_sales_per_key': float(yt[top].mean()), 'mean_sales_per_key': float(yt.mean()),
                         'top10_share_of_sales': float(yt[top].sum() / max(1, yt.sum()))}
        out[house] = res
    return out


def price_moves(a, con, var, split):
    """Change of a variant's cheapest buyout over the next 24h, from snapshots every 6h."""
    df = con.sql("""
        WITH s AS (SELECT sv.*, row_number() OVER (PARTITION BY house ORDER BY snapshot_time) AS rn
                   FROM (SELECT DISTINCT house, snapshot_time FROM sv) sv),
        pick AS (SELECT * FROM s WHERE rn % 6 = 1),
        hist AS (SELECT *, median(min_price) OVER (PARTITION BY house, vid ORDER BY snapshot_time
                                                   ROWS BETWEEN UNBOUNDED PRECEDING AND 1 PRECEDING) AS med_before
                 FROM sv),
        h AS (SELECT v.house, v.vid, p.snapshot_time AS t,
                     v.min_price AS p0, v.n_auctions AS n0, v.med_before
              FROM hist v JOIN pick p ON p.house = v.house AND p.snapshot_time = v.snapshot_time)
        SELECT h.*, f.min_price AS p24, coalesce(d.d_top_default, 0) AS d_top
        FROM h
        JOIN sv f ON f.house = h.house AND f.vid = h.vid
                 AND f.snapshot_time BETWEEN h.t + INTERVAL 23 HOUR AND h.t + INTERVAL 25 HOUR
        LEFT JOIN dtop d ON d.house = h.house AND d.snapshot_time = h.t AND d.vid = h.vid
        QUALIFY row_number() OVER (PARTITION BY h.house, h.vid, h.t ORDER BY f.snapshot_time) = 1
    """).df()
    df = df.merge(var[['vid', 'req', 'ilvl', 'd_any_default', 'n_classes', 'gain_pct', 'scored']], on='vid')
    df['y'] = np.log(df.p24 / df.p0)
    df['log_price'] = np.log(df.p0)
    df['log_n'] = np.log1p(df.n0)
    df['rel_hist'] = np.log(df.p0 / df.med_before).fillna(0)
    df['ld_any'] = np.log10(df.d_any_default + 1e-5)
    df['ld_top'] = np.log10(df.d_top + 1e-5)
    df['ilvl'] = df.ilvl.fillna(df.req)
    df['req'] = df.req.fillna(0)
    df['gain_pct'] = df.gain_pct.fillna(0)
    split = pd.Timestamp(split)
    out = {}
    for house in (110, 116):
        d = df[df.house == house]
        tr, te = d[d.t < split - pd.Timedelta(hours=24)], d[d.t >= split]
        res = {'n_train': int(len(tr)), 'n_test': int(len(te)),
               'share_up': float((te.y > 0.01).mean()), 'share_down': float((te.y < -0.01).mean())}
        res['spearman'] = {c: float(spearmanr(te[c], te.y).statistic) for c in
                           ['req', 'ilvl', 'log_price', 'log_n', 'rel_hist', 'ld_any', 'ld_top', 'n_classes',
                            'gain_pct']}
        sets = {'baseline': ['req', 'ilvl', 'log_price', 'log_n', 'rel_hist'],
                'baseline+model': ['req', 'ilvl', 'log_price', 'log_n', 'rel_hist', 'ld_any', 'ld_top',
                                   'n_classes', 'gain_pct']}
        for name, cols in sets.items():
            m = LinearRegression().fit(tr[cols], tr.y)
            p = m.predict(te[cols])
            ss = ((te.y - p) ** 2).sum()
            res[name] = {'r2': float(1 - ss / ((te.y - te.y.mean()) ** 2).sum()),
                         'spearman_pred': float(spearmanr(p, te.y).statistic),
                         'coef': dict(zip(cols, map(float, m.coef_)))}
        out[house] = res
    return out


# ---------------------------------------------------------------------------

def candidates(a, con, var, U, pops, specs, R):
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
    Ugrp = {vid: u for vid, u in U.groupby('vid')}
    cells_h = {h: c for h, c in cells.groupby('house')}
    Pdef = pops['default']

    def d_top_at(house, vid, price):
        u = Ugrp.get(vid)
        if u is None or house not in cells_h:
            return 0.0
        c = u.merge(cells_h[house], on=['sid', 'L', 'grp'], how='left')
        other = np.where(c.best_vid == vid, c.second, c.best).astype(float)
        other = np.nan_to_num(other, nan=0.0)
        val = c.gain / ((price + 0.15 * np.maximum(5000, c.L * c.L * 250)) / 10000.0)
        win = (val >= other) & (price <= a.max_price)
        return float(Pdef[c.sid.values[win], c.L.values[win] - 1].sum())

    b110 = latest[latest.house == 110].set_index('vid')
    l116 = latest[latest.house == 116].set_index('vid')
    h116 = hist[hist.house == 116].set_index('vid')
    h110 = hist[hist.house == 110].set_index('vid')
    s116 = second[second.house == 116].set_index('vid')
    s110 = second[second.house == 110].set_index('vid')
    ni = {(r.house, r.item_id): r.n_item for r in nitem.itertuples()}
    vv = var.set_index('vid')
    rows = []
    for vid, r in b110.iterrows():
        if pd.isna(r.min_price):
            continue
        v = vv.loc[vid]
        buy = float(r.min_price)
        for route in ('110->116', '110->110'):
            hist_src = 'variant'
            if route == '110->116':
                if vid in h116.index and h116.loc[vid].strict_sales >= 3:
                    h = h116.loc[vid]
                    price = float(h.sale_p25)
                elif v.bonus != 0 and v.item_id in hist_item.index and hist_item.loc[v.item_id].strict_sales >= 3:
                    # too few sales of this suffix: the item's 116 history over all its suffixes,
                    # priced for this suffix with its premium
                    scale = math.exp(SUFFIX_PREMIUM_116 * prem.get(int(v.bonus), 0.0))
                    hi = hist_item.loc[v.item_id]
                    h = hi.copy()
                    for col in ('sale_med', 'sale_min', 'sale_max', 'sale_p25'):
                        h[col] = hi[col] * scale
                    price = float(h.sale_p25)
                    hist_src = f'item ({int(hi.sold_suffixes)} suffixes, x{scale:.2f})'
                else:
                    continue
                cur = float(l116.loc[vid].min_price) if vid in l116.index and not pd.isna(l116.loc[vid].min_price) else None
                if cur is not None:
                    price = min(price, cur - 1)
                cut, dep_rate, house, n_now = 0.15, 1.0, 116, (l116.loc[vid].n_auctions if vid in l116.index else 0)
            else:
                if vid not in h110.index or h110.loc[vid].strict_sales < 5:
                    continue
                h = h110.loc[vid]
                sec = s110.loc[vid].second_price if vid in s110.index else None
                price = float(h.sale_p25)
                if sec is not None and not pd.isna(sec):
                    price = min(price, float(sec) - 1)
                cut, dep_rate, house, n_now = 0.05, 0.2, 110, r.n_auctions - 1
                if buy > 0.7 * float(h.sale_med):
                    continue
            net = price * (1 - cut) - buy
            if net <= 0:
                continue
            deposit = dep_rate * float(v.vendor_est)
            be = deposit / (deposit + net)
            mdl = R['models'].get((house, 'baseline+price_rel+model'))
            dt = d_top_at(house, vid, price)
            feat = pd.DataFrame([{
                'req': v.req if not pd.isna(v.req) else 0, 'ilvl': v.ilvl if not pd.isna(v.ilvl) else v.req,
                'log_price': math.log(max(price, 1)), 'log_vendor': math.log(max(v.vendor_price or 1, 1))
                if not pd.isna(v.vendor_price) else 0.0,
                'vendor_missing': float(pd.isna(v.vendor_price)), 'log_n_var': math.log1p(n_now + 1),
                'log_n_item': math.log1p(ni.get((house, v.item_id), 0) + (1 if route == '110->116' else 0)),
                'price_rel': 0.0, 'ld_any_default': math.log10(v.d_any_default + 1e-5),
                'ld_top_default': math.log10(dt + 1e-5), 'n_classes': v.n_classes, 'gain_pct': v.gain_pct,
                'unscored': float(not v.scored), 'quality': v.quality, 'slot': v.slot}])
            m, sc, cols = mdl
            Xc = design(feat, BASE_PLUS + model_feats(), BASE_CATS).reindex(columns=cols, fill_value=0)
            p = float(m.predict_proba(sc.transform(Xc))[:, 1][0])
            rows.append({'route': route, 'vid': vid, 'item_id': v.item_id, 'bonus': v.bonus, 'name': v['name'],
                         'suffix': v.suffix_name if isinstance(v.suffix_name, str) else
                                   ('—' if v.bonus == 0 else f'bonus {v.bonus}'),
                         'suffix_source': v.suffix_source, 'req': v.req, 'quality': v.quality, 'slot': v.slot,
                         'buy': buy, 'list_price': price, 'net': net, 'deposit': deposit,
                         'deposit_est': bool(v.vendor_is_est), 'p_sell_8h': p, 'break_even': be,
                         'exp_profit': p * net - (1 - p) * deposit, 'd_any': v.d_any_default, 'd_top_at_price': dt,
                         'top_spec': ('unscored' if not v.scored else v.top_spec if isinstance(v.top_spec, str) else 'no upgrade'),
                         'emp_8h': h.sales_8h / max(1, h.new_listings), 'strict_sales': int(h.strict_sales), 'sales_8h': int(h.sales_8h),
                         'new_listings': int(h.new_listings), 'hist_source': hist_src, 'sale_min': h.sale_min, 'sale_p25': h.sale_p25,
                         'sale_med': h.sale_med, 'sale_max': h.sale_max, 'n_now_dest': int(n_now)})
    c = pd.DataFrame(rows)
    if c.empty:
        return c, c
    # the model's p must clear break-even by the margin, and the destination's own record
    # (8h sales / new listings of this item+bonus over the window) must clear break-even too
    c = c[(c.p_sell_8h >= c.break_even + a.margin) & (c.emp_8h >= c.break_even)].copy()
    c['roi_8h'] = c.exp_profit / c.buy
    c = c.sort_values('exp_profit', ascending=False)
    c.to_csv(os.path.join(a.out, 'candidates_all.csv'), index=False)
    # pick: positive expected profit, one unit per item, at most 3 per slot, until the budget is spent
    pick, spent, seen, per_slot = [], 0.0, set(), {}
    for r in c[c.exp_profit > 0].sort_values('roi_8h', ascending=False).itertuples():
        if r.item_id in seen or per_slot.get(r.slot, 0) >= 3 or spent + r.buy > a.budget_max:
            continue
        pick.append(r._asdict())
        seen.add(r.item_id)
        per_slot[r.slot] = per_slot.get(r.slot, 0) + 1
        spent += r.buy
    return c, pd.DataFrame(pick)


# ---------------------------------------------------------------------------

def g(c):
    if c is None or (isinstance(c, float) and math.isnan(c)):
        return '—'
    c = int(round(c))
    s = '-' if c < 0 else ''
    c = abs(c)
    gg, ss, cc = c // 10000, (c // 100) % 100, c % 100
    return s + (f'{gg}g{ss:02d}s' if gg else f'{ss}s{cc:02d}c' if ss else f'{cc}c')


def write_outputs(a, R, cands, var, specs, pops, suffix_info):
    allc, pick = cands
    Rj = {k: v for k, v in R.items() if k != 'models'}
    with open(os.path.join(a.out, 'backtest.json'), 'w') as f:
        json.dump(Rj, f, indent=1, default=lambda o: o if not isinstance(o, (np.floating, np.integer)) else o.item())
    lines = ['# Gear flip candidates', '',
             f'Generated {time.strftime("%Y-%m-%d %H:%M UTC", time.gmtime())} by packages/wow-ah/gear-model/gear_model.py '
             f'from the latest snapshots. Suffix stats: {suffix_info}.', '',
             'Buy one unit on 110 at the current cheapest buyout; list for 8h. 116: 15% cut, deposit = 100% of '
             'vendor sell price per listing (lost on each expiry). 110 relist: 5% cut, deposit 20% of vendor sell. '
             'p(sell/8h) = per-listing logistic model (baseline + price_rel + model features) fitted on the window; '
             'break-even = deposit / (deposit + net). Kept only where p >= break-even + '
             f'{a.margin:.2f} and the destination\'s own 8h sell-through for the item+bonus is >= break-even. '
             'List price = 25th percentile of the strict-sale prices on the destination, capped 1c under the '
             'cheapest one listed there now (110 relists: under the second cheapest). '
             'A suffix with under 3 sales on 116 uses its item\'s 116 history over all suffixes ("item (n suffixes, '
             'xS)"): sell-through pooled, prices normalised and scaled by the suffix\'s market premium S. '
             '"*" = deposit from an estimated vendor price (no game-client, Wowhead or Battle.net record).', '',
             f'Budget {g(a.budget_min)}–{g(a.budget_max)}; picked {len(pick)} items for '
             f'{g(pick.buy.sum() if len(pick) else 0)}.', '',
             '| route | item | suffix | req | buy | list | net | deposit | p(sell/8h) | break-even | exp. profit/8h | '
             'dest 8h sell-through (sold/new) | strict sales (dest, 4d) | dest sold at (min / p25 / med / max) | '
             'listed now (dest) | top spec |',
             '|---|---|---|--:|--:|--:|--:|--:|--:|--:|--:|--:|--:|---|--:|---|']
    for r in pick.itertuples() if len(pick) else []:
        lines.append(f'| {r.route} | {r.name} ({r.item_id}) | {r.suffix} | {int(r.req) if not pd.isna(r.req) else "?"} | '
                     f'{g(r.buy)} | {g(r.list_price)} | {g(r.net)} | {g(r.deposit)}{"*" if r.deposit_est else ""} | '
                     f'{r.p_sell_8h:.2f} | {r.break_even:.2f} | {g(r.exp_profit)} | {r.emp_8h:.2f} ({r.sales_8h}/{r.new_listings})'
                     f'{"" if r.hist_source == "variant" else " " + r.hist_source} | '
                     f'{r.strict_sales} | '
                     f'{g(r.sale_min)} / {g(r.sale_p25)} / {g(r.sale_med)} / {g(r.sale_max)} | {r.n_now_dest} | {r.top_spec} |')
    lines += ['', f'All {len(allc)} candidates that pass the break-even margin: candidates_all.csv.']
    open(os.path.join(a.out, 'candidates.md'), 'w').write('\n'.join(lines) + '\n')


def write_report(a, con, R, cands, var, n_upgrade_rows, suffix_info):
    """report.md: method, assumptions, the backtest numbers of this run, limitations."""
    L = R['listing']
    win = con.sql("SELECT house, min(snapshot_time) AS t0, max(snapshot_time) AS t1, count(*) AS n FROM snaps "
                  "GROUP BY 1 ORDER BY 1").df()
    top116 = con.sql("""SELECT vid, avg(d_top_default) AS d FROM dtop WHERE house = 116 GROUP BY 1
                        ORDER BY sum(d_top_default) DESC LIMIT 10""").df().merge(var[['vid', 'name']], on='vid')
    pc = lambda x: f'{100 * x:.1f} %'
    f3 = lambda x: f'{x:.3f}'
    src = var.suffix_source.value_counts()
    out = ['# Gear demand model: CheapUpgrades simulation and backtest (houses 110, 116)', '',
           f'Generated {time.strftime("%Y-%m-%d %H:%M UTC", time.gmtime())} by packages/wow-ah/gear-model/gear_model.py '
           '(README there says how to re-run). Raw numbers: backtest.json; flips: candidates.md.', '',
           'Data: ' + '; '.join(f'house {r.house}: {r.n} snapshots {r.t0:%Y-%m-%d %H:%M} → {r.t1:%Y-%m-%d %H:%M} UTC'
                                for r in win.itertuples()) +
           f'. Train before {a.split} UTC, test after (per-listing tests stop 8h before the last snapshot). '
           f'Suffix stats: {suffix_info}.', '',
           '## Per-listing backtest (target: strict sale within 8h of listing)', '',
           '| house | features | AUC | top-decile sale rate | base rate | n test |', '|---|---|--:|--:|--:|--:|']
    for h in (110, 116):
        res = L[h]['sale_8h']
        for name, v in res.items():
            if name == 'single_feature':
                continue
            out.append(f'| {h} | {name} | {f3(v["auc"])} | {pc(v["top10_rate"])} | {pc(v["base_rate"])} | {v["n_test"]:,} |')
        for name, v in L[f'{h}_gbm'].items():
            out.append(f'| {h} | boosting: {name} | {f3(v["auc"])} | {pc(v["top10_rate"])} | | |')
        for name, v in L[f'{h}_scored_only'].items():
            out.append(f'| {h} | scored listings only: {name} | {f3(v["auc"])} | {pc(v["top10_rate"])} | '
                       f'{pc(v["base_rate"])} | {v["n_test"]:,} |')
    out += ['', 'Same models, target strict sale at any time:', '']
    for h in (110, 116):
        r = L[h]['sale_strict']
        out.append(f'- {h}: ' + '; '.join(f'{k} AUC {f3(v["auc"])}, top decile {pc(v["top10_rate"])}'
                                          for k, v in r.items() if k != 'single_feature'))
    out += ['', 'Single features on the test set (Spearman / AUC alone; AUC 0.5 = no signal):', '']
    for h in (110, 116):
        s = L[h]['sale_8h']['single_feature']
        out.append(f'- {h}: ' + ', '.join(f'{k} {v["spearman"]:+.3f}/{v["auc"]:.3f}' for k, v in s.items()))
    out += ['', 'Standardised logistic coefficients (baseline + price_rel + model, sale_8h), slots omitted:', '']
    for h in (110, 116):
        c = L[f'{h}_coef']
        out.append(f'- {h}: ' + ', '.join(f'{k} {v:+.2f}' for k, v in sorted(c.items(), key=lambda kv: -abs(kv[1]))
                                          if not k.startswith('slot_')))
    out += ['', 'Calibration (deciles of predicted p: mean predicted / actual):', '']
    for h in (110, 116):
        out.append(f'- {h}: ' + ', '.join(f'{c["pred"]:.3f}/{c["actual"]:.3f}' for c in L[f'{h}_calibration']))
    out += ['', 'Level-prior sensitivity (AUC baseline + price_rel + model / model-only):', '']
    for h, pri in R['prior'].items():
        out.append(f'- {h}: ' + ', '.join(f'{k} {v["auc"]:.4f}/{v["model_only_auc"]:.4f}' for k, v in pri.items()))
    out += ['', '## Item+bonus level (strict sales in the test window, features from the train window)', '',
            '| house | keys | test sales | Spearman d_top | d_any | listings | past sales | Poisson pred. Spearman: '
            'baseline / +model / +past sales / +past sales+model | top-decile share of sales (same order) |',
            '|---|--:|--:|--:|--:|--:|--:|---|---|']
    for h, it in R['item'].items():
        s = it['spearman']
        ks = ['baseline', 'baseline+model', 'baseline+past_sales', 'baseline+past_sales+model']
        out.append(f'| {h} | {it["n_keys"]:,} | {it["sales_te_total"]:,} | {f3(s["ld_top"])} | {f3(s["ld_any"])} | '
                   f'{f3(s["log_listed"])} | {f3(s["log_sales_tr"])} | '
                   + ' / '.join(f3(it[k]['spearman_pred']) for k in ks) + ' | '
                   + ' / '.join(pc(it[k]['top10_share_of_sales']) for k in ks) + ' |')
    out += ['', '## 24h price change of the cheapest buyout (snapshots every 6h)', '',
            '| house | n test | share down / up | Spearman: own-history ratio, log price, d_top, d_any | '
            'R² baseline → +model | pred. Spearman baseline → +model |', '|---|--:|---|---|---|---|']
    for h, p in R['price'].items():
        s = p['spearman']
        out.append(f'| {h} | {p["n_test"]:,} | {pc(p["share_down"])} / {pc(p["share_up"])} | '
                   f'{s["rel_hist"]:+.3f}, {s["log_price"]:+.3f}, {s["ld_top"]:+.3f}, {s["ld_any"]:+.3f} | '
                   f'{p["baseline"]["r2"]:.3f} → {p["baseline+model"]["r2"]:.3f} | '
                   f'{p["baseline"]["spearman_pred"]:.3f} → {p["baseline+model"]["spearman_pred"]:.3f} |')
    out += ['', 'Items most often the headline pick on 116 (mean d_top over the snapshots they were listed): '
            + ', '.join(f'{r.name} ({r.d:.3f})' for r in top116.itertuples()) + '.', '',
            '## Method', '',
            '1. Score = Σ stat × CheapUpgrades\' per-level weight (`effective_by_level`, reference talents; the '
            'no-talent table below level 10) for every spec table with a population share. Stats from Battle.net '
            'where the collector has the item, else GearQuest; ratings to % (crit 14, hit/haste/expertise 10, dodge '
            '12, parry 15, block 5 per 1 %); spell power counts as damage and healing; weapon DPS as DPS, '
            'OFFHAND_DPS or RANGED_DPS by slot. Procs, set bonuses and hit/expertise caps are not scored.',
            f'2. Owned gear at level L per spec and slot: quantile {a.owned_quantile} of the positive scores of free '
            f'gear (quest rewards, drops at >= {a.drop_min_chance:g} %, not random-suffix items) the spec can wear '
            f'with required level in [L-{a.owned_window}, L]; an empty window keeps the value of the level below; a '
            'slot never filled is empty. Weapons: owned set = max(2H, MH + OH); 2H against the set, 1H against the '
            'MH (or a worn 2H), off-hands only without a worn 2H; dual wield for rogues, Fury warriors and hunters '
            'from 20; no 2H for Prot warriors/paladins.',
            '3. The addon\'s rules: class masks, armor/weapon permissions by level (mail/plate 40, polearms 20), '
            'strict armor for non-caster specs, req level <= L, price <= 50g, gain >= 2 % of owned (or empty slot).',
            f'4. Features per item+bonus over (spec, L), L from req to req+{a.level_window}: d_any = Σ population '
            'weight where it is an upgrade; d_top = Σ weight over (spec, L, slot group) cells where it is the best '
            'gain/((price + 0.15·max(5000, L²·250))/10000) among everything listed on that house at that snapshot '
            '(the addon\'s headline pick; a listing only gets it when it is the cheapest of its item+bonus); '
            f'n_classes; gain_pct. {n_upgrade_rows:,} upgrade rows over {len(var):,} listed variants '
            f'({pc((var.d_any_default > 0).mean())} are an upgrade for someone).',
            '5. Targets: per new auction, strict sale = vanished with LONG/VERY_LONG left, no repost of the item '
            '(any suffix) at ±15 % in the same or next snapshot, price > 1.25× vendor where known; sale_8h = within '
            '8h of first sighting. Per item+bonus: strict sales in the test window. Price: log change of the '
            'variant\'s cheapest buyout over 24h.',
            '6. Logistic regression (standardised, one-hot quality and slot) fitted on train, scored on test, plus '
            'a gradient-boosting check. Baseline = required level, item level, quality, slot, log price, log vendor '
            'price (+ missing flag), current listings of the same item+bonus and of the item; price_rel = price '
            'over the cheapest of its item+bonus. Item level: Poisson, half the keys to fit. Price: linear.', '',
            '## Assumptions', '',
            '- Class shares: ' + ', '.join(f'{k.title()} {v}' for k, v in CLASS_SHARE.items()) + ' (60.tools census).',
            '- Spec shares (of a class, by level): ' + '; '.join(
                f'{c.title()} ' + (' | '.join(sorted({', '.join(f"{k} {v:.2f}" for k, v in spec_share(c, L).items())
                                                       for L in (10, 30, 50)}, reverse=True)))
                for c in CLASS_SHARE) + '. Main-spec shares from Raider.IO; runner-up splits by hand. Players are '
            'assumed to set the addon to the spec they play (its default is the first spec: Holy paladin, Disc '
            'priest, Arms warrior …).',
            '- Level prior `default`: exponential fall-off from level 10 fitted to a median of 22 among level-10+ '
            'characters, 5 % at 60, levels 5-9 at half the level-10 density. A stock of characters, not of '
            'shopping time. Alternatives tested above.',
            '- Owned gear is typical free gear; addon settings at defaults (50g max price, 2 % minimum gain).', '',
            '## Limitations', '',
            '- A few days of data and one train/test split; differences of ~0.001 AUC are run-to-run noise.',
            '- Sales and cancels are not separable: a "strict sale" is a vanish with > 2h left and no nearby repost. '
            'Cancels without reposts, reposts far from the old price and vendor-flipper purchases leak in. On 110 '
            'bot churn (hourly cancel/repost) dominates the listings.',
            '- Owned gear is unknown: the free-gear median stands in for what characters wear (dungeon drops, '
            'earlier purchases ignored); free-gear data are sparse for some slot/level/armor combinations.',
            f'- Random suffixes, variants by stats source: {", ".join(f"{k} {v:,}" for k, v in src.items())}. '
            'suffix_stats.parquet values from a fitted scaling rule can be off by 1 per stat; hidden resistances '
            'are not scored. Without that file, GearQuest\'s mean roll scores every suffix of an item the same '
            'and items GearQuest lacks are unscored.',
            '- Shirts, tabards and relics are not scored (CheapUpgrades shows none of them).',
            '- The per-listing model learns price and competition effects across items, not a within-item price '
            'elasticity; candidates are priced from each item\'s own sale history and p mainly ranks them.',
            '- Vendor sell prices (deposits) come from the game client (`wow-addons item-data export`), then the '
            'Wowhead supplement, then Battle.net, which has none for most gear and 0 for some; items in none of '
            'them get an estimate (×1.25 a fit on item level, quality and slot).',
            '- Item+suffix variants the client recorded are scored with its exact stats; the rest as above.', '',
            '## Candidates', '',
            f'{len(cands[1])} flips picked for {g(cands[1].buy.sum() if len(cands[1]) else 0)}: see candidates.md.']
    open(os.path.join(a.out, 'report.md'), 'w').write('\n'.join(out) + '\n')


if __name__ == '__main__':
    main()
