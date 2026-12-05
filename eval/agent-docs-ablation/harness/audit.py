#!/usr/bin/env python3
"""Leak audit and scorecard from transcripts and grades."""
import json, os, re, statistics, sys

sys.path.insert(0, os.path.dirname(__file__))
from run import MAP, OUT, RUNS, TX

DOC_RE = re.compile(r"(docs/[\w.-]*|reference\.md|rex\.md|rex-migration\.md|README\.md|ONBOARDING\.md|SKILL\.md)")

def tool_calls(path):
    calls = []
    for line in open(path):
        try: e = json.loads(line)
        except ValueError: continue
        if e.get("type") != "assistant": continue
        for c in e.get("message", {}).get("content", []):
            if c.get("type") == "tool_use":
                calls.append((c["name"], c.get("input", {})))
    return calls

def result_meta(path):
    for line in open(path):
        try: e = json.loads(line)
        except ValueError: continue
        if e.get("type") == "result":
            return {"turns": e.get("num_turns"), "cost": e.get("total_cost_usd"), "ms": e.get("duration_ms")}
    return {}

def audit(rid):
    root = f"{RUNS}/{rid}"
    docs, outside, denied = set(), set(), 0
    for name, inp in tool_calls(f"{TX}/{rid}.jsonl"):
        s = json.dumps(inp)
        for m in DOC_RE.findall(s):
            docs.add(f"{name}:{m}")
        for p in re.findall(r'(/(?:Users|private|tmp|var)/[^\s"\'\\]+)', s):
            if not p.startswith(root) and "go-build" not in p:
                outside.add(p)
    return sorted(docs), sorted(outside)

def main():
    m = json.load(open(MAP))
    rows = []
    for rid, meta in m.items():
        g = json.load(open(f"{OUT}/{rid}.json"))
        j = json.load(open(f"{OUT}/{rid}.judge.json")) if os.path.exists(f"{OUT}/{rid}.judge.json") else {}
        docs, outside = audit(rid)
        total = g["probe_score"] + g["hygiene"] + g["suite"] + j.get("judge", 0)
        rows.append({**meta, "rid": rid, "total": round(total, 2), **g, "judge": j.get("judge"),
                     "judge_reason": j.get("reason"), "docs_touched": docs, "outside": outside,
                     **result_meta(f"{TX}/{rid}.jsonl")})
    json.dump(rows, open(f"{OUT}/scorecard.json", "w"), indent=1)
    med = {}
    for t in ("T1", "T2"):
        for c in ("A", "B", "C"):
            xs = [r["total"] for r in rows if r["task"] == t and r["cond"] == c]
            med[(t, c)] = statistics.median(xs) if xs else None
            print(t, c, "scores", sorted(xs), "median", med[(t, c)])
    score = {c: (med[("T1", c)] + med[("T2", c)]) / 2 for c in "ABC"}
    print("condition score", score)
    for r in sorted(rows, key=lambda r: (r["task"], r["cond"], r["rep"])):
        print(r["task"], r["cond"], r["rep"], r["total"], f"p{r['probes_passed']} h{r['hygiene']} s{r['suite']} j{r['judge']}",
              f"turns={r.get('turns')} cost={r.get('cost')}", "docs:", r["docs_touched"], "outside:", r["outside"][:3], "md:", r["md_edits"])

if __name__ == "__main__":
    main()
