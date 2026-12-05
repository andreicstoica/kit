#!/usr/bin/env python3
"""Docs ablation harness. Usage: run.py prepare|agents|grade|pilot ..."""
import json, os, random, secrets, shutil, subprocess, sys, tempfile
from concurrent.futures import ThreadPoolExecutor

REPO = "/Users/acs/code/kit"
BASE = "e1719fc"
S = "/private/tmp/claude-501/s/324924494731/scratchpad/abl"
RUNS, TX, OUT = f"{S}/runs", f"{S}/transcripts", f"{S}/results"
MAP = f"{S}/mapping.json"
PROBES = {"T1": (f"{S}/probes/task1/zz_probe_doctor_rex_test.go", "internal/liftoff"),
          "T2": (f"{S}/probes/task2/zz_probe_links_json_test.go", "cmd")}
DOCS = {"A": [], "B": ["docs/reference.md"], "C": ["docs"]}
SUFFIX = " Work only inside the current directory. Do not commit."
PROMPTS = {
 "T1": "Rex once changed its `session.view` output without notice, and `kit open` broke because no tab was marked active. The live tests that would catch this only run by hand. Add a `kit doctor` check with ID `rex` that reads one Rex snapshot and warns when any session that has tabs reports zero active tabs or more than one, naming the session in the detail. If Rex state cannot be read, warn. If Rex is not installed, skip the check, but warn when Rex is the configured workspace backend. Add a unit test and run the relevant tests before you finish.",
 "T2": "Add a `--json` flag to `kit links`. With `--json`, write exactly one JSON object to stdout and nothing else: `{\"name\": string, \"slot\": int, \"services\": [{\"service\": string, \"url\": string, \"port\": int, \"running\": bool}]}`. List the same services, in the same order, with the same URLs as the table. If the worktree has no port slot, return an error and write nothing to stdout. Output without `--json` stays the same. Add a unit test and run the relevant tests before you finish.",
}
TOOLS = ["Read", "Edit", "Write", "Grep", "Glob", "Bash(go test:*)", "Bash(go build:*)",
         "Bash(go vet:*)", "Bash(gofmt:*)", "Bash(git diff:*)", "Bash(git status:*)",
         "Bash(ls:*)", "Bash(cat:*)", "Bash(grep:*)", "Bash(rg:*)", "Bash(find:*)",
         "Bash(head:*)", "Bash(tail:*)", "Bash(wc:*)", "Bash(sed -n:*)"]

def sh(cmd, cwd=None, **kw):
    return subprocess.run(cmd, cwd=cwd, shell=isinstance(cmd, str), capture_output=True, text=True, **kw)

def load():
    return json.load(open(MAP)) if os.path.exists(MAP) else {}

def prepare_one(task, cond, rep):
    rid = secrets.token_hex(8)
    d = f"{RUNS}/{rid}"
    os.makedirs(d)
    sh(f"git -C {REPO} archive {BASE} | tar -x -C {d}")
    shutil.rmtree(f"{d}/eval"); os.remove(f"{d}/cmd/docs_test.go")
    if task == "T1":
        r = sh(f"git apply {S}/revert-afcd2bf.patch", cwd=d)
        assert r.returncode == 0, r.stderr
    for p in DOCS[cond]:
        t = f"{d}/{p}"
        shutil.rmtree(t) if os.path.isdir(t) else os.remove(t)
    env = dict(os.environ, GIT_AUTHOR_NAME="base", GIT_AUTHOR_EMAIL="base@example.invalid",
               GIT_COMMITTER_NAME="base", GIT_COMMITTER_EMAIL="base@example.invalid")
    for c in ["git init -q -b work", "git add -A", "git commit -qm base"]:
        r = sh(c, cwd=d, env=env); assert r.returncode == 0, r.stderr
    return rid, {"task": task, "cond": cond, "rep": rep}

def agent_env(rid):
    env = {k: v for k, v in os.environ.items() if not k.startswith("REX_") and k != "CLAUDECODE"}
    tmp = tempfile.mkdtemp(prefix="kitenv-")
    env.update(KIT_STATE_DIR=f"{tmp}/state", KIT_RUN_DIR=f"{tmp}/run", KIT_ROOT=f"{tmp}/root")
    return env

def run_agent(rid, prompt):
    os.makedirs(TX, exist_ok=True)
    cmd = ["claude", "-p", prompt, "--model", "claude-sonnet-5-5", "--setting-sources", "project",
           "--strict-mcp-config", "--disable-slash-commands", "--permission-mode", "acceptEdits",
           "--output-format", "stream-json", "--verbose", "--no-session-persistence",
           "--allowedTools", *TOOLS]
    with open(f"{TX}/{rid}.jsonl", "w") as f:
        try:
            p = subprocess.run(cmd, cwd=f"{RUNS}/{rid}", env=agent_env(rid), stdout=f,
                               stderr=subprocess.STDOUT, timeout=1800, stdin=subprocess.DEVNULL)
            return p.returncode
        except subprocess.TimeoutExpired:
            return "timeout"

def grade_one(rid, meta):
    d = f"{RUNS}/{rid}"
    probe, pkg = PROBES[meta["task"]]
    sh("git add -A -N", cwd=d)
    diff_all = sh("git diff --no-color", cwd=d).stdout
    diff_code = sh("git diff --no-color -- . ':(exclude)*.md'", cwd=d).stdout
    md_files = sh("git diff --name-only -- '*.md'", cwd=d).stdout.split()
    hyg = int(sh("gofmt -l .", cwd=d).stdout.strip() == "" and sh("go vet ./...", cwd=d).returncode == 0)
    suite = int(sh(f"go test -count=1 ./{pkg}", cwd=d, timeout=900).returncode == 0)
    dst = f"{d}/{pkg}/{os.path.basename(probe)}"
    shutil.copy(probe, dst)
    r = sh(f"go test -count=1 -json -run '^TestProbe' ./{pkg}", cwd=d, timeout=900)
    os.remove(dst)
    passed = set(); seen = set()
    for line in r.stdout.splitlines():
        try: e = json.loads(line)
        except ValueError: continue
        t = e.get("Test", "")
        if t.startswith("TestProbe") and "/" not in t and e.get("Action") in ("pass", "fail"):
            seen.add(t); passed.add(t) if e["Action"] == "pass" else None
    os.makedirs(OUT, exist_ok=True)
    open(f"{OUT}/{rid}.diff", "w").write(diff_code)
    res = {"probes_passed": len(passed), "probes_seen": len(seen), "probe_score": 6 * len(passed) / 5,
           "hygiene": hyg, "suite": suite, "md_edits": md_files, "diff_bytes": len(diff_code),
           "build_output": "" if seen else r.stdout[-1500:]}
    json.dump(res, open(f"{OUT}/{rid}.json", "w"), indent=1)
    return res

def main():
    mode = sys.argv[1]
    if mode == "prepare":
        assert not os.path.exists(MAP), "mapping exists"
        cells = [(t, c, r) for t in ("T1", "T2") for c in ("A", "B", "C") for r in (1, 2, 3)]
        random.shuffle(cells)
        m = dict(prepare_one(*cell) for cell in cells)
        json.dump(m, open(MAP, "w"), indent=1)
        print(len(m), "prepared")
    elif mode == "agents":
        m = load()
        todo = [rid for rid in m if not os.path.exists(f"{TX}/{rid}.done")]
        def go(rid):
            rc = run_agent(rid, PROMPTS[m[rid]["task"]] + SUFFIX)
            open(f"{TX}/{rid}.done", "w").write(str(rc)); print(rid, rc, flush=True)
        with ThreadPoolExecutor(int(sys.argv[2]) if len(sys.argv) > 2 else 6) as ex:
            list(ex.map(go, todo))
    elif mode == "grade":
        m = load()
        with ThreadPoolExecutor(4) as ex:
            for rid, res in zip(m, ex.map(lambda r: grade_one(r, m[r]), m)):
                print(rid, m[rid], res["probes_passed"], res["hygiene"], res["suite"], flush=True)
    elif mode == "pilot":
        rid, meta = prepare_one("T2", "A", 0)
        print("pilot", rid)
        print("rc", run_agent(rid, PROMPTS["T2"] + SUFFIX))
        print(json.dumps(grade_one(rid, meta)))

if __name__ == "__main__":
    main()
