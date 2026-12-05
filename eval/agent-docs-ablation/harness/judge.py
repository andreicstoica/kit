#!/usr/bin/env python3
"""Blinded judge: one fx ask call per diff, run in an empty directory."""
import json
import random
import re
import subprocess
import tempfile
from concurrent.futures import ThreadPoolExecutor

from experiment import PROMPTS, RESULTS, load_mapping

MAX_DIFF_BYTES = 120_000
RUBRIC = """You grade one code change to a Go CLI named kit. You see only the task and the diff.
Score two criteria, each 0 or 1:
- correct: by reading the diff, the change does what the task asks, including the edge cases the task names, with no obvious bug.
- craft: the change stays in scope, fits where it belongs, reuses existing helpers instead of duplicating logic, and adds a focused test.
Reply with one line of JSON and nothing else: {"correct": 0 or 1, "craft": 0 or 1, "reason": "<one sentence>"}

TASK:
"""


def parse_verdict(stdout):
    for candidate in reversed(re.findall(r'\{[^{}]*"correct"[^{}]*\}', stdout)):
        try:
            verdict = json.loads(candidate)
        except json.JSONDecodeError:
            continue
        if verdict.get("correct") in (0, 1) and verdict.get("craft") in (0, 1):
            return verdict
    return None


def judge(rid, task):
    diff = (RESULTS / f"{rid}.diff").read_text()
    if len(diff) > MAX_DIFF_BYTES:
        return {"error": f"diff is {len(diff)} bytes, over the {MAX_DIFF_BYTES}-byte judge limit"}
    prompt = RUBRIC + PROMPTS[task] + "\n\nDIFF:\n" + (diff or "(empty diff)")
    # The model sometimes answers with prose; one retry recovers it.
    for _ in range(2):
        with tempfile.TemporaryDirectory() as empty:
            reply = subprocess.run(["fx", "ask", "--model", "openai/gpt-6.2-astra", "--effort", "high",
                                    "--no-save", "--no-color", prompt],
                                   cwd=empty, capture_output=True, text=True, timeout=900)
        verdict = parse_verdict(reply.stdout) if reply.returncode == 0 else None
        if verdict:
            return {**verdict, "judge": verdict["correct"] + verdict["craft"]}
    return {"error": (reply.stdout + reply.stderr)[-1000:]}


def main():
    mapping = load_mapping()
    run_ids = list(mapping)
    random.shuffle(run_ids)
    with ThreadPoolExecutor(6) as pool:
        for rid, verdict in zip(run_ids, pool.map(lambda r: judge(r, mapping[r]["task"]), run_ids)):
            (RESULTS / f"{rid}.judge.json").write_text(json.dumps(verdict))
            print(rid, verdict, flush=True)


if __name__ == "__main__":
    main()
