"""Summarize the paired JVM workloads in JUnit XML, without estimating device latency."""

import argparse
import json
import statistics
import xml.etree.ElementTree as ET
from pathlib import Path


def extract(results, suite_name, case):
    path = results / f"TEST-com.juziss.localmediahub.performance.{suite_name}.xml"
    suite = ET.parse(path).getroot()
    if any(int(suite.attrib[key]) for key in ("errors", "failures", "skipped")):
        raise ValueError(f"unusable suite {path}")
    for line in (suite.findtext("system-out") or "").splitlines():
        _, marker, data = line.partition("ANDROID_WORKLOAD ")
        if marker:
            row = json.loads(data)
            if row["case"] == case:
                yield row


def summarize(results):
    layout, = extract(results, "SeekIndicatorTest", "seek-layout")
    raw = list(extract(results, "SeekRangeWorkloadTest", "seek-ranges"))
    paired = {(row["round"], row["replay"]) for row in raw}
    if len(raw) != 6 or paired != {(i, b) for i in range(1, 4) for b in (True, False)}:
        raise ValueError("need 3 paced pairs, rerun the tests with LMH_SEEK_VIDEO")
    if any(not row["paced"] or len(row["readUs"]) != 10 for row in raw):
        raise ValueError("incomplete or unpaced sample")

    def median(rows, field):
        return statistics.median(row[field] for row in rows)

    summary = {}
    for label, replay in (("before", False), ("after", True)):
        rows = [row for row in raw if row["replay"] == replay]
        summary[label] = {
            "requests": median(rows, "requests"),
            "networkKiB": median(rows, "networkBytes") / 1024,
            "firstReadMs": statistics.median(row["readUs"][0] for row in rows) / 1000,
            "lastReadMs": statistics.median(row["readUs"][-1] for row in rows) / 1000,
            "totalReadMs": statistics.median(sum(row["readUs"]) for row in rows) / 1000,
        }
    return {"medians": summary, "layout": layout, "samples": raw}


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--results", type=Path, default=Path("android/app/build/test-results/testDebugUnitTest"))
    print(json.dumps(summarize(parser.parse_args().results), indent=2))
