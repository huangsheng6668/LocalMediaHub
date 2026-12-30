"""Estimate packet availability for the fixed single-track test movie.

Pass the per-step CSV from seek-device-study.py and the matching movie.mp4.
The packet clock is an optimistic coverage bound, not Media3's buffer clock.
"""
import argparse
import csv
import math
from pathlib import Path
import runpy
import sys


def packet_bounds(video, row):
    start = int(row["offset"])
    target = int(row["target_ms"]) * 1_000
    replay = int(row["replay_B"])
    # For drag one, evaluate how far the client got before cancellation.
    # Later seeks use only bytes already available when opening the source.
    covered = int(row["network_B"]) if row["gesture"] == "1" else replay
    samples = [(pos + size - start, pts, key) for pos, size, pts, key in video if pos >= start]
    if not samples or not samples[0][2] or not any(p[0] == start for p in video):
        raise ValueError("expected an exact packet offset and key frame")

    def required(lead_ms):
        return next(end for end, pts, _ in samples if pts >= target + lead_ms * 1_000)

    high = check = None
    last = 0
    for end, pts, _ in samples:
        if end > covered:
            break
        high = pts if high is None else max(high, pts)
        if end > last + 128 * 1024:
            last = end
            check = high
    # A target can cross the next GOP and have no replay at all. Preserve
    # the cold sample and its byte deficit, with no inferred cache PTS.
    # The host paces 16 KiB writes after a 180 ms wait at 500 bytes/ms.
    def paced(lead):
        missing = max(0, required(lead) - replay)
        return round(180 + math.ceil(missing / 16_384) * 16_384 / 500, 3) if missing else 0

    before = sum(pts < target for _, pts, _ in samples)

    return dict(covered_B=covered, keyframe_ms=round(samples[0][1] / 1_000),
                max_pts_minus_target_ms=None if high is None else round((high - target) / 1_000),
                checkpoint_ahead_ms=None if check is None else round((check - target) / 1_000),
                gap_to_target_B=max(0, required(0) - covered),
                gap_to_250ms_B=max(0, required(250) - covered), samples_before_target=before,
                paced_to_250_ms=paced(250), paced_to_160_ms=paced(160))


def first_load(coverage, play, horizon):
    # Controlled model for step nine. Check every 10 ms, 1x playback,
    # no further incoming samples, 900 ms between releases.
    for elapsed in range(0, 900, 10):
        available = coverage - max(0, elapsed - play)
        if available < 1_300 + min(450, horizon - elapsed):
            return elapsed
    return None


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("steps", type=Path)
    parser.add_argument("movie", type=Path)
    args = parser.parse_args()
    video = runpy.run_path(str(Path(__file__).with_name("seek-checkpoints.py")))["packets"](args.movie)
    writer = None
    with args.steps.open(encoding="utf-8") as stream:
        for row in csv.DictReader(stream):
            if row["gesture"] not in ("1", "2", "3", "6", "7", "8", "9"):
                continue
            out = {k: row[k] for k in ("version", "pair", "gesture", "target_ms")}
            out.update(packet_bounds(video, row))
            for horizon in (1200, 900):
                value = None
                if row["gesture"] == "9" and row["play_ms"] and out["checkpoint_ahead_ms"] is not None:
                    value = first_load(out["checkpoint_ahead_ms"], int(row["play_ms"]), horizon)
                out[f"model_reload_{horizon}_ms"] = value
            if writer is None:
                writer = csv.DictWriter(sys.stdout, fieldnames=list(out), lineterminator="\n")
                writer.writeheader()
            writer.writerow(out)


if __name__ == "__main__":
    main()
