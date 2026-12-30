"""Recompute device transitions, frame tails and host writes in paired device studies.

No summary fields, absolute clocks, raw frames or device identifiers are exported.
Run the Go analyzer first to validate pair completeness and landing accuracy.
"""
import argparse
import csv
import json
import math
import sys
from pathlib import Path
from statistics import median


SIX_PAIR = {
    "r6-reuse": ("1.6.6", "1.6.7"),
    "r6-budget": ("1.6.7", "1.6.8"),
    "r6-early": ("1.6.8", "1.6.9"),
    "r6-tail": ("1.6.9", "1.6.10"),
}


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
    """The archived recovery and reuse studies have nine complete intervals per run.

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
    # A suffix open can be interrupted after reaching the host but before
    # either side delivers a byte. Keep that request in transport() and
    # require corroborating client telemetry before excluding it here.
    completed = []
    cancelled = [f"bytes={event[1]}-" for event in trace.get("RangeEvents", [])
                 if 18_000 <= event[0] < 27_000 and event[3] == -1]
    for request in host[resume + 1:-1]:
        if request["EndMS"] and not request["Bytes"] and request["Range"] in cancelled:
            cancelled.remove(request["Range"])
        else:
            completed.append(request)
    if len(completed) != len(incoming) or any(not h["EndMS"] or h["Range"] != row["Range"]
            or h["Bytes"] < row["Bytes"] for h, row in zip(completed, incoming)):
        raise ValueError("ambiguous client / host interval correspondence")

    host_bytes = iter(r["Bytes"] for r in completed)
    steps = []
    for (up, *_), (opened, start, net, cached) in zip(ups, closed):
        written = next(host_bytes) if net else 0
        repeat = write_metrics(prior, network_spans([(opened, start, net, cached)]))["earlier"]
        steps.append(dict(open_after_ms=opened - up, offset=start, network=net, reused=cached, earlier=repeat,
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
    extra = {}
    if sample["Comparison"] in SIX_PAIR:
        events = [e for e in trace["RangeEvents"] if 18_000 <= e[0] < 27_000]
        lookups = [row for row in events if row[3] == 0]
        # A lookup is recorded shortly after open, in the same release.
        if len(lookups) != len(ups) or lookups[-1][0] < ups[-1][0]:
            raise ValueError("missing range lookup")
        for event, read, end in zip(lookups, closed, ups[1:]):
            if event[1] != read[1] or not read[0] <= event[0] < end[0]:
                raise ValueError("unmatched range lookup")
        close = [e for e in events if e[3] in (-3, -4)]
        if len(close) % 2:
            raise ValueError("incomplete close")
        closes = []
        for a, b in zip(close[::2], close[1::2]):
            if a[3] != -3 or b[3] != -4 or a[1] != b[1] or b[0] < a[0]:
                raise ValueError("unmatched close")
            closes.append([sum(e[0] <= a[0] for e in ups), b[0] - a[0]])
        extra.update(close_ms=closes, final_offset=lookups[-1][1], open_failures=[e for e in events if e[3] not in (0, -3, -4)],
                     final_open_after_ms=lookups[-1][0] - ups[-1][0])
    return dict(**extra, closed_steps=steps, network=write_metrics(prior, incoming), reused=replay,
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
    before_press = []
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
        before_press.append(recoveries[-1] is not None and up + recoveries[-1] < down)
        early_play += before_press[-1]
        early_frame += frames[-1] is not None and up + frames[-1] < down

    buffers = times("state-2")
    ready = times("state-3")
    if len(buffers) != len(ready) or max(errors) > 100 or recoveries[-1] is None:
        raise ValueError("unexpected playback transition")
    durations = [b - a for a, b in zip(buffers, ready)]
    if not durations or min(durations) < 0 or any(b > a for b, a in zip(ready, buffers[1:])):
        raise ValueError("unpaired buffer entry")
    wakeups, wake_times = [], []
    followup = sample["Comparison"] in ("r6-followup", "r6-recovery", *SIX_PAIR)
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
        if sample["Comparison"] in SIX_PAIR:
            for release in ups:
                callbacks = [f for f in ui if release[0] <= f[0] < release[0] + 50]
                for key, frame in zip(("up_first", "up_second"), callbacks):
                    windows.setdefault(key, []).append(frame)
        if sample["Comparison"] in ("r6-recovery", *SIX_PAIR):
            extra["client"] = client_metrics(sample, ups, ui)
        first_play = next(up[0] + lag for up, lag in zip(ups, recoveries) if lag is not None)
        extra.update(first_up_to_first_play_ms=first_play - ups[0][0],
                     first_gap_ms=ups[1][0] - ups[0][0],
                     first_pair_play_count=sum(x is not None for x in recoveries[:2]))
    return dict(pair=sample["Round"], end_hz=trace["RefreshHz"], rendered=trace["Rendered"],
                dropped=trace["Dropped"], release_to_frame_ms=frames, release_to_play_ms=recoveries,
                release_to_commit_ms=commits, targets_ms=targets, error_ms=errors,
                early_by_step=before_press, before_next_down_play=early_play, before_next_down_frame=early_frame,
                buffer_to_ready_ms=durations, buffering_sum_ms=sum(durations),
                ui=frame_stats(ui), spike=frame_stats(sum(spikes, [])),
                pre_threshold_drags_with_frames=sum(bool(group) for group in pre_threshold),
                affected_drags=sum(any(ns > deadline for _, ns, deadline in group) for group in spikes),
                over_after_buffer_ms=late, long_buffer_callbacks=wakeups,
                host=transport(sample["Requests"], followup), **extra)


def summarize(samples, version):
    windows = {}
    runs = sorted([analyze(s, windows) for s in samples if s["Version"] == version], key=lambda r: r["pair"])
    count = 6 if samples[0]["Comparison"] in SIX_PAIR else 3
    if [r["pair"] for r in runs] != list(range(1, count + 1)):
        raise ValueError(f"expected {count} complete pairs")
    errors = [x for run in runs for x in run["error_ms"]]
    aggregate = {}
    if samples[0]["Comparison"] in SIX_PAIR:
        aggregate["buffering_p50_ms"] = rank([r["buffering_sum_ms"] for r in runs], .5)
    if samples[0]["Comparison"] in ("r6-recovery", *SIX_PAIR):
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


def write_steps(study, comparison):
    """Leave unmatched telemetry blank. Zero is an actual measured value."""
    writer = csv.writer(sys.stdout, lineterminator="\n")
    extra = comparison != "r6-reuse"
    writer.writerow(("version", "pair", "gesture", "target_ms", "error_ms", "commit_ms", "open_ms",
                     "frame_ms", "play_ms", "closing_ms", "offset", "network_B", "replay_B",
                     "matched_host_B", "host_minus_read_B") + (("before_next_press_or_end", "read_before_drag_B") if extra else ()))
    for key, version in zip(("before", "after"), SIX_PAIR[comparison]):
        for run in study[key]["runs"]:
            client = run["client"]
            final = dict(open_after_ms=client["final_open_after_ms"], offset=client["final_offset"])
            for i, step in enumerate(client["closed_steps"] + [final]):
                closing = "+".join(str(ms) for index, ms in client["close_ms"] if index == i + 1)
                writer.writerow((version, run["pair"], i + 1, run["targets_ms"][i], run["error_ms"][i],
                                 run["release_to_commit_ms"][i], step["open_after_ms"],
                                 run["release_to_frame_ms"][i], run["release_to_play_ms"][i],
                                 closing, step["offset"], step.get("network"), step.get("reused"),
                                 step.get("host_written"), step.get("host_minus_read")) +
                                ((int(run["early_by_step"][i]), step.get("earlier")) if extra else ()))


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("results", type=Path)
    parser.add_argument("--steps", action="store_true", help="write six-pair step CSV")
    args = parser.parse_args()
    samples = json.loads(args.results.read_text(encoding="utf-8"))
    studies = {s.get("Comparison") for s in samples}
    if not (len(samples) == 12 and len(studies) == 1 and studies.issubset(SIX_PAIR) or
            len(samples) == 6 and studies in ({"r5-r6"}, {"r6-followup"}, {"r6-recovery"})):
        parser.error("expected an archived three-pair study through 1.6.6 or six pairs from 1.6.6 onward")
    if args.steps and not studies.issubset(SIX_PAIR):
        parser.error("--steps needs a six-pair study")
    study = {v: summarize(samples, v) for v in ("before", "after")}
    if args.steps:
        write_steps(study, samples[0]["Comparison"])
    else:
        print(json.dumps(study, indent=2))
