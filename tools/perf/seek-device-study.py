"""Recompute device transitions, frame tails and host writes in paired device studies.

No summary fields, absolute clocks, raw frames or device identifiers are exported.
Run the Go analyzer first to validate pair completeness and landing accuracy.
"""
import argparse
import json
import math
from pathlib import Path
from statistics import median


def rank(values, q):
    return sorted(values)[math.ceil(len(values) * q) - 1]


def frame_stats(frames):
    if not frames:
        return {"frames": 0}
    times = [f[1] for f in frames]
    deadlines = [f[2] for f in frames]
    if min(deadlines) <= 0:
        raise ValueError("this study requires per-frame deadlines")
    return dict(frames=len(times), over=sum(t > d for _, t, d in frames),
                above_33ms=sum(t * 30 > 1_000_000_000 for t in times),
                p95_ms=round(rank(times, .95) / 1e6, 3), p99_ms=round(rank(times, .99) / 1e6, 3),
                max_ms=round(max(times) / 1e6, 3), deadline_p50_ms=round(rank(deadlines, .5) / 1e6, 3))


def coverage(intervals):
    covered = end = 0
    for a, b in sorted(intervals):
        covered += max(0, b - max(a, end))
        end = max(b, end)
    return covered


def write_metrics(previous, current):
    def spans(requests):
        for r in requests:
            if r["Bytes"] < 0:
                raise ValueError("invalid write count")
            if not r["Bytes"] or r["Offline"]:
                continue
            start = int(r["Range"].removeprefix("bytes=").removesuffix("-") or "0")
            if start < 0:
                raise ValueError("invalid Range start")
            yield start, start + r["Bytes"]

    old = list(spans(previous))
    new = list(spans(current))
    written = sum(b - a for a, b in new)
    extra = coverage(old + new) - coverage(old)
    union = coverage(new)
    # Attribute each byte to only one class, even when the same offset is
    # written several times both before and during the gestures.
    return dict(written=written, within=written - union, earlier=union - extra, new=extra)


def transport(requests, followup):
    # The first non-fault request after the host outage resumes the old load.
    resume = next(i for i, r in enumerate(requests) if r["TimeMS"] >= 13_000 and not r["Offline"])
    ranges = requests[resume + 1:]
    if not ranges or any(not r["Range"] or r["Offline"] for r in ranges):
        raise ValueError("expected post-resumption ranges")
    settled = [r for r in ranges if r["EndMS"]]
    stats = write_metrics(requests[:resume + 1], settled)
    result = dict(ranges=len(ranges), repeated=len(ranges) - len({r["Range"] for r in ranges}),
                  settled_bytes=stats["written"], overlap_bytes=stats["within"],
                  covered_bytes=stats["written"] - stats["within"],
                  resume_after_outage_ms=requests[resume]["TimeMS"] - 13_000)
    if followup:
        result.update(in_flight=len(ranges) - len(settled), closed=stats,
                      snapshot=write_metrics(requests[:resume + 1], ranges),
                      total_written=sum(r["Bytes"] for r in requests))
    return result


def frame_details(trace, wakeups, wake_times):
    stages = trace["FrameStages"]
    if len(stages) != len(trace["Frames"]) or len(trace["DragHz"]) != 10:
        raise ValueError("incomplete stage or refresh-rate samples")
    rows = []
    for (t, ns, deadline), parts in zip(trace["Frames"], stages):
        if 18000 <= t < 27000:
            layout, draw, sync, gpu = [None if n < 0 else round(n / 1e6, 3) for n in parts]
            rows.append(dict(at_ms=t, duration_ms=round(ns / 1e6, 3), deadline_ms=round(deadline / 1e6, 3),
                             layout_ms=layout, draw_ms=draw, sync_ms=sync, gpu_ms=gpu, over=ns > deadline))
    for wake, start in zip(wakeups, wake_times):
        wake["first"] = next((f for f in rows if start + 300 <= f["at_ms"] < start + 450), None)
    return dict(drag_hz=trace["DragHz"], over_budget=[f for f in rows if f["over"]])


def client_metrics(sample, ups, ui):
    """The archived recovery study has nine complete intervals per run.

    Pair each positive network read with the host request for that suffix in
    file order of issuance. Do not subtract timestamps on different clocks.
    Fail if a missing or extra request would shift subsequent attribution.
    """
    trace = sample["Trace"]
    reads = trace["SourceReads"]
    closed = [r for r in reads if 18_000 <= r[0] < 27_000]
    if len(closed) != 9 or any(not (ups[i][0] <= row[0] < ups[i + 1][0])
                               for i, row in enumerate(closed)):
        raise ValueError("expected one closed interval for each of the first nine releases")
    host = sample["Requests"]
    resume = next(i for i, r in enumerate(host) if r["TimeMS"] >= 13_000 and not r["Offline"])
    previous = [r for r in reads if r[0] < 18_000]

    def network_spans(rows):
        return [dict(Range=f"bytes={at + cached}-", Bytes=net, Offline=False)
                for _, at, net, cached in rows if net]

    prior = network_spans(previous)
    incoming = network_spans(closed)
    completed = host[resume + 1:-1]
    if len(completed) != len(incoming) or any(not h["EndMS"] or h["Range"] != row["Range"]
            or h["Bytes"] < row["Bytes"] for h, row in zip(completed, incoming)):
        raise ValueError("ambiguous client / host interval correspondence")

    host_bytes = iter(r["Bytes"] for r in completed)
    steps = []
    for (up, *_), (opened, start, net, cached) in zip(ups, closed):
        written = next(host_bytes) if net else 0
        steps.append(dict(open_after_ms=opened - up, offset=start, network=net, reused=cached,
                          host_written=written, host_minus_read=written - net))

    draws = [d for d in trace["badgeDrawMS"] if 18_000 <= d < 27_000]
    first = []
    for at, until in zip(draws, draws[1:] + [27_000]):
        callback = next((f for f in ui if at <= f[0] < until), None)
        if callback is None:
            raise ValueError("expected a callback following each badge draw")
        first.append(callback)
    replay = sum(r[3] for r in closed)
    net = sum(r[2] for r in closed)
    return dict(closed_steps=steps, network=write_metrics(prior, incoming), reused=replay,
                reuse_pct=round(100 * replay / (net + replay), 3),
                host_matched=write_metrics(host[:resume + 1], completed),
                badge_draws_ms=draws, badge_frame_ms=[round(f[1] / 1e6, 3) for f in first],
                badge_over=frame_stats(first).get("over", 0))


def analyze(sample, windows):
    trace = sample["Trace"]
    events = trace["Events"]
    ui = [f for f in trace["Frames"] if 18000 <= f[0] < 27000]

    def times(name):
        return [e[0] for e in events if e[1] == name and e[0] >= 18000]

    starts = times("drag")
    ups = [e for e in events if e[1] == "drag-up"]
    if (sample.get("Error") or trace["Missing"] or len(starts) != 10 or len(ups) != 10
            or any(e[1].startswith("error-") for e in events)):
        raise ValueError("incomplete trace")
    end = times("end")[0]
    recoveries, frames, targets, errors, commits = [], [], [], [], []
    early_play = early_frame = 0
    for i, (up, _, _, expected) in enumerate(ups):
        cutoff = ups[i + 1][0] if i < 9 else end
        down = starts[i + 1] if i < 9 else end
        part = [e for e in events if up <= e[0] < cutoff]
        (applied, _, target), = [e for e in part if e[1] == "seek-applied"]
        targets.append(target)
        commits.append(applied - up)
        errors.append(abs(target - expected))

        def latency(kind):
            return next((t - up for t, k, pos, *_ in part if k == kind and t >= applied and
                         target - 100 <= pos <= target + (t - applied) + 100), None)
        recoveries.append(latency("playing"))
        frames.append(latency("frame"))
        early_play += recoveries[-1] is not None and up + recoveries[-1] < down
        early_frame += frames[-1] is not None and up + frames[-1] < down

    buffers = times("state-2")
    ready = times("state-3")
    if len(buffers) != len(ready) or max(errors) > 100 or recoveries[-1] is None:
        raise ValueError("unexpected playback transition")
    durations = [b - a for a, b in zip(buffers, ready)]
    if not durations or min(durations) < 0 or any(b > a for b, a in zip(ready, buffers[1:])):
        raise ValueError("unpaired buffer entry")
    wakeups, wake_times = [], []
    followup = sample["Comparison"] in ("r6-followup", "r6-recovery")
    for a, duration in zip(buffers, durations):
        if duration <= 300:
            continue
        first = next((f for f in ui if a + 300 <= f[0] < a + 450), None)
        wakeups.append(dict(drag=sum(u[0] <= a for u in ups), wait_ms=duration,
                            callback_ms=first[0] - a if first else None,
                            over=first[1] > first[2] if first else None))
        wake_times.append(a)
    spikes = [[f for f in ui if a + 240 <= f[0] < a + 400] for a in starts]
    pre_threshold = [[f for f in ui if a <= f[0] < a + 240] for a in starts]
    touching = [f for f in ui if any(d <= f[0] < u[0] for d, u in zip(starts, ups))]
    if not all(spikes):
        raise ValueError("no frame observed for a gesture")
    for name, data in {
        "ui": ui, "spike": sum(spikes, []), "first": spikes[0], "drags2and3": spikes[1] + spikes[2],
        "pre_threshold": sum(pre_threshold, []), "touching": touching,
        "buffer300to450": [f for f in ui if any(a + 300 <= f[0] < a + 450 for a in buffers)],
    }.items():
        windows.setdefault(name, []).extend(data)
    # Relative to the last observed buffer entry. A callback can arrive after READY.
    late = [(t - max(a for a in buffers if a <= t), round(ns / 1e6, 3))
            for t, ns, d in ui if ns > d and t >= buffers[0]]
    extra = {}
    if followup:
        extra = frame_details(trace, wakeups, wake_times)
        if sample["Comparison"] == "r6-recovery":
            extra["client"] = client_metrics(sample, ups, ui)
        first_play = next(up[0] + lag for up, lag in zip(ups, recoveries) if lag is not None)
        extra.update(first_up_to_first_play_ms=first_play - ups[0][0],
                     first_gap_ms=ups[1][0] - ups[0][0],
                     first_pair_play_count=sum(x is not None for x in recoveries[:2]))
    return dict(pair=sample["Round"], end_hz=trace["RefreshHz"], rendered=trace["Rendered"],
                dropped=trace["Dropped"], release_to_frame_ms=frames, release_to_play_ms=recoveries,
                release_to_commit_ms=commits, targets_ms=targets, error_ms=errors,
                before_next_down_play=early_play, before_next_down_frame=early_frame,
                buffer_to_ready_ms=durations, buffering_sum_ms=sum(durations),
                ui=frame_stats(ui), spike=frame_stats(sum(spikes, [])),
                pre_threshold_drags_with_frames=sum(bool(group) for group in pre_threshold),
                affected_drags=sum(any(ns > deadline for _, ns, deadline in group) for group in spikes),
                over_after_buffer_ms=late, long_buffer_callbacks=wakeups,
                host=transport(sample["Requests"], followup), **extra)


def summarize(samples, version):
    windows = {}
    runs = sorted([analyze(s, windows) for s in samples if s["Version"] == version], key=lambda r: r["pair"])
    if [r["pair"] for r in runs] != [1, 2, 3]:
        raise ValueError("expected three complete pairs")
    errors = [x for run in runs for x in run["error_ms"]]
    aggregate = {}
    if samples[0]["Comparison"] == "r6-recovery":
        network = sum(r["client"]["network"]["written"] for r in runs)
        replay = sum(r["client"]["reused"] for r in runs)
        gaps = {"above_16k": [], "other": []}
        for r in runs:
            steps = r["client"]["closed_steps"]
            for prev, new in zip(steps, steps[1:]):
                gaps["above_16k" if prev["host_minus_read"] > 16384 else "other"].append(new["open_after_ms"])
        aggregate.update(network=network, reused=replay, reuse_pct=round(100 * replay / (network + replay), 3),
                         buffering_total_ms=sum(r["buffering_sum_ms"] for r in runs),
                         next_open_ms_by_previous_host_minus_read=gaps)
    return dict(**aggregate, runs=runs, windows={k: frame_stats(v) for k, v in windows.items()},
                target_error_p95_ms=rank(errors, .95), target_error_max_ms=max(errors),
                rendered=sum(r["rendered"] for r in runs), dropped=sum(r["dropped"] for r in runs),
                frame_before_next_down=sum(r["before_next_down_frame"] for r in runs),
                play_before_next_down=sum(r["before_next_down_play"] for r in runs),
                restored=sum(t is not None for r in runs for t in r["release_to_play_ms"]),
                buffering_median_ms=median(r["buffering_sum_ms"] for r in runs),
                affected_drags=sum(r["affected_drags"] for r in runs),
                settled_bytes=sum(r["host"]["settled_bytes"] for r in runs),
                overlap_bytes=sum(r["host"]["overlap_bytes"] for r in runs))


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("results", type=Path)
    args = parser.parse_args()
    samples = json.loads(args.results.read_text(encoding="utf-8"))
    if len(samples) != 6 or {s.get("Comparison") for s in samples} not in ({"r5-r6"}, {"r6-followup"}, {"r6-recovery"}):
        parser.error("expected an archived three-pair study through 1.6.6")
    print(json.dumps({v: summarize(samples, v) for v in ("before", "after")}, indent=2))
