# A deep sell model for gear listings: a residual MLP over the numeric features with learned embeddings of the item, key, suffix, slot, armor or weapon type, quality, level band and house, the item and key embeddings dropped often so it learns from the kind of gear.
"""fit_dnn(tr, va, num_cols) trains on tr (p_sale_8h labels, else sale_8h), early-stops on
va's log loss and returns pred(d) -> p. Needs torch with CUDA (gear-model-nn).

Categorical inputs (0 = unseen in training): item_id, key (item:bonus),
bonus, slot, kind, quality, band, house. With probability id_drop the item
and key ids of a training row are replaced by 'unseen', so every prediction
must also work from the attributes alone: an item with a thin or misleading
history of its own is judged as gear of its kind. On held-out listings of
2026-12-04/05 (deploy-research/gear/listingbench.py) id_drop 0.8 gave AUC
0.871 on 110 and 0.819 on 116 against XGBoost's 0.870 and 0.812; 0.3 gave
0.862 and 0.809, and no ids at all (1.0) 0.826 and 0.769.
"""
import time

import numpy as np
import pandas as pd

EPS = 1e-4


def label(d):
    return (d.p_sale_8h if 'p_sale_8h' in d else d.sale_8h).astype(float).values
CATS = ('item_id', 'key', 'bonus', 'slot', 'kind', 'quality', 'band', 'house')
DROPPABLE = ('item_id', 'key')


def log(*a):
    print(time.strftime('%H:%M:%S'), *a, flush=True)


def _raw(d):
    return {'item_id': d.item_id.astype('int64'), 'key': d.item_id.astype(str) + ':' + d.bonus.astype(str),
            'bonus': d.bonus.astype('int64'), 'slot': d.slot.astype(str), 'kind': d.kind.astype(str),
            'quality': d.quality.astype(str), 'band': d.band.astype(str), 'house': d.house.astype('int64')}


# Fine-tuning a warm start: a lower peak rate and fewer epochs than a fresh training.
WARM_LR, WARM_EPOCHS, WARM_PATIENCE = 3e-4, 10, 1


def logloss(y, p):
    p = np.clip(p, EPS, 1 - EPS)
    return float(-np.mean(y * np.log(p) + (1 - y) * np.log(1 - p)))


def fit_dnn(tr, va, num_cols, seed=1, width=512, blocks=4, emb=24, drop=0.15, wd=1e-4, id_drop=0.8,
            epochs=40, batch=16384, lr=1e-3, patience=6, warm=None, name='dnn', shared=None):
    """warm: a ckpt.Warm, to start from its checkpoint called name and save the result there;
    without it the network trains from random weights and is not saved. shared: one dict passed to
    every seed's fit on the same tr and va, which then encodes them once (the inputs are the same
    for each seed whenever their encoders match); drop it once the fits are done, as it holds the
    encoded rows on the GPU."""
    hp = dict(width=width, blocks=blocks, emb=emb, drop=drop, wd=wd, id_drop=id_drop, batch=batch)
    ck = None
    if warm is not None:
        ck, why = warm.load(name, hp, num_cols)
        if ck is None:
            warm.note(name, 'fresh', why)
    while True:
        f = _fit(tr, va, num_cols, seed, hp, epochs, lr, patience, warm, name, ck, shared)
        if f is not None:
            return f
        ck = None  # the checkpoint no longer fits the market: train fresh


def _fit(tr, va, num_cols, seed, hp, epochs, lr, patience, warm, name, ck, shared=None):
    """One training, from ck when given; None when ck's skill on va says the market moved."""
    sh = shared if shared is not None else {}
    if 'raw_tr' not in sh:
        sh['raw_tr'], sh['raw_va'] = _raw(tr), _raw(va)
    raw_tr = sh['raw_tr']
    import torch
    import torch.nn as nn
    import ckpt
    width, blocks, emb, drop, wd, id_drop, batch = (
        hp[k] for k in ('width', 'blocks', 'emb', 'drop', 'wd', 'id_drop', 'batch'))
    torch.manual_seed(seed)
    np.random.seed(seed)
    dev = 'cuda' if torch.cuda.is_available() else 'cpu'

    added = 0
    if ck is not None:
        # the saved scaling, so each input means to the saved weights what it meant when they were trained
        mu, sd = pd.Series(ck['encoder']['mu']), pd.Series(ck['encoder']['sd'])
        vocab = {}
        for c, s in raw_tr.items():
            vocab[c], n = ckpt.extend_vocab(ck['encoder']['vocab'][c], s)
            added += n if c == 'key' else 0
        lineage = ck['lineage_start']
        epochs, lr, patience = WARM_EPOCHS, WARM_LR, WARM_PATIENCE
    else:
        xt = tr[num_cols].astype('float32').replace([np.inf, -np.inf], np.nan)
        mu, sd = xt.mean(), xt.std().replace(0, 1).fillna(1)
        vocab = {c: {ckpt.plain(v): i + 1 for i, v in enumerate(pd.unique(s))} for c, s in raw_tr.items()}
        lineage = warm.data_end if warm is not None else None

    def enc(d, raw=None):
        raw = raw if raw is not None else _raw(d)
        ids = np.stack([raw[c].map(vocab[c]).fillna(0).astype('int64').values for c in CATS], 1)
        x = ((d[num_cols].astype('float32').replace([np.inf, -np.inf], np.nan) - mu) / sd).fillna(0).clip(-8, 8)
        miss = d[num_cols].isna().astype('float32').values
        x = np.concatenate([x.values.astype('float32'), miss], 1)
        return torch.tensor(x, device=dev), torch.tensor(ids, device=dev)

    sizes = [len(vocab[c]) + 1 for c in CATS]
    edims = [emb * 2 if c in DROPPABLE else (emb if c in ('bonus', 'kind', 'band') else 8) for c in CATS]
    droppable = torch.tensor([c in DROPPABLE for c in CATS], device=dev)
    d_num = 2 * len(num_cols)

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
            self.inp = nn.Linear(d_num + sum(edims), width)
            self.blocks = nn.Sequential(*[Block() for _ in range(blocks)])
            self.out = nn.Sequential(nn.LayerNorm(width), nn.Linear(width, 1))

        def forward(self, x, ids):
            e = [m(ids[:, j]) for j, m in enumerate(self.embs)]
            return self.out(self.blocks(self.inp(torch.cat([x] + e, 1)))).squeeze(1)

    hit = sh.get('enc')
    if hit is not None and hit[0] == vocab and hit[1].equals(mu) and hit[2].equals(sd):
        xtr, itr, ytr, xva, iva, yva = hit[3]  # an earlier seed encoded the same rows the same way
    else:
        xtr, itr = enc(tr, raw_tr)
        ytr = torch.tensor(label(tr).astype('float32'), device=dev)
        xva, iva = enc(va, sh['raw_va'])
        yva = label(va)
        if shared is not None:
            shared['enc'] = (vocab, mu, sd, (xtr, itr, ytr, xva, iva, yva))
    net = Net().to(dev)
    if ck is not None:
        net.load_state_dict(ckpt.grow_embeddings(dict(ck['state']), 'embs.', sizes))
    opt = torch.optim.AdamW(net.parameters(), lr=lr, weight_decay=wd)
    steps = epochs * ((len(xtr) + batch - 1) // batch)
    sched = torch.optim.lr_scheduler.OneCycleLR(opt, max_lr=lr, total_steps=steps, pct_start=0.1)
    lossf = nn.BCEWithLogitsLoss()

    def predict(x, ids):
        net.eval()
        out = []
        with torch.no_grad():
            for s in range(0, len(x), 131072):
                out.append(torch.sigmoid(net(x[s:s + 131072], ids[s:s + 131072])))
        return torch.cat(out).float().cpu().numpy()

    best, best_state, bad, ep = 1e9, None, 0, 0
    base = logloss(yva, np.full(len(yva), yva.mean()))
    if ck is not None:
        # the loaded model as it is: today's starting point, and the drift check
        best = logloss(yva, predict(xva, iva))
        if warm.drift(name, ck, 1 - best / base):
            return None
        best_state = {k: v.detach().clone() for k, v in net.state_dict().items()}
    n = len(xtr)
    for ep in range(epochs):
        net.train()
        perm = torch.randperm(n, device=dev)
        for s in range(0, n, batch):
            b = perm[s:s + batch]
            ids = itr[b]
            if id_drop > 0:
                m = (torch.rand(ids.shape, device=dev) < id_drop) & droppable
                ids = ids.masked_fill(m, 0)
            with torch.autocast(device_type=dev, dtype=torch.bfloat16, enabled=dev == 'cuda'):
                loss = lossf(net(xtr[b], ids).float(), ytr[b])
            opt.zero_grad(set_to_none=True)
            loss.backward()
            torch.nn.utils.clip_grad_norm_(net.parameters(), 1.0)
            opt.step()
            sched.step()
        ll = logloss(yva, predict(xva, iva))
        if ll < best - 1e-5:
            best, bad = ll, 0
            best_state = {k: v.detach().clone() for k, v in net.state_dict().items()}
        else:
            bad += 1
            if bad >= patience:
                break
    net.load_state_dict(best_state)
    log(f'  dnn on {dev}: {n} rows, best val logloss {best:.4f}, stopped at epoch {ep + 1}')
    if warm is not None:
        if ck is not None:
            warm.note(name, 'warm', None, start=ck['trained_through'], skill=warm.skills.get(name), new_keys=added,
                      epochs=ep + 1)
        warm.save(name, best_state, dict(mu=mu.to_dict(), sd=sd.to_dict(), vocab=vocab), hp, num_cols,
                  1 - best / base, lineage)

    def pred(d):
        x, ids = enc(d)
        return predict(x, ids)
    return pred
