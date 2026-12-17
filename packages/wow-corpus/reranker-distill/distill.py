"""Distil Qwen3-Reranker-4B into Qwen3-Reranker-0.6B on the WoW corpus.

ait nix-vuUmz.18: the 4B reranker is too slow on wabbajack's iGPU (8.5 s per
search, 50 passages) and the stock 0.6B (1.7 s) ranks no better than the
embedder on this corpus. This trains the 0.6B to reproduce the 4B's ranking.

Steps, each resumable, with state in the bake-off database (README.md):

    sample      pick training chunks, none from the bake-off's eval set
    questions   one player question per chunk, written by Claude (Message Batches)
    candidates  each question's top 50 passages: the embedder + the HNSW index
    teacher     the 4B reranker's score for every (question, passage)
    train       fine-tune the 0.6B on the teacher's scores, listwise
    export      the student as a Hugging Face directory the llama.cpp converter
                recognises as a Qwen3 reranker

The model wabbajack serves (hosts/wabbajack/corpus-search.nix) is epoch 2 of
`train --epochs 2` on 9,205 questions, exported, converted with llama.cpp's
convert_hf_to_gguf.py (f16) and quantised to Q8_0: nDCG@10 0.624 on the
bake-off's 100 questions (judge claude-opus-5-5), against 0.640 for the 4B
and 0.540 for the stock 0.6B. It is pushed with oras as
oci.garvey.sh/models/qwen3-reranker-0.6b-wow:v1e2-q8_0.
"""

import argparse
import json
import math
import os
import random
import sys
import time
import urllib.request
from concurrent.futures import ThreadPoolExecutor

import psycopg

DSN = os.environ.get("PGURL") or "postgresql://corpus:{}@127.0.0.1:5433/corpus".format(
    open(os.path.expanduser("~/wow-corpus-rag/pgpass")).read().strip()
    if os.path.exists(os.path.expanduser("~/wow-corpus-rag/pgpass"))
    else os.environ.get("PGPASSWORD", "")
)

# What llama-server sends for every pair: tokenizer.chat_template.rerank in the
# GGUF, with its fixed instruction. The student must train on exactly this.
SYSTEM = (
    "<|im_start|>system\nJudge whether the Document meets the requirements based on the Query "
    'and the Instruct provided. Note that the answer can only be "yes" or "no".<|im_end|>\n'
    "<|im_start|>user\n<Instruct>: Given a web search query, retrieve relevant passages that answer the query\n"
)
TAIL = "<|im_end|>\n<|im_start|>assistant\n<think>\n\n</think>\n\n"


def pair_text(query, doc):
    return f"{SYSTEM}<Query>: {query}\n<Document>: {doc}{TAIL}"


# The embedder's instruction for questions (the corpus's documents have none).
EMBED_PREFIX = "Instruct: Given a question about World of Warcraft: Forever, retrieve forum posts and articles that answer it\nQuery:"

SCHEMA = """
CREATE TABLE IF NOT EXISTS distill_chunks (chunk_id text PRIMARY KEY REFERENCES chunks);
CREATE TABLE IF NOT EXISTS distill_questions (
  chunk_id text PRIMARY KEY REFERENCES chunks, style text NOT NULL, question text NOT NULL);
CREATE TABLE IF NOT EXISTS distill_cands (
  chunk_id text NOT NULL REFERENCES distill_questions, rank int NOT NULL, cand text NOT NULL REFERENCES chunks,
  PRIMARY KEY (chunk_id, rank));
CREATE TABLE IF NOT EXISTS distill_teacher (
  chunk_id text NOT NULL, cand text NOT NULL, z real NOT NULL, PRIMARY KEY (chunk_id, cand));
CREATE TABLE IF NOT EXISTS distill_batches (batch text PRIMARY KEY, kind text NOT NULL, done bool NOT NULL DEFAULT false);
"""


def db():
    c = psycopg.connect(DSN, autocommit=True)
    c.execute(SCHEMA)
    return c


def log(*a):
    print(time.strftime("%H:%M:%S"), *a, file=sys.stderr, flush=True)


# --- sample -------------------------------------------------------------------

def cmd_sample(args):
    c = db()
    c.execute("""
        INSERT INTO distill_chunks
        SELECT id FROM chunks c
        WHERE embedding IS NOT NULL AND tokens >= 100
          AND NOT EXISTS (SELECT 1 FROM eval_set e WHERE e.id = c.id)
          AND topic_key NOT IN (SELECT 'forums-us:topic:' || split_part(note, ' ', 2) FROM questions WHERE kind = 'forum')
        ORDER BY md5(id || %s) LIMIT %s
        ON CONFLICT DO NOTHING""", (args.seed, args.n))
    log("training chunks:", c.execute("SELECT count(*) FROM distill_chunks").fetchone()[0])


# --- questions ----------------------------------------------------------------

STYLES = {
    "howto": "a practical how-to or what-is question a player would type (how something works, where to get it, what it does)",
    "change": "a question about how WoW Forever differs from Classic or from an earlier Forever patch, as a player would ask it",
    "community": "a question about what players think, report or recommend (balance, problems, best choices)",
    "specific": "a short, specific factual question (a number, a name, a place, a yes/no fact)",
}

QPROMPT = """Below is a passage from the official World of Warcraft: Forever forum or a Warcraft Tavern article.
Write {style}, that this passage helps to answer.

Rules:
- Write it the way a player would ask a search engine or a friend: natural, not a quiz, without quoting the passage.
- Do not reuse the topic title's wording. Do not mention "the passage", "the post" or "the forum".
- At most 25 words. Only English.
- If the passage holds nothing a player could ask about (pure banter, off-topic), answer exactly SKIP.

Reply with the question only.

Passage:
{text}"""


def cmd_questions(args):
    import anthropic
    from anthropic.types.message_create_params import MessageCreateParamsNonStreaming
    from anthropic.types.messages.batch_create_params import Request

    c = db()
    client = anthropic.Anthropic()
    if args.collect:
        for (batch,) in c.execute("SELECT batch FROM distill_batches WHERE kind = 'questions' AND NOT done").fetchall():
            while True:
                b = client.messages.batches.retrieve(batch)
                if b.processing_status == "ended":
                    break
                log(batch, "processing", b.request_counts.processing)
                time.sleep(30)
            ok = skip = bad = 0
            for r in client.messages.batches.results(batch):
                chunk_id, style = r.custom_id.split("-", 1)
                if r.result.type != "succeeded":
                    bad += 1
                    continue
                m = r.result.message
                text = "".join(b.text for b in m.content if b.type == "text").strip().strip('"')
                if not text or text.upper().startswith("SKIP") or m.stop_reason != "end_turn":
                    skip += 1
                    continue
                c.execute("INSERT INTO distill_questions VALUES (%s, %s, %s) ON CONFLICT DO NOTHING", (chunk_id, style, text))
                ok += 1
            c.execute("UPDATE distill_batches SET done = true WHERE batch = %s", (batch,))
            log(batch, "questions", ok, "skipped", skip, "failed", bad)
        return
    rows = c.execute("""SELECT d.chunk_id, ch.text FROM distill_chunks d JOIN chunks ch ON ch.id = d.chunk_id
        WHERE NOT EXISTS (SELECT 1 FROM distill_questions q WHERE q.chunk_id = d.chunk_id)""").fetchall()
    rnd = random.Random(args.seed)
    reqs = []
    for chunk_id, text in rows:
        style = rnd.choice(list(STYLES))
        reqs.append(Request(custom_id=f"{chunk_id}-{style}", params=MessageCreateParamsNonStreaming(
            model=args.model, max_tokens=400,
            # A one-line question needs no reasoning; thinking on (the
            # default) used up the token cap on most requests.
            thinking={"type": "disabled"},
            messages=[{"role": "user", "content": QPROMPT.format(style=STYLES[style], text=text)}])))
    for i in range(0, len(reqs), 10000):
        b = client.messages.batches.create(requests=reqs[i:i + 10000])
        c.execute("INSERT INTO distill_batches (batch, kind) VALUES (%s, 'questions')", (b.id,))
        log("submitted", b.id, len(reqs[i:i + 10000]))


# --- candidates ---------------------------------------------------------------

def post(url, body, timeout=600):
    req = urllib.request.Request(url, data=json.dumps(body).encode(), headers={"Content-Type": "application/json"})
    for attempt in range(5):
        try:
            with urllib.request.urlopen(req, timeout=timeout) as r:
                return json.load(r)
        except Exception as e:  # noqa: BLE001 - retried, then raised
            if attempt == 4:
                raise
            log("retry", url, e)
            time.sleep(5 * (attempt + 1))


def vec_text(v):
    return "[" + ",".join(f"{x:.7g}" for x in v) + "]"


def cmd_candidates(args):
    c = db()
    rows = c.execute("""SELECT q.chunk_id, q.question FROM distill_questions q
        WHERE NOT EXISTS (SELECT 1 FROM distill_cands d WHERE d.chunk_id = q.chunk_id)""").fetchall()
    log("questions to search:", len(rows))
    for i in range(0, len(rows), 64):
        part = rows[i:i + 64]
        out = post(args.embed_url + "/embeddings", {"model": "x", "input": [EMBED_PREFIX + q for _, q in part]})
        vecs = [d["embedding"] for d in sorted(out["data"], key=lambda d: d["index"])]
        with c.transaction():
            c.execute("SET LOCAL hnsw.ef_search = 100")
            for (chunk_id, _), v in zip(part, vecs):
                ids = [r[0] for r in c.execute(
                    "SELECT id FROM chunks ORDER BY embedding <=> %s::halfvec(2560) LIMIT %s", (vec_text(v), args.k))]
                with c.cursor() as cur:
                    cur.executemany("INSERT INTO distill_cands VALUES (%s, %s, %s) ON CONFLICT DO NOTHING",
                                    [(chunk_id, r + 1, cid) for r, cid in enumerate(ids)])
        if (i // 64) % 20 == 0:
            log("searched", i + len(part), "of", len(rows))


# --- teacher ------------------------------------------------------------------

def logit(s):
    s = min(max(s, 1e-7), 1 - 1e-7)
    return math.log(s / (1 - s))


def cmd_teacher(args):
    c = db()
    todo = c.execute("""SELECT q.chunk_id, q.question FROM distill_questions q
        WHERE EXISTS (SELECT 1 FROM distill_cands d WHERE d.chunk_id = q.chunk_id)
          AND NOT EXISTS (SELECT 1 FROM distill_teacher t WHERE t.chunk_id = q.chunk_id)""").fetchall()
    log("questions to score:", len(todo))

    def one(item):
        chunk_id, question = item
        cands = psycopg.connect(DSN).execute(
            "SELECT d.cand, ch.text FROM distill_cands d JOIN chunks ch ON ch.id = d.cand WHERE d.chunk_id = %s ORDER BY d.rank",
            (chunk_id,)).fetchall()
        out = post(args.rerank_url + "/rerank", {"model": "x", "query": question,
                                                  "documents": [t for _, t in cands], "top_n": len(cands)})
        return chunk_id, [(cands[r["index"]][0], logit(r["relevance_score"])) for r in out["results"]]

    start = time.time()
    with ThreadPoolExecutor(args.workers) as ex:
        for n, (chunk_id, scores) in enumerate(ex.map(one, todo), 1):
            with c.cursor() as cur:
                cur.executemany("INSERT INTO distill_teacher VALUES (%s, %s, %s) ON CONFLICT DO NOTHING",
                                [(chunk_id, cid, z) for cid, z in scores])
            if n % 200 == 0:
                rate = n / (time.time() - start)
                log("scored", n, "of", len(todo), f"{rate:.2f} q/s, {(len(todo) - n) / rate / 60:.0f} min left")


# --- train --------------------------------------------------------------------

def cmd_train(args):
    import torch
    import torch.nn.functional as F
    from transformers import AutoModelForCausalLM, AutoTokenizer

    torch.manual_seed(args.seed)
    c = db()
    groups = {}
    rows = c.execute("""SELECT q.chunk_id, q.question, t.cand, ch.text, t.z FROM distill_teacher t
        JOIN distill_questions q ON q.chunk_id = t.chunk_id JOIN chunks ch ON ch.id = t.cand""").fetchall()
    for chunk_id, question, _, text, z in rows:
        g = groups.setdefault(chunk_id, {"q": question, "docs": [], "z": []})
        g["docs"].append(text)
        g["z"].append(z)
    keys = sorted(groups)
    random.Random(args.seed).shuffle(keys)
    dev = keys[: args.dev]
    train = keys[args.dev:]
    log("questions: train", len(train), "dev", len(dev))

    tok = AutoTokenizer.from_pretrained(args.student, padding_side="left")
    model = AutoModelForCausalLM.from_pretrained(args.student, torch_dtype=torch.bfloat16, attn_implementation="sdpa").cuda()
    model.gradient_checkpointing_enable()
    model.config.use_cache = False
    yes = tok.convert_tokens_to_ids("yes")
    no = tok.convert_tokens_to_ids("no")

    def scores(q, docs):
        enc = tok([pair_text(q, d) for d in docs], padding=True, truncation=True, max_length=1024, return_tensors="pt").to("cuda")
        # Only the yes/no rows of lm_head at the last position matter (what
        # llama.cpp's rerank head computes); projecting every position onto
        # the whole vocabulary would take gigabytes.
        last = model.model(**enc).last_hidden_state[:, -1, :]
        w = model.lm_head.weight[[yes, no]]
        logits = last @ w.T
        return (logits[:, 0] - logits[:, 1]).float()

    def evaluate():
        model.eval()
        agree, kl_sum = [], 0.0
        with torch.no_grad():
            for k in dev:
                g = groups[k]
                s = torch.cat([scores(g["q"], g["docs"][i:i + 25]) for i in range(0, len(g["docs"]), 25)])
                t = torch.tensor(g["z"], device="cuda")
                kl_sum += F.kl_div(F.log_softmax(s / args.temp, 0), F.log_softmax(t / args.temp, 0), log_target=True, reduction="sum").item()
                top_t = set(torch.topk(t, 10).indices.tolist())
                top_s = set(torch.topk(s, 10).indices.tolist())
                agree.append(len(top_t & top_s) / 10)
        model.train()
        return kl_sum / len(dev), sum(agree) / len(agree)

    opt = torch.optim.AdamW(model.parameters(), lr=args.lr, weight_decay=0.01)
    steps = len(train) * args.epochs
    sched = torch.optim.lr_scheduler.LambdaLR(opt, lambda s: min(1.0, (s + 1) / 200) * max(0.0, 1 - s / steps))
    kl0, top0 = evaluate()
    log(f"before: dev KL {kl0:.4f}, top-10 overlap with teacher {top0:.3f}")
    model.train()
    step = 0
    for epoch in range(args.epochs):
        random.Random(args.seed + epoch).shuffle(train)
        for k in train:
            g = groups[k]
            idx = list(range(len(g["docs"])))
            if len(idx) > args.group:
                # Keep the teacher's top 10 and a random rest, so every group
                # holds the hard positives.
                top = sorted(idx, key=lambda i: -g["z"][i])[:10]
                rest = [i for i in idx if i not in top]
                random.shuffle(rest)
                idx = top + rest[: args.group - 10]
            s = scores(g["q"], [g["docs"][i] for i in idx])
            t = torch.tensor([g["z"][i] for i in idx], device="cuda")
            loss = F.kl_div(F.log_softmax(s / args.temp, 0), F.log_softmax(t / args.temp, 0), log_target=True, reduction="sum")
            loss = loss + args.mse * F.mse_loss(s, t)
            loss.backward()
            torch.nn.utils.clip_grad_norm_(model.parameters(), 1.0)
            opt.step()
            sched.step()
            opt.zero_grad(set_to_none=True)
            step += 1
            if step % 200 == 0:
                log(f"epoch {epoch} step {step}/{steps} loss {loss.item():.4f} lr {sched.get_last_lr()[0]:.2e}")
            if step % args.eval_every == 0:
                kl, top = evaluate()
                log(f"step {step}: dev KL {kl:.4f}, top-10 overlap {top:.3f}")
        kl, top = evaluate()
        log(f"after epoch {epoch}: dev KL {kl:.4f}, top-10 overlap {top:.3f}")
        out = os.path.join(args.out, f"epoch-{epoch + 1}")
        model.save_pretrained(out, safe_serialization=True)
        tok.save_pretrained(out)
        log("saved", out)


# --- export -------------------------------------------------------------------

def cmd_export(args):
    import shutil
    # The llama.cpp converter adds the rerank head (from the yes/no rows of
    # lm_head) only for a directory it recognises as a Qwen3 reranker: its
    # name, or the model card's heading.
    os.makedirs(args.out, exist_ok=True)
    # Weights and config from training; the tokenizer, which training does not
    # change, from the base model, since the converter's transformers cannot
    # read the tokenizer_config.json a newer transformers writes.
    for f in ("model.safetensors", "config.json"):
        shutil.copy(os.path.join(args.trained, f), args.out)
    for f in os.listdir(args.base):
        if f.startswith(("tokenizer", "vocab", "merges", "special_tokens", "generation_config")):
            shutil.copy(os.path.join(args.base, f), args.out)
    with open(os.path.join(args.out, "README.md"), "w") as fh:
        fh.write("# Qwen3-Reranker-0.6B, distilled from Qwen3-Reranker-4B on the WoW Forever corpus (ait nix-vuUmz.18)\n")
    log("exported", args.out)


def main():
    p = argparse.ArgumentParser()
    sub = p.add_subparsers(dest="cmd", required=True)
    s = sub.add_parser("sample")
    s.add_argument("--n", type=int, default=10000)
    s.add_argument("--seed", default="distill1")
    s = sub.add_parser("questions")
    s.add_argument("--model", default="claude-haiku-5-5")
    s.add_argument("--seed", type=int, default=1)
    s.add_argument("--collect", action="store_true")
    s = sub.add_parser("candidates")
    s.add_argument("--embed-url", default="http://127.0.0.1:8090/v1")
    s.add_argument("--k", type=int, default=50)
    s = sub.add_parser("teacher")
    s.add_argument("--rerank-url", default="http://127.0.0.1:8091/v1")
    s.add_argument("--workers", type=int, default=4)
    s = sub.add_parser("train")
    s.add_argument("--student", default="/models/Qwen3-Reranker-0.6B")
    s.add_argument("--out", default="/models/student")
    s.add_argument("--epochs", type=int, default=1)
    s.add_argument("--lr", type=float, default=1e-5)
    s.add_argument("--temp", type=float, default=1.0)
    s.add_argument("--mse", type=float, default=0.01)
    s.add_argument("--group", type=int, default=30)
    s.add_argument("--dev", type=int, default=300)
    s.add_argument("--eval-every", type=int, default=2000)
    s.add_argument("--seed", type=int, default=1)
    s = sub.add_parser("export")
    s.add_argument("--trained", default="/models/student")
    s.add_argument("--base", default="/models/Qwen3-Reranker-0.6B")
    s.add_argument("--out", default="/models/Qwen3-Reranker-0.6B-wow")
    args = p.parse_args()
    globals()["cmd_" + args.cmd](args)


if __name__ == "__main__":
    main()
