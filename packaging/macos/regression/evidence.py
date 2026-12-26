"""Count existing checks only for the selected production revision, including scale jobs."""
import json
import os
import subprocess
import time


def api(path):
    return json.loads(subprocess.check_output(["gh", "api", f"repos/{os.environ['GITHUB_REPOSITORY']}/actions/{path}"]))


required = {
    "build-macos12.yml": {"build-macos", "checkpoint-scale", "apfs-workload", "privileged-apfs"},
    "darwin-metadata-regression.yml": {f"{kind} ({osname})" for osname in ("macos-15", "macos-26") for kind in ("metadata", "mutations")} |
                                     {f"portable ({target})" for target in ("linux", "windows", "freebsd")},
    "macos-consistency.yml": {"compare (macos-15)", "compare (macos-26)"},
    "apfs-retention.yml": {"safety (macos-15)", "safety (macos-26)"},
    "writer-boundary.yml": {"regression", "prototype"},
}
sha = os.environ["CANDIDATE"]
print(f"## Required checks for {sha}")
for _ in range(12):
    runs = api(f"runs?head_sha={sha}&per_page=100")["workflow_runs"]
    if not any(run["path"].split("/")[-1] in required and run["status"] != "completed" for run in runs):
        break
    time.sleep(30)
missing = []
for workflow, names in required.items():
    for run in runs:
        if run["head_sha"] != sha or run["path"] != ".github/workflows/" + workflow:
            continue
        if run["conclusion"] != "success":
            print(f"- [{workflow}]({run['html_url']}) {run['conclusion'] or run['status']}")
            continue
        jobs = api(f"runs/{run['id']}/jobs?per_page=100")["jobs"]
        passed = {job["name"] for job in jobs if job["conclusion"] == "success" and job["head_sha"] == sha}
        if names <= passed:
            print(f"- [{workflow}]({run['html_url']}) passed all {len(names)} required jobs")
            break
    else:
        missing.append(workflow)
if missing:
    raise SystemExit("Missing checks at the selected revision: " + ", ".join(missing))
