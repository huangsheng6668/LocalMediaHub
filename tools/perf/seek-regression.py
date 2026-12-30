"""Summarize successful seek regressions from Android JVM test results.

Run after testDebugUnitTest. Optional --before points at a second JUnit XML
directory built from 1.6.10 with the same tests and LMH_SEEK_BASELINE=1.
"""
import argparse
import json
from pathlib import Path
import runpy
from statistics import median
import xml.etree.ElementTree as ET


extract = runpy.run_path(str(Path(__file__).with_name("android-seek.py")))["extract"]
DEFAULT = Path(__file__).resolve().parents[2] / "android/app/build/test-results/testDebugUnitTest"


def require(test, message):
    if not test:
        raise ValueError(message)


def snapshot(path, baseline):
    def replay(name):
        return list(extract(path, "SeekReplayTest", "seek-" + name))

    history, = replay("history")
    churn, = replay("churn")
    windows = sorted(replay("window"), key=lambda r: r["bytesPerMs"])
    profiles = [(300, 250), (180, 500), (50, 1250)]
    require([(w["delayMs"], w["bytesPerMs"]) for w in windows] == profiles, "missing or duplicate link")
    for row in [history, *windows]:
        require(len(row["stepNetworkBytes"]) == 9, "missing step")
    require(history["verifiedBytes"] == 473_780_103 and
            history["networkBytes"] + history["replayBytes"] == history["verifiedBytes"], "bad total")
    for row in windows:
        require(len(row["stepCovered"]) == 9 and sum(row["stepCovered"]) == row["covered"] and
                sum(row["stepNetworkBytes"]) == row["networkBytes"] and row["emptyRequests"] == 0,
                "inconsistent virtual window")

    http = {}
    link = set()
    for name, steps in (("outage", 10), ("overlap", 3)):
        rows = list(extract(path, "SeekWeakNetworkTest", "seek-" + name))
        require(1 <= len(rows) <= 6 and [r["round"] for r in rows] == list(range(1, len(rows) + 1)),
                "missing or duplicate HTTP round")
        for row in rows:
            require(row["baseline"] is baseline, "wrong baseline flag")
            link.add((row["fixture"], row["headerMs"], row["blockBytes"], row["blockMs"], len(rows)))
            require(len(row["readUs"]) == len(row["stepNetworkBytes"]) == steps and
                    len(row["ranges"]) == len(row["conditional"]) == row["requests"] and
                    sum(row["stepNetworkBytes"]) == row["networkBytes"] and
                    row["networkBytes"] + row["replayBytes"] == row["verifiedBytes"], "bad HTTP sample")
        fixed = ("requests", "networkBytes", "replayBytes", "verifiedBytes", "stepNetworkBytes",
                 "ranges", "conditional", "delaysMs")
        require(all(all(r[k] == rows[0][k] for k in fixed) for r in rows), "unstable HTTP work")
        elapsed = [r["elapsedUs"] for r in rows]
        last = [r["readUs"][-1] for r in rows]
        http[name] = {**{k: rows[0][k] for k in fixed}, "elapsedUs": elapsed,
                      "medianElapsedUs": median(elapsed), "lastReadUs": last, "medianLastUs": median(last)}
    settings, = link
    profile = dict(zip(("fixture", "headerMs", "blockBytes", "blockMs", "rounds"), settings))
    return dict(history=history, churn=churn, windows=windows, http=profile, **http)


def compare(before, after):
    require(before["http"] == after["http"], "different HTTP pacing or rounds")
    for name in ("history", "outage", "overlap"):
        require(before[name]["verifiedBytes"] == after[name]["verifiedBytes"], "different byte demand")
    for old, new in zip(before["windows"], after["windows"]):
        require(new["covered"] >= old["covered"] and new["shortAtEnd"] <= old["shortAtEnd"],
                "coverage regressed")
    for name in ("history", "churn", "outage", "overlap", "windows"):
        left = before[name] if name == "windows" else [before[name]]
        right = after[name] if name == "windows" else [after[name]]
        for old, new in zip(left, right):
            for field in ("requests", "networkBytes", "headers", "blocks"):
                if field in old:
                    require(new[field] <= old[field], f"{name} {field} regressed")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--results", type=Path, default=DEFAULT)
    parser.add_argument("--before", type=Path)
    args = parser.parse_args()
    try:
        output = {}
        if args.before:
            output["before"] = snapshot(args.before, True)
        output["after"] = snapshot(args.results, False)
        if args.before:
            compare(output["before"], output["after"])
        print(json.dumps(output, indent=2))
    except (ValueError, TypeError, KeyError, OSError, ET.ParseError) as error:
        parser.error(str(error))


if __name__ == "__main__":
    main()
