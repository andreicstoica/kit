#!/usr/bin/env python3
"""Leak audit and scorecard from transcripts, grades, and verdicts."""
import json
import os
import re
import statistics

from experiment import CONDITIONS, RESULTS, RUNS, TASKS, TRANSCRIPTS, load_mapping

TESTED_DOC_RE = re.compile(r"docs/(?:reference|rex|rex-migration)\.md")
ABSOLUTE_PATH_RE = re.compile(r'(/(?:Users|private|tmp|var)/[^\s"\'\\]+)')


def read_transcript(rid):
    """Return tool calls, tool-result texts, and the final result event."""
    calls, results, final = [], [], {}
    lines = (TRANSCRIPTS / f"{rid}.jsonl").read_text().splitlines()
    for number, line in enumerate(lines, 1):
        try:
            event = json.loads(line)
        except json.JSONDecodeError as err:
            raise SystemExit(f"{rid}.jsonl:{number} is not JSON: {err}")
        if event.get("type") == "result":
            final = event
        # Some events carry a plain-text message; only structured ones hold tool blocks.
        message = event.get("message")
        content = message.get("content") if isinstance(message, dict) else None
        if not isinstance(content, list):
            continue
        for block in content:
            if not isinstance(block, dict):
                continue
            if block.get("type") == "tool_use":
                calls.append((block["name"], block.get("input", {})))
            elif block.get("type") == "tool_result":
                results.append(json.dumps(block.get("content")))
    if not final:
        raise SystemExit(f"{rid}.jsonl has no result event")
    return calls, results, final


def audit(rid):
    calls, results, final = read_transcript(rid)
    root = os.path.realpath(RUNS / rid)
    opened = sum(name == "Read" and bool(TESTED_DOC_RE.search(inp.get("file_path", ""))) for name, inp in calls)
    surfaced = sum(len(TESTED_DOC_RE.findall(text)) for text in results)
    outside = sorted({p for _, inp in calls for p in ABSOLUTE_PATH_RE.findall(json.dumps(inp))
                      if os.path.commonpath([root, os.path.realpath(p)]) != root})
    return {"docs_opened": opened, "doc_paths_in_results": surfaced, "outside": outside,
            "turns": final.get("num_turns"), "cost": final.get("total_cost_usd")}


def main():
    mapping = load_mapping()
    rows = []
    for rid, cell in mapping.items():
        grade = json.loads((RESULTS / f"{rid}.json").read_text())
        verdict = json.loads((RESULTS / f"{rid}.judge.json").read_text())
        if "error" in verdict:
            raise SystemExit(f"{rid} has no judge verdict: {verdict['error']}")
        total = grade["probe_score"] + grade["hygiene"] + grade["suite"] + verdict["judge"]
        rows.append({**cell, "rid": rid, "total": round(total, 2), **grade, "judge": verdict["judge"],
                     "judge_reason": verdict["reason"], **audit(rid)})
    (RESULTS / "scorecard.json").write_text(json.dumps(rows, indent=1))
    medians = {}
    for task in TASKS:
        for cond in CONDITIONS:
            scores = sorted(r["total"] for r in rows if r["task"] == task and r["cond"] == cond)
            medians[task, cond] = statistics.median(scores)
            print(task, cond, "scores", scores, "median", medians[task, cond])
    print("condition score", {c: statistics.mean(medians[t, c] for t in TASKS) for c in CONDITIONS})
    for r in sorted(rows, key=lambda r: (r["task"], r["cond"], r["rep"])):
        print(r["task"], r["cond"], r["rep"], r["total"],
              f"p{r['probes_passed']} h{r['hygiene']} s{r['suite']} j{r['judge']}",
              f"opened={r['docs_opened']} surfaced={r['doc_paths_in_results']}",
              f"outside={r['outside'][:3]} md={r['md_edits']} cost={r['cost']}")


if __name__ == "__main__":
    main()
