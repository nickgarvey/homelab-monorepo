# Checkpoints for the gear model's networks (dnn.py, pricenet.py), so each run starts from the last run's weights and fine-tunes, and trains fresh when the code changed, the market moved, the chain is a week old, or asked to.
"""A Warm is made once per gear_model.py run and handed to each fit. For each
network (by name, e.g. "dnn-seed1") load() returns the saved checkpoint or
None with the reason it can't be used, and save() stages the new one; commit()
at the end of a successful run renames the staged files into place, so a run
that fails leaves the earlier checkpoints as they were.

A checkpoint holds the weights, the encoder (vocabularies, mean and spread of
the numeric inputs), the hyperparameters, the code fingerprint, the time of
the newest data it saw, when its chain of warm starts began (lineage_start),
and its validation skill.

Skill is 1 - loss / baseline loss on the validation set (the baseline predicts
the validation set's own mean), so it compares across days whose sale rate or
price level differ. A loaded model whose skill on today's validation set is
under (1 - drift_limit) x its saved skill no longer fits the market: the fit
starts fresh (drift()).
"""
import hashlib
import os

import pandas as pd

SCHEMA = 1
HERE = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
# The files that build the networks' inputs and the networks: any change to them retrains fresh.
CODE = ('gear_model.py', 'auctions.sql', 'nn/bakeoff.py', 'nn/peers.py', 'nn/dnn.py', 'nn/dnnsell.py',
        'nn/pricenet.py', 'nn/xgbsell.py', 'nn/candreplay.py', 'nn/ckpt.py')


def fingerprint():
    h = hashlib.sha256()
    for f in CODE:
        h.update(f.encode() + b'\0')
        with open(os.path.join(HERE, f), 'rb') as fh:
            h.update(fh.read())
    return h.hexdigest()[:16]


def plain(v):
    """A vocabulary key as a plain Python value (numpy ints pickle fine but compare by type)."""
    return v.item() if hasattr(v, 'item') else v


def extend_vocab(old, values):
    """old (value -> index from 1) with the values not in it appended; returns (vocab, number added)."""
    vocab = dict(old)
    added = 0
    for v in pd.unique(values):
        v = plain(v)
        if v not in vocab:
            vocab[v] = len(vocab) + 1
            added += 1
    return vocab, added


def grow_embeddings(state, prefix, sizes):
    """Resizes the embedding tables <prefix><j>.weight in a state dict to sizes[j] rows, new rows
    starting as row 0 (the 'unseen' id, which the id dropout trains on every batch)."""
    import torch
    for j, n in enumerate(sizes):
        k = f'{prefix}{j}.weight'
        w = state[k]
        if w.shape[0] < n:
            state[k] = torch.cat([w, w[0:1].expand(n - w.shape[0], -1).clone()], 0)
    return state


class Warm:
    def __init__(self, models_dir, data_end, fresh=False, max_lineage='7D', drift_limit=0.10, log=print):
        self.dir, self.fresh, self.log = models_dir, fresh, log
        self.data_end = pd.Timestamp(data_end)
        if self.data_end.tzinfo is None:
            self.data_end = self.data_end.tz_localize('UTC')
        self.max_lineage = pd.Timedelta(max_lineage)
        self.drift_limit = drift_limit
        self.code = fingerprint()
        self.staged = []
        self.report = {}  # name -> how it was trained, for out/training.json
        self.skills = {}  # name -> the loaded model's validation skill today against its saved one

    def path(self, name):
        return os.path.join(self.dir, name + '.pt')

    def load(self, name, hp, num_cols):
        """(checkpoint, None) when it can warm-start this fit, else (None, why not)."""
        import torch
        if self.fresh:
            return None, 'asked for a fresh training'
        p = self.path(name)
        if not os.path.exists(p):
            return None, 'no checkpoint'
        try:
            ck = torch.load(p, map_location='cpu', weights_only=False)
        except Exception as e:  # a damaged file only costs a fresh training
            return None, f'unreadable checkpoint ({e})'
        if ck.get('schema') != SCHEMA:
            return None, 'checkpoint format changed'
        if ck.get('code') != self.code:
            return None, 'the model code changed'
        if ck.get('hp') != hp or list(ck.get('num_cols', [])) != list(num_cols):
            return None, 'inputs or hyperparameters changed'
        end, start = pd.Timestamp(ck['trained_through']), pd.Timestamp(ck['lineage_start'])
        if end > self.data_end:
            return None, f'checkpoint is newer than the data ({end:%Y-%m-%d %H:%M})'
        if self.data_end - start > self.max_lineage:
            return None, f'its chain began {start:%Y-%m-%d %H:%M}, over {self.max_lineage.days} days ago'
        return ck, None

    def drift(self, name, ck, skill):
        """Whether a loaded model's skill on today's validation set says the market moved."""
        old = ck['skill']
        self.skills[name] = f'{skill:.3f} (saved {old:.3f})'
        if old > 0 and skill < old * (1 - self.drift_limit):
            why = f'market moved (validation skill {skill:.3f}, was {old:.3f})'
            self.note(name, 'fresh', why)
            return True
        return False

    def note(self, name, mode, why, **kw):
        self.report[name] = dict(mode=mode, why=why, **kw)
        self.log(f'  {name}: {mode}' + (f' ({why})' if why else '') +
                 ''.join(f', {k} {v}' for k, v in kw.items()))

    def save(self, name, state, encoder, hp, num_cols, skill, lineage_start):
        import torch
        os.makedirs(self.dir, exist_ok=True)
        tmp = self.path(name) + '.new'
        torch.save(dict(schema=SCHEMA, code=self.code, hp=hp, num_cols=list(num_cols),
                        state={k: v.detach().cpu() for k, v in state.items()}, encoder=encoder,
                        trained_through=str(self.data_end), lineage_start=str(lineage_start),
                        skill=float(skill)), tmp)
        self.staged.append(name)

    def commit(self):
        for name in self.staged:
            os.replace(self.path(name) + '.new', self.path(name))
        self.staged = []
