"""Extract Android transport and layout probes from Gradle XML.

Use 1859a65 for the unchanged transport baseline. Run in android/ with
./gradlew :app:testDebugUnitTest --rerun --tests '*PlaybackLinkTest' --tests '*GalleryRenderTest'
then invoke this script. Before a filtered run, --archive can retain the
entire previous XML suite. Run once per sample and keep separate JSON files.
Times include deliberate fault delays and body reads, excluding decoder work.
"""
import argparse
import json
from pathlib import Path
import xml.etree.ElementTree as ET
from zipfile import ZipFile, ZIP_DEFLATED

CASES = {
    "gallery-render", "link-HEALTHY", "link-SILENT", "link-BUSY", "link-TRUNCATED",
    "link-SHORT_OUTAGE", "link-LONG_OUTAGE",
}
SUITES = ("GalleryRenderTest", "PlaybackLinkTest")


def extract(results):
    records = []
    for name in SUITES:
        path = results / f"TEST-com.juziss.localmediahub.performance.{name}.xml"
        suite = ET.parse(path).getroot()
        if any(int(suite.attrib[key]) for key in ("errors", "failures", "skipped")):
            raise ValueError(f"unusable test results in {path}")
        for line in (suite.findtext("system-out") or "").splitlines():
            _, marker, payload = line.partition("ANDROID_WORKLOAD ")
            if marker:
                records.append(json.loads(payload))
    if len(records) != len(CASES) or {row["case"] for row in records} != CASES:
        raise ValueError("missing or duplicate workloads, run both test classes")
    return records


def main():
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("--results", type=Path, default=Path("android/app/build/test-results/testDebugUnitTest"))
    parser.add_argument("--archive", type=Path, help="save all JUnit XML in a new ZIP file")
    parser.add_argument("--out", type=Path, help="save JSON in a new file instead of printing")
    args = parser.parse_args()
    data = json.dumps(extract(args.results), ensure_ascii=False, indent=2)
    if args.archive:
        with ZipFile(args.archive, mode="x", compression=ZIP_DEFLATED) as archive:
            for xml in sorted(args.results.glob("TEST-*.xml")):
                archive.write(xml, arcname=xml.name)
    if args.out:
        with args.out.open("x", encoding="utf-8") as target:
            print(data, file=target)
    else:
        print(data)


if __name__ == "__main__":
    main()
