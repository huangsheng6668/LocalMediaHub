"""Extract the six Android workload traces after ./gradlew testDebugUnitTest --tests '*Media*StressTest'.

Run at project root with python3 tools/perf/android.py. For a baseline,
use 806a743 (production matches d4bd2f4) in a separate checkout, then repeat
with the optimized checkout. JSON includes the seven raw JVM timings after two
warmups for the directory and reader cases. Other values count performed work,
not device video decode, frame rate, or network bandwidth.
"""
from pathlib import Path
import json
import statistics
import xml.etree.ElementTree as ET

output = []
for file in sorted(Path("android/app/build/test-results/testDebugUnitTest").glob("TEST-*.performance.Media*StressTest.xml")):
    suite = ET.parse(file).getroot()
    if any(int(suite.attrib[key]) for key in ("errors", "failures", "skipped")):
        raise ValueError(f"unusable test results in {file}")
    for line in (suite.findtext("system-out") or "").splitlines():
        if "ANDROID_WORKLOAD " not in line:
            continue
        record = json.loads(line.split("ANDROID_WORKLOAD ", 1)[1])
        if "nanoseconds" in record:
            record["median_ms"] = statistics.median(record["nanoseconds"]) / 1_000_000
        output.append(record)
if sorted(r["case"] for r in output) != sorted(["browse", "reader", "images", "paging", "video", "videoStore"]):
    raise ValueError("missing or duplicate workloads, run all three Media*StressTest classes")
print(json.dumps(output, ensure_ascii=False, indent=2))
