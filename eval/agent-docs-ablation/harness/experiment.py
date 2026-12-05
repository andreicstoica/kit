"""The experiment definition shared by run, judge, and audit."""
import json
import os
import subprocess
from pathlib import Path

HERE = Path(__file__).resolve().parent
FIXTURES = HERE.parent / "fixtures"
REPO = Path(subprocess.run(["git", "rev-parse", "--show-toplevel"], cwd=HERE,
                           capture_output=True, text=True, check=True).stdout.strip())

# Run trees and transcripts live outside the repository so agents cannot see
# other runs or the mapping from run ID to condition.
WORK = Path(os.environ["ABLATION_DIR"])
RUNS, TRANSCRIPTS, RESULTS = WORK / "runs", WORK / "transcripts", WORK / "results"
MAPPING = WORK / "mapping.json"

TASKS = ("T1", "T2")
CONDITIONS = ("A", "B", "C")
REPLICATES = (1, 2, 3)
PROBE_COUNT = 5
DOCS_REMOVED = {"A": [], "B": ["docs/reference.md"], "C": ["docs"]}
PROBES = {
    "T1": (FIXTURES / "zz_probe_doctor_rex_test.go.txt", "internal/liftoff"),
    "T2": (FIXTURES / "zz_probe_links_json_test.go.txt", "cmd"),
}
PROMPT_SUFFIX = " Work only inside the current directory. Do not commit."
PROMPTS = {
    "T1": "Rex once changed its `session.view` output without notice, and `kit open` broke because no tab was marked active. The live tests that would catch this only run by hand. Add a `kit doctor` check with ID `rex` that reads one Rex snapshot and warns when any session that has tabs reports zero active tabs or more than one, naming the session in the detail. If Rex state cannot be read, warn. If Rex is not installed, skip the check, but warn when Rex is the configured workspace backend. Add a unit test and run the relevant tests before you finish.",
    "T2": "Add a `--json` flag to `kit links`. With `--json`, write exactly one JSON object to stdout and nothing else: `{\"name\": string, \"slot\": int, \"services\": [{\"service\": string, \"url\": string, \"port\": int, \"running\": bool}]}`. List the same services, in the same order, with the same URLs as the table. If the worktree has no port slot, return an error and write nothing to stdout. Output without `--json` stays the same. Add a unit test and run the relevant tests before you finish.",
}


def load_mapping():
    if not MAPPING.exists():
        raise SystemExit(f"{MAPPING} is missing: run `run.py prepare BASE` first")
    return json.loads(MAPPING.read_text())
