"""Compare two Android JVM cold-seek runs. No device connection or full logs required."""
import argparse
import csv
import json
from math import ceil
from pathlib import Path
from statistics import median
import xml.etree.ElementTree as ET


ROOT = Path(__file__).resolve().parents[2]
INPUTS = ROOT / "android/app/src/test/resources/seek"


def check(ok, message):
    if not ok:
        raise ValueError(message)


def observations(name):
    with (INPUTS / (name + ".csv")).open(encoding="ascii") as f:
        return {(int(r["run"]), int(r["step"])): r for r in csv.DictReader(f)}


def samples(folder, suite, case=None):
    path, = folder.glob(f"TEST-com.juziss.localmediahub.*.{suite}.xml")
    data = ET.parse(path).getroot()
    check(all(int(data.get(k)) == 0 for k in ("errors", "failures", "skipped")), f"failed suite {suite}")
    records = [json.loads(line.partition("ANDROID_WORKLOAD ")[2])
               for line in data.findtext("system-out", "").splitlines() if "ANDROID_WORKLOAD " in line]
    check(records and (case is None or all(row["case"] == case for row in records)), f"incomplete {suite}")
    return records


def cold(folder, old):
    rows = samples(folder, "SeekColdNetworkTest", "seek-cold")
    check([r["round"] for r in rows] == [i // 2 + 1 for i in range(len(rows))], "round sequence")
    check([r["fixedHalves"] for r in rows] == [False, True] * (len(rows) // 2), "incomplete link pair")
    head_sizes = set()
    packets = observations("startup")
    limits = [int(packets[52, step]["ready_bytes"]) for step in (1, 2, 3)]
    for r in rows:
        check(r["baseline"] is old and r["run"] == 52 and r["windowMs"] == 899, "mismatched inputs")
        at = r["stepNetworkBytes"]
        check(len(at) == 5 and at[3] == 0 and len(r["ranges"]) == r["requests"], "invalid network reads")
        check(r["withinBytes"] + r["overrunBytes"] == at[2], "invalid window cutoff")
        check(("ready1" in r["timesUs"]) == (r["withinBytes"] >= limits[0]), "invalid first deadline")
        check(r["stepVerifiedBytes"][3:] == limits[1:] and at[4] == max(0, limits[2] - at[2]),
              "incorrect cache reuse")
        check(r["requests"] == 3 + int(not old) + int(at[4] > 0), "unexpected HTTP work")
        if not old:
            head, = (x for x in r["ranges"] if "end" in x)
            head_sizes.add(head["end"] + 1 - head["start"])
    if old:
        head = 0
    else:
        head, = head_sizes
    return rows, head


def model(head, block):
    """Fixed historical targets, no decoder or request overlap credit beyond the two lanes.

    Round down partial network blocks. Model a full 33 ms wait for the first
    body block. At release discard bytes past any hole and close both lanes.
    """
    gestures, reads, packets = map(observations, ("gestures", "reads", "startup"))
    results = []
    for run in range(19, 61):
        def field(table, step, key):
            return int(table[run, step][key])

        def up(step):
            return field(gestures, step, "up_ms")

        def opening(step):
            return field(reads, step, "open_ms") - up(step)

        limit = up(2) - up(1)
        elapsed = opening(1) + 180
        lane = max(0, (limit - elapsed) // 33) * block
        held = lane + head if lane >= head else lane
        need = field(packets, 1, "ready_bytes")
        first = elapsed + 33 * ceil(max(min(head, need), need - head) / block)
        check((first <= limit) == (held >= need), "timing disagrees with byte model")
        delta = field(packets, 3, "offset") - field(packets, 1, "offset")
        missing = max(0, field(packets, 3, "ready_bytes") - max(0, held - delta))
        third = opening(3) + (180 + 33 * ceil(missing / 16384) if missing else 0)
        next_press = field(gestures, 4, "down_ms") - up(3)
        results.append((first, first <= limit, missing == 0, third, third <= next_press))
    time1, hit1, cache3, time3, press3 = zip(*results)
    return dict(windows=len(results), firstIfUninterruptedMedianMs=median(time1),
                firstInWindow=sum(hit1), thirdFromCache=sum(cache3),
                thirdMedianMs=median(time3), thirdBeforePress=sum(press3))


def compare(before, after):
    old, _ = cold(before, True)
    new, head = cold(after, False)
    check(len(old) == len(new) and len({r["fixture"] for r in old + new}) == 1, "different test profiles")
    wake, = samples(after, "SeekRendererTest", "seek-wakeup")
    check(wake["samples"] == wake["wakeups"] == 42, "bad playback sample count")
    replay = samples(after, "SeekReplayTest")
    check(replay == samples(before, "SeekReplayTest") and len(replay) == 5,
          "fixed-demand or single-link control changed")
    out = {"headBytes": head, "mediaFixture": old[0]["fixture"], "rounds": len(old) // 2,
           "model": {"before": model(0, 16384), "perConnection": model(head, 16384),
                     "fixedHalves": model(head, 8192)}, "wakeup": wake, "unchangedReplay": replay}
    # Gate deterministic projections, never host scheduling noise.
    lanes = out["model"]["perConnection"]
    check(lanes["firstInWindow"] == 42 and lanes["thirdFromCache"] >= 41 and
          lanes["thirdBeforePress"] == 42, "cold seek coverage regressed")
    check(out["model"]["fixedHalves"]["thirdMedianMs"] <= out["model"]["before"]["thirdMedianMs"] + 66,
          "fixed halves penalty exceeded two blocks")
    for key, rows in (("before", old), ("after", new)):
        out[key] = {}
        for name, lane in (("perConnection", rows[::2]), ("fixedHalves", rows[1::2])):
            first = [r["timesUs"]["ready1"] for r in lane if "ready1" in r["timesUs"]]
            out[key][name] = {
                "firstInWindow": len(first),
                "firstInWindowMedianUs": median(first) if first else None,
                "secondMedianUs": median(r["timesUs"]["ready2"] for r in lane),
                "secondReadMedianUs": median(r["timesUs"]["ready2"] - r["timesUs"]["open2"] for r in lane),
                "thirdFromCache": sum(not r["stepNetworkBytes"][4] for r in lane),
                "thirdMedianUs": median(r["timesUs"]["ready3"] for r in lane),
                "thirdMedianBytes": median(r["stepNetworkBytes"][4] for r in lane),
                "networkMedianBytes": median(sum(r["stepNetworkBytes"][2:]) for r in lane),
                "samples": [dict(timesUs=r["timesUs"], network=r["stepNetworkBytes"][2:],
                                 requests=r["requests"] - 2, withinBytes=r["withinBytes"],
                                 overrunBytes=r["overrunBytes"]) for r in lane],
            }
    return out


if __name__ == "__main__":
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument("--before", type=Path, required=True)
    p.add_argument("--results", type=Path, default=ROOT / "android/app/build/test-results/testDebugUnitTest")
    args = p.parse_args()
    try:
        print(json.dumps(compare(args.before, args.results), indent=2))
    except (OSError, KeyError, ValueError, TypeError, ET.ParseError) as error:
        p.error(str(error))
