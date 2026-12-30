"""Summarize the paired runs written by server.sh. Keep samples for review."""
from collections import defaultdict
from pathlib import Path
from statistics import median
import json
import sys


def summarize(directory, version):
    results = {}
    for task, expected, cases in (("scan", 5, 5), ("cold", 8, 1), ("hls", 5, 3)):
        records = defaultdict(lambda: defaultdict(list))
        source = directory / f"{version}-{task}.txt"
        for line in source.read_text().splitlines():
            if not line.startswith("Benchmark"):
                continue
            name, _, *metrics = line.split()
            for value, key in zip(metrics[::2], metrics[1::2], strict=True):
                records[name][key].append(float(value))
        if len(records) != cases:
            raise ValueError(f"Incomplete benchmark in {source}, check FFmpeg and libx264")
        for name, metrics in records.items():
            if not metrics or any(len(samples) != expected for samples in metrics.values()):
                raise ValueError(f"Incomplete samples for {name} in {source}")
            results[f"{task}/{name}"] = {
                "median": {key: median(samples) for key, samples in metrics.items()},
                "samples": metrics,
            }
    return results


if __name__ == "__main__":
    root = Path(sys.argv[1])
    print(json.dumps({version: summarize(root, version) for version in ("before", "after")}, indent=2))
