"""Generate JVM loading checkpoints from the verified single-track test movie.

python3 tools/perf/export-seek-checkpoints.py .cache/r6g/device-kit/movie.mp4 [--check]
"""
import argparse
from bisect import bisect_right
import csv
import io
from pathlib import Path
import runpy


FIXTURES = Path(__file__).resolve().parents[2] / "android/app/src/test/resources/seek"
INTERVAL = 128 * 1024
LIMIT = 5 * 1024 * 1024 // 2  # 2.5 MiB


def checkpoints(video, key_ms, start):
    """Reset the byte threshold at the full packet end, in decode order."""
    last = offset = video[start][0]
    highest = video[start][2]
    for pos, size, pts, _ in video[start:]:
        highest = max(highest, pts)
        end = pos + size
        if end > last + INTERVAL:
            yield key_ms, offset, end - offset, highest
            last = end
            if end - offset >= LIMIT:
                break


def origins(video):
    keys = {pts // 1000: i for i, (_, _, pts, key) in enumerate(video) if key}
    times = sorted(keys)
    selected = {}
    with (FIXTURES / "gestures.csv").open(encoding="ascii") as stream:
        for row in csv.DictReader(stream):
            pair = int(row["run"]), int(row["step"])
            index = bisect_right(times, int(row["target_ms"])) - 1
            if index < 0 or pair in selected:
                raise ValueError(f"invalid gesture {pair}")
            selected[pair] = times[index]

    # The two pre-drag reads are the 48 s setup seek and its continuation.
    # Neither needs a checkpoint table for a gesture in this fixture.
    ends = {}
    with (FIXTURES / "reads.csv").open(encoding="ascii") as stream:
        for row in csv.DictReader(stream):
            run, step = int(row["run"]), int(row["step"])
            offset, length = int(row["offset"]), int(row["length"])
            if step == 0:
                expected = ends.get((run, -1))
            else:
                key_ms = 48_000 if step == -1 else selected[run, step]
                expected = video[keys[key_ms]][0]
            if offset != expected or length <= 0 or (run, step) in ends:
                raise ValueError(f"invalid read at run {run}, step {step}")
            ends[run, step] = offset + length
    if len(selected) != 600 or len(ends) != 462:
        raise ValueError("expected the seven complete replay studies")
    return [(ms, keys[ms]) for ms in sorted(set(selected.values()))]


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("movie", type=Path)
    parser.add_argument("--check", action="store_true", help="verify without writing")
    args = parser.parse_args()
    packets = runpy.run_path(str(Path(__file__).with_name("seek-checkpoints.py")))["packets"]
    video = packets(args.movie)
    starts = origins(video)
    stream = io.StringIO()
    writer = csv.writer(stream, lineterminator="\n")
    writer.writerow(("key_ms", "offset", "consumed", "pts_us"))
    for ms, start in starts:
        writer.writerows(checkpoints(video, ms, start))
    target = FIXTURES / "checkpoints.csv"
    data = stream.getvalue()
    if args.check:
        if target.read_text(encoding="ascii") != data:
            parser.error("checkpoints.csv differs from the generated fixture")
    else:
        target.write_bytes(data.encode("ascii"))
    print(f"{target.name}: {len(starts)} keyframes, {len(data.splitlines()) - 1} checkpoints")


if __name__ == "__main__":
    main()
