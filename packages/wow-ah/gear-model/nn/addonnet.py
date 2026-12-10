# A small gear price network for the AuctionatorNeutralHouse addon to run in game: it prices a weapon or armor variant on houses 110 and 116 from what the game client tells about its link, learned from pricenet's prices.
"""The addon's network sees only what C_Item tells about an item link, so it can price
gear the collector has never seen listed:

- numbers: required level, item level, log vendor sell price, and log1p of each of
  pricenet.STATS from C_Item.GetItemStats (suffix stats and DPS included);
- categories, embedded: quality, equip slot (INVTYPE_*), "<class>:<subclass>" and the
  suffix ("of the Eagle": the suffixed name less the plain one; "" for none).

It learns from pricenet (a student of the teacher): its target for each key and house
is net_fair's, the key's own median sale shrunk toward the mean of the teacher's
trainings. The inputs come from `wow-addons item-data export` (items.parquet,
variants.parquet), which our addon's ItemData.lua records from the same client
calls the addon makes at a tooltip, so a feature means the same in both places.

write(...) trains it and writes <out>/addon_net.lua, a Lua table the addon's
Estimate.lua runs (`wow-addons price-net` installs it as AuctionatorNeutralHouse_PriceNet).
Its layout, which Estimate.lua follows:

  x = clip((numbers - mu) / sd, -8, 8) ++ the embedding rows (row 0 for an unknown value)
  h = W_in x + b_in
  per block: h = h + W2 silu(W1 layernorm(h) + b1) + b2
  out = W_out layernorm(h) + b_out + ymu        (log copper on 110, 116)

Matrices are flat, row-major (out x in), in arrays of at most CHUNK numbers, each built
by its own function so no Lua function holds more constants than Lua 5.1 allows.
"""
import json
import math
import os
import time

import numpy as np
import pandas as pd

HOUSES = (110, 116)
CATS = ('quality', 'equip', 'kind', 'sfx')
EMB = {'quality': 2, 'equip': 6, 'kind': 6, 'sfx': 8}
WIDTH, BLOCKS = 96, 2
CAT_DROP = 0.05   # share of training rows with each category set to unknown, so row 0 learns
VAL_SHARE = 0.1   # items held out (all their variants) to measure pricing gear never trained on
CHUNK = 8192
N_TESTS = 24
LN_EPS = 1e-5


def log(*a):
    print(time.strftime('%H:%M:%S'), *a, flush=True)


def numeric_names(stats):
    return ['req', 'ilvl', 'lsell'] + list(stats)


def suffix_of(name, base):
    """The suffix as Estimate.lua finds it: the suffixed name less the plain name."""
    if not isinstance(name, str) or not isinstance(base, str):
        return '?'
    if name == base:
        return ''
    if name.startswith(base):
        return name[len(base):].strip()
    return '?'


def features(con, item_data, stats):
    """One row per gear variant the client recorded: item_id, bonus, the numbers and the
    categories, from the item-data export."""
    ip, vp = os.path.join(item_data, 'items.parquet'), os.path.join(item_data, 'variants.parquet')
    if not (os.path.exists(ip) and os.path.exists(vp)):
        return None
    d = con.sql(f"""
        SELECT v.item_id::BIGINT AS item_id, v.bonus::BIGINT AS bonus, v.name AS vname, i.name AS base,
               coalesce(i.req, 0) AS req, coalesce(i.ilvl, 0) AS ilvl, coalesce(i.sell, 0) AS sell,
               i.quality, i.class, i.subclass, coalesce(i.equip, '') AS equip, v.stats
        FROM read_parquet('{vp}') v JOIN read_parquet('{ip}') i USING (item_id)
        WHERE i.class IN (2, 4)""").df()
    rows = []
    for r in d.itertuples(index=False):
        m = dict(zip(r.stats.keys(), r.stats.values())) if isinstance(r.stats, dict) else dict(r.stats or {})
        rows.append([float(r.req), float(r.ilvl), math.log(max(float(r.sell), 1.0))]
                    + [math.log1p(max(float(m.get(k, 0) or 0), 0.0)) for k in stats])
    X = pd.DataFrame(rows, columns=numeric_names(stats))
    X['item_id'], X['bonus'] = d.item_id.values, d.bonus.values
    X['quality'] = d.quality.fillna(-1).astype(int).astype(str).values
    X['equip'] = d.equip.values
    X['kind'] = (d['class'].fillna(-1).astype(int).astype(str) + ':' + d.subclass.fillna(-1).astype(int).astype(str)).values
    X['sfx'] = [suffix_of(n, b) for n, b in zip(d.vname, d.base)]
    return X.drop_duplicates(['item_id', 'bonus']).reset_index(drop=True)


def targets(X, teacher, own, net_k):
    """X's rows with a log price per house: net_fair's blend of the key's own median sale and the
    teacher, as gear_model.peer_pricer makes it. Returns (X, Y [n x 2], weight)."""
    Y, n_sales = [], []
    for h in HOUSES:
        rows = pd.DataFrame({'house': h, 'item_id': X.item_id, 'bonus': X.bonus})
        net = teacher(rows)
        o = rows.merge(own, on=['house', 'item_id', 'bonus'], how='left')
        n = o['size'].fillna(0).values
        Y.append((n * o['median'].fillna(0).values + net_k * net) / (n + net_k))
        n_sales.append(n)
    Y = np.stack(Y, 1).astype('float32')
    n = np.stack(n_sales, 1).sum(1)
    w = (1.0 + np.minimum(n, 5) / 5.0).astype('float32')  # keys with sales of their own count more
    ok = np.isfinite(Y).all(1)
    return X[ok].reset_index(drop=True), Y[ok], w[ok]


def train(X, Y, w, stats, own, seed=1, epochs=200, patience=15, batch=1024, lr=2e-3, wd=1e-4):
    import torch
    import torch.nn as nn
    torch.manual_seed(seed)
    rng = np.random.default_rng(seed)
    cols = numeric_names(stats)
    items = X.item_id.unique()
    held = set(rng.choice(items, size=max(1, int(len(items) * VAL_SHARE)), replace=False).tolist())
    va = X.item_id.isin(held).values
    tr = ~va
    mu = X.loc[tr, cols].mean()
    sd = X.loc[tr, cols].std().replace(0, 1).fillna(1)
    vocab = {c: {v: i + 1 for i, v in enumerate(sorted(X.loc[tr, c].unique()))} for c in CATS}
    ymu = Y[tr].mean(0)

    def enc(d):
        x = ((d[cols] - mu) / sd).fillna(0).clip(-8, 8).values.astype('float32')
        ids = np.stack([d[c].map(vocab[c]).fillna(0).astype('int64').values for c in CATS], 1)
        return torch.tensor(x), torch.tensor(ids)

    class Block(nn.Module):
        def __init__(self):
            super().__init__()
            self.ln = nn.LayerNorm(WIDTH, eps=LN_EPS)
            self.l1 = nn.Linear(WIDTH, WIDTH * 2)
            self.l2 = nn.Linear(WIDTH * 2, WIDTH)

        def forward(self, h):
            return h + self.l2(nn.functional.silu(self.l1(self.ln(h))))

    class Net(nn.Module):
        def __init__(self):
            super().__init__()
            self.embs = nn.ModuleList([nn.Embedding(len(vocab[c]) + 1, EMB[c]) for c in CATS])
            self.inp = nn.Linear(len(cols) + sum(EMB[c] for c in CATS), WIDTH)
            self.blocks = nn.ModuleList([Block() for _ in range(BLOCKS)])
            self.ln = nn.LayerNorm(WIDTH, eps=LN_EPS)
            self.out = nn.Linear(WIDTH, len(HOUSES))
            self.register_buffer('ymu', torch.tensor(ymu))

        def forward(self, x, ids):
            h = self.inp(torch.cat([x] + [m(ids[:, j]) for j, m in enumerate(self.embs)], 1))
            for b in self.blocks:
                h = b(h)
            return self.out(self.ln(h)) + self.ymu

    xtr, itr = enc(X[tr])
    xva, iva = enc(X[va])
    ytr, yva = torch.tensor(Y[tr]), torch.tensor(Y[va])
    wtr, wva = torch.tensor(w[tr]), torch.tensor(w[va])
    net = Net()
    opt = torch.optim.AdamW(net.parameters(), lr=lr, weight_decay=wd)
    huber = nn.HuberLoss(reduction='none', delta=0.5)

    def val_error():
        net.eval()
        with torch.no_grad():
            return float(((net(xva, iva) - yva).abs().mean(1) * wva).sum() / wva.sum())

    best, best_state, bad = 1e9, None, 0
    for ep in range(epochs):
        net.train()
        perm = torch.randperm(len(xtr))
        for s in range(0, len(xtr), batch):
            b = perm[s:s + batch]
            ids = itr[b].masked_fill(torch.rand(itr[b].shape) < CAT_DROP, 0)
            loss = ((huber(net(xtr[b], ids), ytr[b]).mean(1)) * wtr[b]).sum() / wtr[b].sum()
            opt.zero_grad(set_to_none=True)
            loss.backward()
            opt.step()
        v = val_error()
        if v < best - 1e-4:
            best, bad = v, 0
            best_state = {k: t.detach().clone() for k, t in net.state_dict().items()}
        else:
            bad += 1
            if bad >= patience:
                break
    net.load_state_dict(best_state)
    net.eval()

    # On the held-out items' keys with sales of their own: the student against those sales, and
    # the teacher's blended target against them (which saw those sales; a floor, not a rival).
    with torch.no_grad():
        pva = net(xva, iva).numpy()
    sold = []
    for j, h in enumerate(HOUSES):
        o = pd.DataFrame({'house': h, 'item_id': X[va].item_id.values, 'bonus': X[va].bonus.values}) \
            .merge(own, on=['house', 'item_id', 'bonus'], how='left')
        m = o['size'].fillna(0).values >= 3
        if m.any():
            sold.append((np.abs(pva[m, j] - o['median'].values[m]), np.abs(Y[va][m, j] - o['median'].values[m])))
    sale_err = float(np.concatenate([s[0] for s in sold]).mean()) if sold else None
    target_sale_err = float(np.concatenate([s[1] for s in sold]).mean()) if sold else None
    n_sold = int(sum(len(s[0]) for s in sold))
    report = dict(rows=int(len(X)), items=int(len(items)), held_items=len(held), epochs=ep + 1,
                  val_log_err=round(best, 4), sale_log_err=sale_err and round(sale_err, 4),
                  target_sale_log_err=target_sale_err and round(target_sale_err, 4), held_keys_with_sales=n_sold)
    return net, dict(cols=cols, mu=mu, sd=sd, vocab=vocab, ymu=ymu), report, enc


def test_vectors(net, meta, enc, pick):
    """The parity vectors for the Lua forward pass: pick's rows, raw inputs as Estimate.lua builds
    them and the log prices torch gives, then the first row again with every category unknown."""
    import torch
    x, ids = enc(pick)
    x = torch.cat([x, x[:1]])
    ids = torch.cat([ids, torch.zeros_like(ids[:1])])
    with torch.no_grad():
        outs = net(x, ids).numpy()
    tests = []
    for i in range(len(pick) + 1):
        r = pick.iloc[i if i < len(pick) else 0]
        cats = [str(r[c]) for c in CATS] if i < len(pick) else ['<unknown>'] * len(CATS)
        tests.append(dict(num=[float(r[c]) for c in meta['cols']], cats=cats, out=outs[i].tolist()))
    return tests


def lua_value(v):
    if isinstance(v, str):
        return '"' + v.replace('\\', '\\\\').replace('"', '\\"').replace('\n', '\\n') + '"'
    if isinstance(v, bool):
        return 'true' if v else 'false'
    if isinstance(v, (int, np.integer)):
        return str(int(v))
    return '%.7g' % float(v)


def lua_chunks(name, arr):
    """A flat number array as chunks of CHUNK, each from its own function."""
    a = np.asarray(arr, dtype='float64').ravel()
    out = [f'  {name} = {{']
    for s in range(0, len(a), CHUNK):
        out.append('    (function() return {' + ','.join('%.7g' % x for x in a[s:s + CHUNK]) + '} end)(),')
    out.append('  },')
    return out


def to_lua(net, meta, report, tests, stats, generated):
    sd_ = {k: t.detach().cpu().numpy() for k, t in net.state_dict().items()}
    L = ['-- Generated by packages/wow-ah/gear-model (nn/addonnet.py), installed by `wow-addons price-net`;',
         '-- the gear price network AuctionatorNeutralHouse/Estimate.lua runs in game.',
         'AUCTIONATOR_NEUTRAL_HOUSE_PRICENET = {',
         f'  generated = {int(generated)},',
         f'  width = {WIDTH},',
         '  houses = {' + ','.join(str(h) for h in HOUSES) + '},',
         '  stats = {' + ','.join(lua_value(s) for s in stats) + '},',
         '  numeric = {' + ','.join(lua_value(c) for c in meta['cols']) + '},',
         '  mu = {' + ','.join(lua_value(meta['mu'][c]) for c in meta['cols']) + '},',
         '  sd = {' + ','.join(lua_value(meta['sd'][c]) for c in meta['cols']) + '},',
         '  ymu = {' + ','.join(lua_value(v) for v in meta['ymu']) + '},',
         '  report = {' + ','.join(f'{k} = {lua_value(v)}' for k, v in report.items() if v is not None) + '},',
         '  cats = {']
    for j, c in enumerate(CATS):
        voc = ','.join(f'[{lua_value(k)}] = {i}' for k, i in meta['vocab'][c].items())
        L.append(f'    {{name = {lua_value(c)}, dim = {EMB[c]}, vocab = {{{voc}}},')
        L += ['  ' + x for x in lua_chunks('emb', sd_[f'embs.{j}.weight'])]
        L.append('    },')
    L.append('  },')
    L += lua_chunks('inW', sd_['inp.weight'])
    L += lua_chunks('inB', sd_['inp.bias'])
    L.append('  blocks = {')
    for b in range(BLOCKS):
        L.append('    {')
        for nm, key in (('lnG', 'ln.weight'), ('lnB', 'ln.bias'), ('W1', 'l1.weight'), ('b1', 'l1.bias'),
                        ('W2', 'l2.weight'), ('b2', 'l2.bias')):
            L += ['  ' + x for x in lua_chunks(nm, sd_[f'blocks.{b}.{key}'])]
        L.append('    },')
    L.append('  },')
    L += lua_chunks('lnG', sd_['ln.weight'])
    L += lua_chunks('lnB', sd_['ln.bias'])
    L += lua_chunks('outW', sd_['out.weight'])
    L += lua_chunks('outB', sd_['out.bias'])
    # Parity vectors: raw inputs as Estimate.lua builds them, and the log prices torch gives.
    L.append('  tests = {')
    for t in tests:
        L.append('    {num = {' + ','.join('%.9g' % v for v in t['num']) + '}, cats = {'
                 + ','.join(lua_value(v) for v in t['cats']) + '}, out = {'
                 + ','.join('%.9g' % v for v in t['out']) + '}},')
    L.append('  },')
    L.append('}')
    return '\n'.join(L) + '\n'


def write(con, item_data, out, keys, teacher, own, net_k, stats, generated):
    """Trains the addon's network and writes <out>/addon_net.lua. keys: the (item_id, bonus) the
    teacher has inputs for; teacher(rows with house, item_id, bonus) -> log price; own: per
    (house, item_id, bonus) the median and size of its sales' log prices. Returns a one-line note,
    or raises."""
    X = features(con, item_data, stats)
    if X is None or X.empty:
        return f'addon network skipped: no item-data export in {item_data}'
    X = X.merge(keys[['item_id', 'bonus']].astype('int64').drop_duplicates(), on=['item_id', 'bonus'], how='inner')
    if len(X) < 1000:
        return f'addon network skipped: only {len(X)} recorded variants the price network knows'
    X, Y, w = targets(X, teacher, own, net_k)
    net, meta, report, enc = train(X, Y, w, stats, own)
    rng = np.random.default_rng(7)
    pick = X.iloc[rng.choice(len(X), size=min(N_TESTS, len(X)), replace=False)]
    text = to_lua(net, meta, report, test_vectors(net, meta, enc, pick), stats, generated)
    path = os.path.join(out, 'addon_net.lua')
    with open(path + '.new', 'w') as f:
        f.write(text)
    os.replace(path + '.new', path)
    n_par = sum(p.numel() for p in net.parameters())
    return (f'addon network: {n_par} weights on {report["rows"]} variants, held-out items |log error| '
            f'{report["val_log_err"]} vs the teacher, {report["sale_log_err"]} vs their own sales '
            f'(the teacher\'s target {report["target_sale_log_err"]}; {report["held_keys_with_sales"]} keys)')
