"""Estimate Media3 progressive loading checkpoints for the R5/R6 device fixture.

python3 tools/perf/seek-checkpoints.py results.json movie.mp4 > checkpoints.json
"""
import argparse
import hashlib
import json
from pathlib import Path
import re
import subprocess

MOVIE = "4b50c79b4c1821250b205aa62bfbcc4e57e050d6d08229934551ca8f0b26f1c1"
INTERVALS_KIB = (1024, 128)
THRESHOLD_MS = 2500


def packets(movie):
    if movie.stat().st_size != 16_874_672 or hashlib.sha256(movie.read_bytes()).hexdigest() != MOVIE:
        raise SystemExit("Expected the R5/R6 single-track device movie. Skipping.")
    probe = subprocess.check_output([
        "ffprobe", "-v", "error", "-select_streams", "v:0", "-show_packets",
        "-show_entries", "packet=pos,size,pts_time,flags", "-of", "json", movie.resolve(),
    ])
    return [(int(p["pos"]), int(p["size"]), round(float(p["pts_time"]) * 1e6), "K" in p["flags"])
            for p in json.loads(probe)["packets"]]


def estimate(video, target_ms, upstream):
    target = target_ms * 1000
    key, _, pts, _ = max(p for p in video if p[3] and p[2] <= target)
    if not 0 <= upstream - key <= 1536 * 1024:
        raise ValueError("unexpected range")
    # Mp4Extractor reads whole samples. Decode order can differ from PTS order.
    boundaries = []
    highest = None
    for pos, size, time_us, _ in video:
        if pos < key:
            continue
        if pos + size > upstream:
            break
        highest = time_us if highest is None else max(highest, time_us)
        boundaries.append((pos + size - key, highest - target))

    def first_deferral(interval):
        # ExtractingLoadable resets the checkpoint at the actual read position,
        # not at an aligned multiple of the configured interval.
        last = 0
        for consumed, ahead_us in boundaries:
            if consumed > last + interval * 1024:
                last = consumed
                if ahead_us >= THRESHOLD_MS * 1000:
                    return consumed
        return None

    return {
        "target_ms": target_ms,
        "keyframe_to_target_ms": (target - pts) / 1000,
        "estimated_prefix_bytes": upstream - key,
        "max_pts_minus_target_ms": (highest - target) / 1000 if highest is not None else None,
        "first_deferral_at_bytes": {k: first_deferral(k) for k in INTERVALS_KIB},
    }


def analyze(sample, video):
    # Pair by ordinal. The device and HTTP fixture have different time origins.
    targets = [e[2] for e in sample["Trace"]["Events"] if e[1] == "seek-applied" and e[0] >= 18000]
    starts = [int(re.fullmatch(r"bytes=(\d+)-", r["Range"])[1])
              for r in sample["Requests"] if r["TimeMS"] >= 18000]
    if len(targets) != 10 or len(starts) != 10 or starts[:2] != [8451055, 11656797]:
        raise ValueError("not the ten alternating seeks")
    seeks = [dict(seek=i, **estimate(video, target, start))
             for i, (target, start) in enumerate(zip(targets, starts), 1)]
    hits = {k: [s["seek"] for s in seeks if s["first_deferral_at_bytes"][k] is not None]
            for k in INTERVALS_KIB}
    return {"round": int(sample["Round"]), "possible_deferrals": hits, "seeks": seeks}


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("results", type=Path)
    parser.add_argument("movie", type=Path)
    args = parser.parse_args()
    video = packets(args.movie)
    try:
        samples = json.loads(args.results.read_text(encoding="utf-8"))
        runs = [analyze(s, video) for s in samples if s["Comparison"] == "r5-r6" and s["Version"] == "after"]
        if not runs or len({r["round"] for r in runs}) != len(runs):
            raise ValueError("missing or duplicate rounds")
    except (KeyError, IndexError, TypeError, ValueError) as error:
        raise SystemExit("Expected an R6 device trace. Skipping.") from error
    print(json.dumps({
        "assumptions": "按顺序配对定位和上游请求。从目标前关键帧读到上游起点，按完整包的最大 PTS 估算 1 倍速缓冲，不扣除播放推进。假设连续拖动提示仍有效。",
        "limits": "仅估算首次可能暂缓预读的检查点。字节数从关键帧起算，非真实剩余下载量。暂缓后仍可能回源，尤其是最后一次拖动。",
        "fixture_sha256": MOVIE,
        "threshold_ms": THRESHOLD_MS,
        "seek_count": sum(len(r["seeks"]) for r in runs),
        "possible_deferral_counts_by_interval_kib": {
            k: sum(len(r["possible_deferrals"][k]) for r in runs) for k in INTERVALS_KIB
        },
        "runs": runs,
    }, ensure_ascii=False, indent=2))
