"""Print per-worker timing and I/O from reduced hosted APFS stream logs."""
import csv
import json
import re
import sys
from pathlib import Path


def rows(job, result):
    for w in result["workers"]:
        label, action = w["scenario"], w["action"]
        phases = {"audit": ("replay", "forced-range-census"),
                  "index": ("index", "lookup-A", "lookup-B")}.get(action, (action,))
        data = [result["metrics"][label + "-" + phase] for phase in phases]
        payload = next((s for s in result["evidence"] if s.startswith("PAYLOAD " + label + " ")), None)
        used = [int(v) for v in re.findall(r"'used': (\d+)", w["space"])]
        observed = [pair for v in data for pair in v["driver_rw"].values()]
        def driver(direction):
            if all(v["driver_rw"] for v in data) and all(observed):
                return sum(pair[direction] for pair in observed)
        def process(direction):
            if all(v["process_rw"] for v in data):
                return sum(v["process_rw"][direction] for v in data)
        yield (job, label, action, w["seconds"], sum(v["wall_ns"] for v in data),
               round(sum(v["user_s"] + v["sys_s"] for v in data), 6),
               max(v["maxrss"] for v in data), process(0), process(1), driver(0), driver(1),
               used[1]-used[0] if len(used) == 2 else None,
               payload.split()[3] if payload and action == "index" else None,
               re.search(r"9: (\d+)", payload)[1] if payload and action == "index" else None)


if __name__ == "__main__":
    table = csv.writer(sys.stdout, delimiter="\t", lineterminator="\n")
    table.writerow("job scenario action worker_s phases_ns cpu_s peak_rss_B task_read_B task_write_B "
                   "drivers_read_B drivers_write_B source_used_delta_B stream_B write_payload_B".split())
    for path in sorted(Path(__file__).with_name("source-results").glob("*.json")):
        table.writerows(rows(path.stem, json.loads(path.read_text())))
