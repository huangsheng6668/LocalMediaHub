"""Rebuild the JVM replay fixtures from the seven archived Android studies.

Run python3 tools/perf/export-seek-replay.py attachments [--check].
The output contains numeric observations only. Event timestamps are relative
to each run's first drag. Media positions stay relative to the start of the
clip. Missing fields are empty rather than synthetic observations.
"""
import argparse
import csv
import io
import json
from pathlib import Path


# File name order, followed by round and then before/after within a pair.
# The original probe lacked both a comparison ID and a release event.
STUDIES = (None, "r5-r6", "r6-followup", "r6-recovery", "r6-reuse", "r6-budget", "r6-early")
DEST = Path(__file__).resolve().parents[2] / "android/app/src/test/resources/seek"


def require(condition, message):
    if not condition:
        raise ValueError(message)


def numbers(values):
    return all(type(v) is int and v >= 0 for v in values)


def replay(run, trace, releases, has_reads):
    events = trace["Events"]
    last = 0
    for row in events:
        at, kind, *positions = row
        require(isinstance(kind, str) and not kind.startswith("error-"), "bad playback event")
        require(len(positions) == (2 if kind == "drag-up" else 1) and
                numbers([at, *positions]) and last <= at and max(positions) <= 84_000,
                "invalid clock or position")
        last = at

    downs = [e for e in events if e[1] == "drag"]
    ups = [e for e in events if e[1] == "drag-up"]
    seeks = [e for e in events if e[1] == "seek-applied"]
    require(len(downs) == 10 and len(ups) == (10 if releases else 0), "incomplete gestures")
    require(len(seeks) == 11 and seeks[0][0] < downs[0][0], "expected one pre-drag seek")
    require(events[-1][1] == "end" and last >= 27_000 and
            sum(e[1] == "end" for e in events) == 1, "incomplete recording")
    origin = downs[0][0]
    gestures = []
    for i, ((down, _, base), (applied, _, target)) in enumerate(zip(downs, seeks[1:])):
        next_down = downs[i + 1][0] if i < 9 else last
        require(18_000 <= down < applied < next_down and down < 27_000, "misordered seek")
        up = expected = played = None
        if releases:
            up, _, _, expected = ups[i]
            require(down < up <= applied and abs(target - expected) <= 100, "invalid landing")
            # The next press can happen while the previous seek is still
            # pending. Only a release supersedes it. Match the Go analyzer's
            # position tolerance, allowing for the advancing playback clock.
            stop = ups[i + 1][0] if i < 9 else last
            played = next((t - up for t, kind, pos, *_ in events
                           if kind == "playing" and applied <= t < stop
                           and target - 100 <= pos <= target + (t - applied) + 100), None)
            up -= origin
        gestures.append((run, i + 1, down - origin, up, base, expected, target, played))
    require(not releases or gestures[-1][-1] is not None, "no final playback")

    # Only a closed source carries its observed length. Keep both earlier
    # intervals and never infer the tenth read from the host's write count.
    closed = trace.get("SourceReads", [])
    require(len(closed) == (11 if has_reads else 0), "unexpected closed source count")
    reads = []
    previous = -1
    for step, row in enumerate(closed, start=-1):
        opened, offset, network, replayed = row
        require(numbers(row) and opened > previous and network + replayed > 0, "invalid read")
        if step <= 0:
            require(opened < origin, "expected read before first drag")
        else:
            require(ups[step - 1][0] <= opened < ups[step][0], "misaligned read")
        reads.append((run, step, opened - origin, offset, network + replayed))
        previous = opened
    return gestures, reads


def export(directory):
    files = sorted(directory.rglob("results-*.json"), key=lambda f: f.name)
    require(len(files) == len(STUDIES), "expected seven results-*.json files")
    gestures, reads = [], []
    run = 0
    for index, (path, study) in enumerate(zip(files, STUDIES)):
        samples = json.loads(path.read_text(encoding="utf-8"))
        rounds = 3 if index < 4 else 6
        expected = [(r, side) for r in range(1, rounds + 1) for side in ("before", "after")]
        require(len(samples) == len(expected), "wrong sample count")
        samples.sort(key=lambda s: (s["Round"], s["Version"] == "after"))
        for sample, pair in zip(samples, expected):
            run += 1
            require(sample.get("Comparison") == study and not sample.get("Error")
                    and (sample["Round"], sample["Version"]) == pair, f"invalid pair at run {run}")
            try:
                steps, intervals = replay(run, sample["Trace"], study is not None, index >= 3)
            except ValueError as error:
                raise ValueError(f"run {run}: {error}") from error
            gestures.extend(steps)
            reads.extend(intervals)
    require((run, len(gestures), len(reads)) == (60, 600, 462), "incomplete replay")
    require(sum(row[-1] is not None for row in gestures) == 456, "unexpected recovery count")
    return {
        "gestures.csv": ("run,step,down_ms,up_ms,base_ms,expected_ms,target_ms,play_ms", gestures),
        "reads.csv": ("run,step,open_ms,offset,length", reads),
    }


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("directory", type=Path, help="directory containing the original studies")
    parser.add_argument("--out", type=Path, default=DEST)
    parser.add_argument("--check", action="store_true", help="verify without writing")
    args = parser.parse_args()
    try:
        outputs = export(args.directory)
        if not args.check:
            args.out.mkdir(parents=True, exist_ok=True)
        for name, (header, rows) in outputs.items():
            text = io.StringIO()
            text.write(header + "\n")
            csv.writer(text, lineterminator="\n").writerows(rows)
            data = text.getvalue()
            target = args.out / name
            if args.check:
                require(target.read_text(encoding="ascii") == data, f"fixture differs: {name}")
            else:
                target.write_bytes(data.encode("ascii"))
            print(f"{name}: {len(rows)} rows")
    except (ValueError, KeyError, TypeError, OSError) as error:
        parser.error(str(error))


if __name__ == "__main__":
    main()
