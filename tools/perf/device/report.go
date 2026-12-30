package main

import (
	"fmt"
	"io"
	"slices"
)

type measurement struct {
	label, title string
	value        func(*summary) *int64
}

var measurements = []measurement{
	{"first frame", "起播首帧", func(m *summary) *int64 { return m.FirstFrameMS }},
	{"initial seek READY", "单次定位到 READY", func(m *summary) *int64 { return m.SeekReadyMS }},
	{"last release->commit", "松手到提交", func(m *summary) *int64 { return m.LastCommitMS }},
	{"release->frame", "松手到首帧", func(m *summary) *int64 { return m.FromRelease.FrameMS }},
	{"release->READY", "松手到 READY", func(m *summary) *int64 { return m.FromRelease.ReadyMS }},
	{"release->playing", "松手到播放", func(m *summary) *int64 { return m.FromRelease.PlayingMS }},
	{"commit->frame", "提交到首帧", func(m *summary) *int64 { return m.FromApplied.FrameMS }},
	{"commit->READY", "提交到 READY", func(m *summary) *int64 { return m.FromApplied.ReadyMS }},
	{"commit->playing", "提交到播放", func(m *summary) *int64 { return m.FromApplied.PlayingMS }},
	{"host later Ranges", "恢复后新增 Range（次）", func(m *summary) *int64 { return m.LaterRanges }},
	{"host repeat Ranges", "其中重复 Range（次）", func(m *summary) *int64 { return m.RepeatedRanges }},
}

// Restrict both medians to the same observed rounds, independently per row.
func (m measurement) medians(pairs [][2]*summary) (int64, int64, int) {
	var before, after []int64
	for _, p := range pairs {
		a, b := m.value(p[0]), m.value(p[1])
		if a != nil && b != nil {
			before = append(before, *a)
			after = append(after, *b)
		}
	}
	slices.Sort(before)
	slices.Sort(after)
	return percentile(before, .5), percentile(after, .5), len(before)
}

func writeBrief(w io.Writer, runs [2]map[int]*summary, pairs [][2]*summary) {
	versions := [2]string{"第五轮", "第六轮"}
	fmt.Fprintln(w, "# Android 同机播放对比")
	fmt.Fprintf(w, "\n**有效配对 %d / %d 组**。同组两版都需完成起播、单次定位、10 次准确拖动和末次播放，记录有效交互帧与尖峰帧，且无播放器错误。\n\n", len(pairs), max(len(runs[0]), len(runs[1])))
	fmt.Fprintln(w, "| 版本 | 测量次数 | 失败或缺项 | 播放器错误次数 | 末次持续播放次数 | 命中目标 / 松手 |\n|---|---:|---:|---:|---:|---:|")
	for side, group := range runs {
		var failed, errors, continuous, hits, ups int
		for _, m := range group {
			if !m.complete() || m.Spike.Frames == 0 {
				failed++
			}
			if m.ContinuousPlaying {
				continuous++
			}
			errors += m.Errors
			hits += m.TargetHits
			ups += m.Releases
		}
		fmt.Fprintf(w, "| %s | %d | %d | %d | %d | %d / %d |\n", versions[side], len(group), failed, errors, continuous, hits, ups)
	}
	fmt.Fprintln(w, "\n## 播放与请求\n\n定位落点容差为 ±100 毫秒。连续拖动取最后一次。每行仅使用双方均有记录的配对，按最近秩取中位数。差值为第六轮减第五轮，时间单位为毫秒。")
	fmt.Fprintln(w, "\n| 指标 | 配对数 | 第五轮 | 第六轮 | 差值 |\n|---|---:|---:|---:|---:|")
	for _, m := range measurements {
		a, b, n := m.medians(pairs)
		if n == 0 {
			fmt.Fprintf(w, "| %s | 0 | — | — | — |\n", m.title)
			continue
		}
		fmt.Fprintf(w, "| %s | %d | %d | %d | %+d |\n", m.title, n, a, b, b-a)
	}
	fmt.Fprintln(w, "\n持续播放表示提交后始终保持就绪和播放状态且位置继续前进。没有回调时用“—”表示缺少配对数据。Range 仅按电脑时间统计，排除故障结束后的首个请求。")
	fmt.Fprintln(w, "\n## 交互帧\n\n合并有效配对的 UI 帧。交互窗口为第 18 至 27 秒，尖峰窗口为每次拖动开始后 240 至 400 毫秒，均不含右端点。超预算按逐帧期限计算，缺失时按刷新周期估算。")
	if len(pairs) == 0 {
		fmt.Fprintln(w, "\n没有有效配对，无法比较。")
		return
	}
	fmt.Fprintln(w, "\n| 窗口 | 版本 | 帧数 | P95 毫秒 | P99 毫秒 | 最长毫秒 | 超预算 |\n|---|---|---:|---:|---:|---:|---:|")
	for side, version := range versions {
		var ui, spike frameSummary
		for _, p := range pairs {
			ui.merge(p[side].frameSummary)
			spike.merge(p[side].Spike)
		}
		for i, f := range []frameSummary{ui, spike} {
			f.finish()
			ratio := "—"
			if f.WithBudget > 0 {
				ratio = fmt.Sprintf("%d/%d（%.2f%%）", f.OverBudget, f.WithBudget, 100*float64(f.OverBudget)/float64(f.WithBudget))
			}
			fmt.Fprintf(w, "| %s | %s | %d | %.3f | %.3f | %.3f | %s |\n", []string{"交互", "尖峰"}[i], version, f.Frames, f.P95MS, f.P99MS, f.MaxMS, ratio)
		}
	}
}
