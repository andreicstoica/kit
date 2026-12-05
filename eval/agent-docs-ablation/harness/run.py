#!/usr/bin/env python3
"""Usage: ABLATION_DIR=... run.py prepare BASE | agents [PARALLEL] | grade"""
import json
import os
import random
import secrets
import shutil
import subprocess
import sys
import tempfile
from concurrent.futures import ThreadPoolExecutor

from experiment import (CONDITIONS, DOCS_REMOVED, FIXTURES, MAPPING, PROBE_COUNT, PROBES,
                        PROMPT_SUFFIX, PROMPTS, REPLICATES, REPO, RESULTS, RUNS, TASKS,
                        TRANSCRIPTS, load_mapping)

TOOLS = ["Read", "Edit", "Write", "Grep", "Glob", "Bash(go test:*)", "Bash(go build:*)",
         "Bash(go vet:*)", "Bash(gofmt:*)", "Bash(git diff:*)", "Bash(git status:*)",
         "Bash(ls:*)", "Bash(cat:*)", "Bash(grep:*)", "Bash(rg:*)", "Bash(find:*)",
         "Bash(head:*)", "Bash(tail:*)", "Bash(wc:*)", "Bash(sed -n:*)"]
BASE_IDENTITY = {"GIT_AUTHOR_NAME": "base", "GIT_AUTHOR_EMAIL": "base@example.invalid",
                 "GIT_COMMITTER_NAME": "base", "GIT_COMMITTER_EMAIL": "base@example.invalid"}


def run(argv, cwd, **kw):
    return subprocess.run(argv, cwd=cwd, capture_output=True, text=True, **kw)


def prepare_one(base, task, cond, rep):
    rid = secrets.token_hex(8)
    tree = RUNS / rid
    tree.mkdir(parents=True)
    archive = subprocess.Popen(["git", "archive", base], cwd=REPO, stdout=subprocess.PIPE)
    subprocess.run(["tar", "-x", "-C", tree], stdin=archive.stdout, check=True)
    if archive.wait():
        raise SystemExit(f"git archive {base} failed")
    shutil.rmtree(tree / "eval")
    (tree / "cmd/docs_test.go").unlink()
    if task == "T1":
        run(["git", "apply", FIXTURES / "revert-afcd2bf.patch"], tree, check=True)
    for path in DOCS_REMOVED[cond]:
        target = tree / path
        shutil.rmtree(target) if target.is_dir() else target.unlink()
    env = dict(os.environ, **BASE_IDENTITY)
    for argv in (["git", "init", "-q", "-b", "work"], ["git", "add", "-A"], ["git", "commit", "-qm", "base"]):
        run(argv, tree, env=env, check=True)
    return rid, {"task": task, "cond": cond, "rep": rep}


def run_agent(rid, task):
    TRANSCRIPTS.mkdir(parents=True, exist_ok=True)
    argv = ["claude", "-p", PROMPTS[task] + PROMPT_SUFFIX, "--model", "claude-sonnet-5-5",
            "--setting-sources", "project", "--strict-mcp-config", "--disable-slash-commands",
            "--permission-mode", "acceptEdits", "--output-format", "stream-json", "--verbose",
            "--no-session-persistence", "--allowedTools", *TOOLS]
    env = {k: v for k, v in os.environ.items() if not k.startswith("REX_") and k != "CLAUDECODE"}
    with tempfile.TemporaryDirectory(prefix="kitenv-") as kit_home, \
            open(TRANSCRIPTS / f"{rid}.jsonl", "w") as out, open(TRANSCRIPTS / f"{rid}.stderr", "w") as err:
        env.update(KIT_STATE_DIR=f"{kit_home}/state", KIT_RUN_DIR=f"{kit_home}/run", KIT_ROOT=f"{kit_home}/root")
        try:
            return subprocess.run(argv, cwd=RUNS / rid, env=env, stdout=out, stderr=err,
                                  stdin=subprocess.DEVNULL, timeout=1800).returncode
        except subprocess.TimeoutExpired:
            return "timeout"


def grade_one(rid, task):
    tree = RUNS / rid
    probe, pkg = PROBES[task]
    run(["git", "add", "-A", "-N"], tree, check=True)
    code_diff = run(["git", "diff", "--no-color", "HEAD", "--", ".", ":(exclude)*.md"], tree).stdout
    md_edits = run(["git", "diff", "--name-only", "HEAD", "--", "*.md"], tree).stdout.split()
    hygiene = int(run(["gofmt", "-l", "."], tree).stdout.strip() == "" and run(["go", "vet", "./..."], tree).returncode == 0)
    suite = int(run(["go", "test", "-count=1", f"./{pkg}"], tree, timeout=900).returncode == 0)
    installed = tree / pkg / probe.name.removesuffix(".txt")
    shutil.copy(probe, installed)
    try:
        probe_run = run(["go", "test", "-count=1", "-json", "-run", "^TestProbe", f"./{pkg}"], tree, timeout=900)
    finally:
        installed.unlink()
    outcomes = {}
    for line in probe_run.stdout.splitlines():
        if not line.startswith("{"):
            continue
        event = json.loads(line)
        test = event.get("Test", "")
        if test.startswith("TestProbe") and "/" not in test and event.get("Action") in ("pass", "fail"):
            outcomes[test] = event["Action"]
    if outcomes and len(outcomes) != PROBE_COUNT:
        raise SystemExit(f"{rid}: expected {PROBE_COUNT} probes, saw {sorted(outcomes)}")
    passed = sum(a == "pass" for a in outcomes.values())
    RESULTS.mkdir(parents=True, exist_ok=True)
    (RESULTS / f"{rid}.diff").write_text(code_diff)
    grade = {"probes_passed": passed, "probe_score": 6 * passed / PROBE_COUNT, "hygiene": hygiene,
             "suite": suite, "md_edits": md_edits, "diff_bytes": len(code_diff),
             "build_output": "" if outcomes else probe_run.stdout[-1500:]}
    (RESULTS / f"{rid}.json").write_text(json.dumps(grade, indent=1))
    return grade


def main():
    mode = sys.argv[1]
    if mode == "prepare":
        cells = [(t, c, r) for t in TASKS for c in CONDITIONS for r in REPLICATES]
        random.shuffle(cells)
        RUNS.mkdir(parents=True, exist_ok=True)
        mapping = dict(prepare_one(sys.argv[2], *cell) for cell in cells)
        with open(MAPPING, "x") as f:
            json.dump(mapping, f, indent=1)
    elif mode == "agents":
        mapping = load_mapping()
        todo = [rid for rid in mapping if not (TRANSCRIPTS / f"{rid}.exit").exists()]

        def agent(rid):
            status = run_agent(rid, mapping[rid]["task"])
            (TRANSCRIPTS / f"{rid}.exit").write_text(str(status))
            print(rid, status, flush=True)

        with ThreadPoolExecutor(int(sys.argv[2]) if len(sys.argv) > 2 else 6) as pool:
            list(pool.map(agent, todo))
    elif mode == "grade":
        mapping = load_mapping()
        failed = {rid: (TRANSCRIPTS / f"{rid}.exit").read_text() for rid in mapping
                  if (TRANSCRIPTS / f"{rid}.exit").read_text() != "0"}
        if failed:
            print("agent runs that did not exit 0:", failed, flush=True)
        with ThreadPoolExecutor(4) as pool:
            for rid, grade in zip(mapping, pool.map(lambda r: grade_one(r, mapping[r]["task"]), mapping)):
                print(rid, mapping[rid], grade["probes_passed"], grade["hygiene"], grade["suite"], flush=True)
    else:
        raise SystemExit(__doc__)


if __name__ == "__main__":
    main()
