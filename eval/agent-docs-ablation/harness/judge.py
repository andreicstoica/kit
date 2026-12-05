#!/usr/bin/env python3
"""Blinded judge: one fx ask call per diff, in an empty directory."""
import json, os, random, re, subprocess, sys, tempfile
from concurrent.futures import ThreadPoolExecutor

sys.path.insert(0, os.path.dirname(__file__))
from run import MAP, OUT, PROMPTS

RUBRIC = """You grade one code change to a Go CLI named kit. You see only the task and the diff.
Score two criteria, each 0 or 1:
- correct: by reading the diff, the change does what the task asks, including the edge cases the task names, with no obvious bug.
- craft: the change stays in scope, fits where it belongs, reuses existing helpers instead of duplicating logic, and adds a focused test.
Reply with one line of JSON and nothing else: {"correct": 0 or 1, "craft": 0 or 1, "reason": "<one sentence>"}

TASK:
"""

def judge(rid, task):
    diff = open(f"{OUT}/{rid}.diff").read() or "(empty diff)"
    prompt = RUBRIC + PROMPTS[task] + "\n\nDIFF:\n" + diff[:120000]
    with tempfile.TemporaryDirectory() as d:
        pf = f"{d}/p.txt"
        open(pf, "w").write(prompt)
        for _ in range(2):
            r = subprocess.run(["fx", "ask", "--model", "openai/gpt-6.2-astra", "--effort", "high",
                                "--no-save", "--no-color", open(pf).read()],
                               cwd=d, capture_output=True, text=True, timeout=900)
            m = re.findall(r'\{[^{}]*"correct"[^{}]*\}', r.stdout)
            if m:
                v = json.loads(m[-1])
                v["judge"] = int(v["correct"]) + int(v["craft"])
                return v
    return {"error": r.stdout[-500:] + r.stderr[-500:]}

def main():
    m = json.load(open(MAP))
    ids = list(m); random.shuffle(ids)
    with ThreadPoolExecutor(6) as ex:
        for rid, v in zip(ids, ex.map(lambda r: judge(r, m[r]["task"]), ids)):
            json.dump(v, open(f"{OUT}/{rid}.judge.json", "w"))
            print(rid, v, flush=True)

if __name__ == "__main__":
    main()
