"""Export optimistic packet coverage for the first three seeks with SourceReads.

python3 tools/perf/seek-samples.py .cache/r6g/device-kit/movie.mp4 [--check]
"""
import argparse
import csv
import io
from pathlib import Path
import runpy


FIXTURES = Path(__file__).resolve().parents[2] / "android/app/src/test/resources/seek"


def samples(video, offset, target_ms):
    target = target_ms * 1000
    start = max(i for i, (_, _, pts, key) in enumerate(video) if key and pts <= target)
    if video[start][0] != offset:
        raise ValueError(f"unexpected keyframe offset {offset} for {target_ms} ms")
    packets = video[start:]

    # First crossing of the running maximum PTS in decode order. Actual output
    # may need more packets, e.g. for B-frame reordering or Media3 buffering.
    def required(threshold):
        return next(pos + size - offset for pos, size, pts, _ in packets if pts >= threshold)

    # Include earlier presentation times even if they occur later in the file.
    preroll = sum(pts < target for _, _, pts, _ in packets)
    return required(target), required(target + 250_000), preroll


def load(filename, field):
    result = {}
    with (FIXTURES / filename).open(encoding="ascii") as stream:
        for row in csv.DictReader(stream):
            pair = int(row["run"]), int(row["step"])
            if pair in result:
                raise ValueError(f"duplicate {pair} in {filename}")
            result[pair] = int(row[field])
    return result


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("movie", type=Path)
    parser.add_argument("--check", action="store_true", help="verify without writing")
    args = parser.parse_args()
    packets = runpy.run_path(str(Path(__file__).with_name("seek-checkpoints.py")))["packets"]
    video = packets(args.movie)
    targets = load("gestures.csv", "target_ms")
    offsets = load("reads.csv", "offset")
    pairs = [(run, step) for run in range(19, 61) for step in (1, 2, 3)]
    if [p for p in offsets if 1 <= p[1] <= 3] != pairs or not set(pairs).issubset(targets):
        parser.error("expected the first three seeks in each of the 42 runs with source reads")
    stream = io.StringIO()
    writer = csv.writer(stream, lineterminator="\n")
    writer.writerow(("run", "step", "offset", "target_bytes", "ready_bytes", "preroll_samples"))
    for pair in pairs:
        offset = offsets[pair]
        writer.writerow((*pair, offset, *samples(video, offset, targets[pair])))
    target = FIXTURES / "startup.csv"
    data = stream.getvalue()
    if args.check:
        if target.read_text(encoding="ascii") != data:
            parser.error("startup.csv differs from the generated fixture")
    else:
        target.write_bytes(data.encode("ascii"))
    print(f"{target.name}: {len(pairs)} seeks")


if __name__ == "__main__":
    main()
