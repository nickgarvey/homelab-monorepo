# A price model for gear that learns what an item is worth from what it is: its stats (suffix included), armor, DPS, levels, quality, slot and type, and which specs want it how much, so an item with few or no sales of its own is priced like the items that replace it.
"""Target: the log price of each likely sale (auctions.sql p_sale >= 0.5,
weighted by p_sale) on a house. Inputs per key (item + bonus):

- stats: the in-game stat list of the variant (variant_stats; suffix stats
  included), log1p of each of the common stats, plus DPS, required level,
  item level, log vendor price;
- demand: for each of the 28 specs, the share of its players (pop) for whom
  the variant is an upgrade (U), and their mean gain %;
- categories, embedded: slot, armor class or weapon type, quality, suffix
  name, house, and the item id and key, dropped ID_DROP of the time in
  training so the stats and demand carry the price.

fit(sales, items) trains on sales before a time and returns predict(keys, house)
-> log price. item_table(con) builds the per-key inputs once.
"""
import time

import numpy as np
import pandas as pd

STATS = ['RESISTANCE0_NAME', 'ITEM_MOD_STAMINA_SHORT', 'ITEM_MOD_SPIRIT_SHORT', 'ITEM_MOD_INTELLECT_SHORT',
         'ITEM_MOD_STRENGTH_SHORT', 'ITEM_MOD_AGILITY_SHORT', 'ITEM_MOD_DAMAGE_PER_SECOND_SHORT',
         'ITEM_MOD_SPELL_POWER_SHORT', 'ITEM_MOD_SPELL_HEALING_DONE_SHORT', 'ITEM_MOD_SPELL_DAMAGE_DONE_SHORT',
         'ITEM_MOD_ATTACK_POWER_SHORT', 'ITEM_MOD_DEFENSE_SKILL_RATING_SHORT', 'ITEM_MOD_SHADOW_RESISTANCE_SHORT',
         'ITEM_MOD_FIRE_RESISTANCE_SHORT', 'ITEM_MOD_FROST_RESISTANCE_SHORT', 'ITEM_MOD_NATURE_RESISTANCE_SHORT',
         'ITEM_MOD_ARCANE_RESISTANCE_SHORT', 'ITEM_MOD_HOLY_DAMAGE_DONE_SHORT', 'ITEM_MOD_ARCANE_DAMAGE_DONE_SHORT',
         'ITEM_MOD_FIRE_DAMAGE_DONE_SHORT', 'ITEM_MOD_NATURE_DAMAGE_DONE_SHORT', 'ITEM_MOD_FROST_DAMAGE_DONE_SHORT',
         'ITEM_MOD_SHADOW_DAMAGE_DONE_SHORT', 'ITEM_MOD_HEALTH_REGEN_SHORT', 'ITEM_MOD_MANA_REGENERATION_SHORT',
         'ITEM_MOD_CRIT_RATING_SHORT', 'ITEM_MOD_HIT_RATING_SHORT', 'ITEM_MOD_RANGED_ATTACK_POWER_SHORT']
CATS = ('item_id', 'key', 'slot', 'kind', 'quality', 'sfx', 'house')
DROPPABLE = ('item_id', 'key')
EPS = 1e-6


def log(*a):
    print(time.strftime('%H:%M:%S'), *a, flush=True)


def item_table(con):
    """One row per key in vmap with the numeric inputs (columns num_cols()) and the categories.
    Needs pattr (peers.prepare) and gear_model.py's U, pop, vmap, vf, variant_stats, gear_items."""
    n_spec = con.sql("SELECT max(sid) + 1 FROM U").fetchone()[0]
    st = con.sql("""SELECT item_id, bonus, stats, dps FROM variant_stats""").df()
    rows = []
    for r in st.itertuples():
        m = dict(zip(r.stats.keys(), r.stats.values())) if isinstance(r.stats, dict) else dict(r.stats or {})
        rows.append([r.item_id, r.bonus] + [np.log1p(max(float(m.get(k, 0) or 0), 0)) for k in STATS]
                    + [np.log1p(float(r.dps)) if r.dps == r.dps and r.dps is not None else 0.0])
    S = pd.DataFrame(rows, columns=['item_id', 'bonus'] + [f's_{i}' for i in range(len(STATS))] + ['s_dps'])
    dem = con.sql(f"""
        WITH u AS (SELECT m.item_id, m.bonus, u.sid, sum(p.p_default) AS w,
                          sum(p.p_default * least(u.gain, 1e9)) / nullif(sum(p.p_default), 0) AS g
                   FROM U u JOIN pop p USING (sid, L) JOIN vmap m USING (vid) GROUP BY ALL),
             tot AS (SELECT sid, sum(p_default) AS tw FROM pop GROUP BY sid)
        SELECT u.item_id, u.bonus, u.sid, u.w / tot.tw AS share, u.g FROM u JOIN tot USING (sid)""").df()
    share = dem.pivot_table(index=['item_id', 'bonus'], columns='sid', values='share', fill_value=0.0)
    share = share.reindex(columns=range(n_spec), fill_value=0.0)
    share.columns = [f'd_{c}' for c in share.columns]
    gain = dem.pivot_table(index=['item_id', 'bonus'], columns='sid', values='g', fill_value=0.0)
    gain = np.log1p(gain.reindex(columns=range(n_spec), fill_value=0.0).clip(lower=0))
    gain.columns = [f'g_{c}' for c in gain.columns]
    base = con.sql("""
        SELECT m.item_id, m.bonus, coalesce(f.req, 0) AS req, coalesce(f.ilvl, f.req, 0) AS ilvl,
               ln(greatest(coalesce(f.vendor_price, 1), 1)) AS lvendor, (f.vendor_price IS NULL)::INT AS vmiss,
               coalesce(p.slot, '?') AS slot, coalesce(p.kind, '?') AS kind, coalesce(p.quality, '?') AS quality,
               coalesce(p.sfx, '?') AS sfx
        FROM vmap m LEFT JOIN vf f USING (item_id, bonus) LEFT JOIN pattr p USING (item_id, bonus)""").df()
    T = base.merge(S, on=['item_id', 'bonus'], how='left').merge(share.reset_index(), on=['item_id', 'bonus'], how='left') \
            .merge(gain.reset_index(), on=['item_id', 'bonus'], how='left')
    for c in T.columns:
        if c.startswith(('s_', 'd_', 'g_')):
            T[c] = T[c].fillna(0.0)
    T['stats_missing'] = T.item_id.isin(S.item_id).map({True: 0.0, False: 1.0})
    for k in ('item_id', 'bonus'):
        T[k] = T[k].astype('int64')
    return T.drop_duplicates(['item_id', 'bonus'])


def num_cols(T):
    return ['req', 'ilvl', 'lvendor', 'vmiss', 'stats_missing'] + [c for c in T.columns if c.startswith(('s_', 'd_', 'g_'))]


def sales(con, before=None, after=None):
    """Likely sales (p_sale >= 0.5) with their weight, log price, house and time."""
    w = []
    if before is not None:
        w.append(f"last_seen < TIMESTAMPTZ '{pd.Timestamp(before).strftime('%Y-%m-%d %H:%M:%S')}+00'")
    if after is not None:
        w.append(f"last_seen >= TIMESTAMPTZ '{pd.Timestamp(after).strftime('%Y-%m-%d %H:%M:%S')}+00'")
    where = ' AND '.join(['p_sale >= 0.5'] + w)
    d = con.sql(f"""SELECT house, item_id::BIGINT AS item_id, bonus::BIGINT AS bonus, last_seen, p_sale,
                           ln(unit_price) AS lp FROM auctions WHERE {where}""").df()
    d['last_seen'] = pd.to_datetime(d.last_seen, utc=True)
    return d


def _raw(d):
    return {'item_id': d.item_id.astype('int64'), 'key': d.item_id.astype(str) + ':' + d.bonus.astype(str),
            'slot': d.slot.astype(str), 'kind': d.kind.astype(str), 'quality': d.quality.astype(str),
            'sfx': d.sfx.astype(str), 'house': d.house.astype('int64')}


# Fine-tuning a warm start: a lower peak rate and fewer epochs than a fresh training.
WARM_LR, WARM_EPOCHS, WARM_PATIENCE = 3e-4, 30, 5


def fit(S, T, seed=1, width=512, blocks=4, emb=16, drop=0.1, wd=1e-4, id_drop=0.8, epochs=60, batch=8192,
        lr=1e-3, patience=8, val_share=0.1, recency_days=None, warm=None, name='pricenet'):
    """Trains on sales S (with T's inputs) and returns predict(rows with house, item_id, bonus) -> log
    price. The last val_share of S by time early-stops it. With recency_days, sales are weighted down
    by age (half-weight at that many days before the newest). warm: a ckpt.Warm, to start from its
    checkpoint called name and save the result there."""
    hp = dict(width=width, blocks=blocks, emb=emb, drop=drop, wd=wd, id_drop=id_drop, batch=batch,
              val_share=val_share, recency_days=recency_days)
    ck = None
    if warm is not None:
        ck, why = warm.load(name, hp, num_cols(T))
        if ck is None:
            warm.note(name, 'fresh', why)
    while True:
        f = _fit(S, T, seed, hp, epochs, lr, patience, warm, name, ck)
        if f is not None:
            return f
        ck = None  # the checkpoint no longer fits the market: train fresh


def _fit(S, T, seed, hp, epochs, lr, patience, warm, name, ck):
    """One training, from ck when given; None when ck's skill on the validation sales says the market
    moved."""
    import torch
    import torch.nn as nn
    import ckpt
    width, blocks, emb, drop, wd, id_drop, batch, val_share, recency_days = (
        hp[k] for k in ('width', 'blocks', 'emb', 'drop', 'wd', 'id_drop', 'batch', 'val_share', 'recency_days'))
    torch.manual_seed(seed)
    np.random.seed(seed)
    dev = 'cuda' if torch.cuda.is_available() else 'cpu'
    cols = num_cols(T)
    D = S.merge(T, on=['item_id', 'bonus'], how='inner').sort_values('last_seen').reset_index(drop=True)
    cut = int(len(D) * (1 - val_share))
    tr, va = D.iloc[:cut], D.iloc[cut:]
    added = 0
    if ck is not None:
        # the saved scaling and mean, so each input means to the saved weights what it did in training
        mu, sd, ymu = pd.Series(ck['encoder']['mu']), pd.Series(ck['encoder']['sd']), ck['encoder']['ymu']
        vocab = {}
        for c, s in _raw(tr).items():
            vocab[c], n = ckpt.extend_vocab(ck['encoder']['vocab'][c], s)
            added += n if c == 'key' else 0
        lineage = ck['lineage_start']
        epochs, lr, patience = WARM_EPOCHS, WARM_LR, WARM_PATIENCE
    else:
        mu = tr[cols].astype('float32').mean()
        sd = tr[cols].astype('float32').std().replace(0, 1).fillna(1)
        vocab = {c: {ckpt.plain(v): i + 1 for i, v in enumerate(pd.unique(s))} for c, s in _raw(tr).items()}
        ymu = float(np.average(tr.lp, weights=tr.p_sale))
        lineage = warm.data_end if warm is not None else None

    def enc(d):
        raw = _raw(d)
        ids = np.stack([raw[c].map(vocab[c]).fillna(0).astype('int64').values for c in CATS], 1)
        x = ((d[cols].astype('float32') - mu) / sd).fillna(0).clip(-8, 8).values.astype('float32')
        return torch.tensor(x, device=dev), torch.tensor(ids, device=dev)

    sizes = [len(vocab[c]) + 1 for c in CATS]
    edims = [emb * 2 if c in DROPPABLE else emb for c in CATS]
    droppable = torch.tensor([c in DROPPABLE for c in CATS], device=dev)

    class Block(nn.Module):
        def __init__(self):
            super().__init__()
            self.f = nn.Sequential(nn.LayerNorm(width), nn.Linear(width, width * 2), nn.SiLU(), nn.Dropout(drop),
                                   nn.Linear(width * 2, width))

        def forward(self, h):
            return h + self.f(h)

    class Net(nn.Module):
        def __init__(self):
            super().__init__()
            self.embs = nn.ModuleList([nn.Embedding(n, e) for n, e in zip(sizes, edims)])
            self.inp = nn.Linear(len(cols) + sum(edims), width)
            self.blocks = nn.Sequential(*[Block() for _ in range(blocks)])
            self.out = nn.Sequential(nn.LayerNorm(width), nn.Linear(width, 1))

        def forward(self, x, ids):
            e = [m(ids[:, j]) for j, m in enumerate(self.embs)]
            return self.out(self.blocks(self.inp(torch.cat([x] + e, 1)))).squeeze(1) + ymu

    def weights(d):
        w = d.p_sale.values.astype('float32')
        if recency_days:
            age = (d.last_seen.max() - d.last_seen) / pd.Timedelta('1D')
            w = w * (0.5 ** (age.values / recency_days)).astype('float32')
        return w

    xtr, itr = enc(tr)
    ytr = torch.tensor(tr.lp.values.astype('float32'), device=dev)
    wtr = torch.tensor(weights(tr), device=dev)
    xva, iva = enc(va)
    yva = torch.tensor(va.lp.values.astype('float32'), device=dev)
    wva = torch.tensor(va.p_sale.values.astype('float32'), device=dev)
    net = Net().to(dev)
    if ck is not None:
        net.load_state_dict(ckpt.grow_embeddings(dict(ck['state']), 'embs.', sizes))
    opt = torch.optim.AdamW(net.parameters(), lr=lr, weight_decay=wd)
    steps = epochs * ((len(xtr) + batch - 1) // batch)
    sched = torch.optim.lr_scheduler.OneCycleLR(opt, max_lr=lr, total_steps=steps, pct_start=0.1)
    huber = nn.HuberLoss(reduction='none', delta=0.5)

    def predict_t(x, ids):
        net.eval()
        out = []
        with torch.no_grad():
            for s in range(0, len(x), 131072):
                out.append(net(x[s:s + 131072], ids[s:s + 131072]))
        return torch.cat(out)

    def val_error():
        return float(((predict_t(xva, iva) - yva).abs() * wva).sum() / wva.sum())

    best, best_state, bad, ep = 1e9, None, 0, 0
    # the baseline for skill: every validation sale priced at their mean
    base = float(((yva - (yva * wva).sum() / wva.sum()).abs() * wva).sum() / wva.sum())
    if ck is not None:
        # the loaded model as it is: today's starting point, and the drift check
        best = val_error()
        if warm.drift(name, ck, 1 - best / base):
            return None
        best_state = {k: t.detach().clone() for k, t in net.state_dict().items()}
    for ep in range(epochs):
        net.train()
        perm = torch.randperm(len(xtr), device=dev)
        for s in range(0, len(xtr), batch):
            b = perm[s:s + batch]
            ids = itr[b]
            if id_drop > 0:
                ids = ids.masked_fill((torch.rand(ids.shape, device=dev) < id_drop) & droppable, 0)
            loss = (huber(net(xtr[b], ids), ytr[b]) * wtr[b]).sum() / wtr[b].sum()
            opt.zero_grad(set_to_none=True)
            loss.backward()
            torch.nn.utils.clip_grad_norm_(net.parameters(), 1.0)
            opt.step()
            sched.step()
        v = val_error()
        if v < best - 1e-4:
            best, bad = v, 0
            best_state = {k: t.detach().clone() for k, t in net.state_dict().items()}
        else:
            bad += 1
            if bad >= patience:
                break
    net.load_state_dict(best_state)
    log(f'  pricenet on {dev}: {len(tr)} sales, val mean |log error| {best:.3f}, epoch {ep + 1}')
    if warm is not None:
        if ck is not None:
            warm.note(name, 'warm', None, start=ck['trained_through'], skill=warm.skills.get(name), new_keys=added,
                      epochs=ep + 1)
        warm.save(name, best_state, dict(mu=mu.to_dict(), sd=sd.to_dict(), ymu=ymu, vocab=vocab), hp, cols,
                  1 - best / base, lineage)

    def predict(rows):
        d = rows[['house', 'item_id', 'bonus']].astype('int64').merge(T, on=['item_id', 'bonus'], how='left')
        for c in ('slot', 'kind', 'quality', 'sfx'):
            d[c] = d[c].fillna('?')
        x, ids = enc(d)
        return predict_t(x, ids).cpu().numpy()
    return predict
