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
	{"first UI buffer", "交互期首段缓冲", func(m *summary) *int64 { return m.FirstBufferMS }},
	{"total UI buffering", "交互期累计缓冲", func(m *summary) *int64 { return m.BufferSumMS }},
	{"last release->commit", "松手到提交", func(m *summary) *int64 { return m.LastCommitMS }},
	{"release->frame", "松手到首帧", func(m *summary) *int64 { return m.FromRelease.FrameMS }},
	{"release->READY", "松手到 READY", func(m *summary) *int64 { return m.FromRelease.ReadyMS }},
	{"release->playing", "松手到播放", func(m *summary) *int64 { return m.FromRelease.PlayingMS }},
	{"commit->frame", "提交到首帧", func(m *summary) *int64 { return m.FromApplied.FrameMS }},
	{"commit->READY", "提交到 READY", func(m *summary) *int64 { return m.FromApplied.ReadyMS }},
	{"commit->playing", "提交到播放", func(m *summary) *int64 { return m.FromApplied.PlayingMS }},
	{"host later Ranges", "恢复后新增 Range（次）", func(m *summary) *int64 { return m.LaterRanges }},
	{"host repeat Ranges", "其中重复 Range（次）", func(m *summary) *int64 { return m.RepeatedRanges }},
	{"host bytes written", "续传后已写出（字节）", func(m *summary) *int64 { return m.LaterBytes }},
	{"host open requests", "其中未结束请求（条）", func(m *summary) *int64 { return m.OpenRequests }},
	{"closed sources", "交互期打开且已关闭的原画区间（个）", func(m *summary) *int64 { return m.ClosedSources }},
	{"network delivered", "上述区间从网络读取（字节）", func(m *summary) *int64 { return m.NetworkBytes }},
	{"cache delivered", "上述区间从内存复用（字节）", func(m *summary) *int64 { return m.ReplayBytes }},
	{"badge draws", "缓冲提示实际出现（全程，次）", func(m *summary) *int64 { return m.BadgeDraws }},
	{"badge draws in UI", "其中交互窗口内（次）", func(m *summary) *int64 { return m.InteractiveDraws }},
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

// Every row is a release ordinal within the same set of complete pairs.
// A continuous seek contributes to the rate, but never to callback latency.
func writeGestureTable(w io.Writer, pairs [][2]*summary, versions [2]string) {
	if len(pairs) == 0 || len(pairs[0][0].Gestures) == 0 {
		return
	}
	fmt.Fprintln(w, "\n### 逐次松手恢复")
	fmt.Fprintln(w, "\n恢复率包含持续播放。末次恢复是有效配对的条件，判断整体成功率时请同时查看失败次数。")
	fmt.Fprintln(w, "\n时延从松手起算，只取本版在下一次松手前收到播放回调的样本，末次截至采集结束。括号内为回调样本数，两版可能不同。")
	fmt.Fprintf(w, "\n| 第几次 | %s 恢复率 | 持续 | 中位毫秒（样本） | %s 恢复率 | 持续 | 中位毫秒（样本） |\n|---:|---:|---:|---:|---:|---:|---:|\n", versions[0], versions[1])
	for i := range pairs[0][0].Gestures {
		fmt.Fprintf(w, "| %d |", i+1)
		for side := range versions {
			var callbacks []int64
			continuous := 0
			for _, pair := range pairs {
				g := pair[side].Gestures[i]
				if g.PlayingMS != nil {
					callbacks = append(callbacks, *g.PlayingMS)
				} else if g.Continuous {
					continuous++
				}
			}
			latency := "—"
			if len(callbacks) > 0 {
				slices.Sort(callbacks)
				latency = fmt.Sprintf("%d（%d）", percentile(callbacks, .5), len(callbacks))
			}
			n := len(callbacks) + continuous
			fmt.Fprintf(w, " %d/%d（%.1f%%） | %d | %s |", n, len(pairs), 100*float64(n)/float64(len(pairs)), continuous, latency)
		}
		fmt.Fprintln(w)
	}
}

func writeBrief(w io.Writer, runs [2]map[int]*summary, pairs [][2]*summary, versions [2]string) {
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
	if len(pairs) > 0 {
		fmt.Fprintln(w, "\n逐次恢复仅统计有效配对。从每次准确提交到下一次松手前，末次到采集结束，收到目标附近的播放回调或保持持续播放，均记一次。")
		fmt.Fprintln(w, "\n| 版本 | 恢复播放 / 松手 | 其中持续播放 | 拖动开始时 Hz | 结束时 Hz | 提示出现总次数（交互 / 全程） |\n|---|---:|---:|---:|---:|---:|")
		for side, v := range versions {
			var restored, ups, continuous int
			var drag, end []float64
			var draws, interactive int64
			observed := true
			for _, p := range pairs {
				m := p[side]
				restored += m.GestureRecoveries
				ups += m.Releases
				continuous += m.GestureContinuous
				drag = append(drag, m.dragHz...)
				end = append(end, m.endHz)
				if m.BadgeDraws == nil {
					observed = false
				} else {
					draws += *m.BadgeDraws
					interactive += *m.InteractiveDraws
				}
			}
			badges := "—"
			if observed {
				badges = fmt.Sprintf("%d / %d", interactive, draws)
			}
			fmt.Fprintf(w, "| %s | %d / %d | %d | %s | %s | %s |\n", v, restored, ups, continuous, hzRange(drag), hzRange(end), badges)
		}
		fmt.Fprintln(w, "\n刷新率仅为采样时刻的快照。两版刷新率或绘制帧数不同时，不能单凭超预算比例判断流畅度。")
		writeGestureTable(w, pairs, versions)
	}
	fmt.Fprintf(w, "\n## 播放与请求\n\n定位落点容差为 ±100 毫秒。连续拖动时延取最后一次。每行仅使用双方均有记录的配对，按最近秩取中位数。差值为 %s 减 %s，时间单位为毫秒。\n", versions[1], versions[0])
	fmt.Fprintf(w, "\n| 指标 | 配对数 | %s | %s | 差值 |\n|---|---:|---:|---:|---:|\n", versions[0], versions[1])
	for _, m := range measurements {
		a, b, n := m.medians(pairs)
		if n == 0 {
			fmt.Fprintf(w, "| %s | 0 | — | — | — |\n", m.title)
			continue
		}
		fmt.Fprintf(w, "| %s | %d | %d | %d | %+d |\n", m.title, n, a, b, b-a)
	}
	fmt.Fprintln(w, "\n持续播放表示提交后始终保持就绪和播放状态且位置继续前进。没有回调时用“—”表示缺少配对数据。缓冲提示按每次首次实际绘制计数，旧记录未采样时显示“—”。")
	fmt.Fprintln(w, "\n请求和写出字节按电脑时间统计，排除故障结束后的首个续传请求。未结束请求仅计导出时已写出的部分。旧记录未保留在途字节时不比较写出量。")
	fmt.Fprintln(w, "\n缓冲从交互期内的 BUFFERING 计至 READY，可能跨多次定位。原画区间仅含已关闭的有效读取，电脑端写出量包含未结束请求的快照。两者相减无法得到浪费的流量。")
	fmt.Fprintln(w, "\n## 交互帧\n\n合并有效配对的 UI 帧。交互窗口为第 18 至 27 秒，尖峰窗口为每次拖动开始后 240 至 400 毫秒，缓冲窗口为交互期间进入缓冲后 300 至 450 毫秒（含已恢复的帧）。均不含右端点。超预算按逐帧期限计算，缺失时按刷新周期估算。")
	if len(pairs) == 0 {
		fmt.Fprintln(w, "\n没有有效配对，无法比较。")
		return
	}
	fmt.Fprintln(w, "\n| 窗口 | 版本 | 帧数 | P95 毫秒 | P99 毫秒 | 最长毫秒 | 超预算 |\n|---|---|---:|---:|---:|---:|---:|")
	for side, version := range versions {
		var ui, spike, buffer frameSummary
		for _, p := range pairs {
			ui.merge(p[side].frameSummary)
			spike.merge(p[side].Spike)
			buffer.merge(p[side].BufferWindow)
		}
		for i, f := range []frameSummary{ui, spike, buffer} {
			if len(f.times) == 0 {
				continue
			}
			f.finish()
			ratio := "—"
			if f.WithBudget > 0 {
				ratio = fmt.Sprintf("%d/%d（%.2f%%）", f.OverBudget, f.WithBudget, 100*float64(f.OverBudget)/float64(f.WithBudget))
			}
			fmt.Fprintf(w, "| %s | %s | %d | %.3f | %.3f | %.3f | %s |\n", []string{"交互", "尖峰", "缓冲"}[i], version, f.Frames, f.P95MS, f.P99MS, f.MaxMS, ratio)
		}
	}
}

func hzRange(values []float64) string {
	var lo, hi float64
	for _, v := range values {
		if v <= 0 {
			continue
		}
		if lo == 0 || v < lo {
			lo = v
		}
		hi = max(hi, v)
	}
	if lo == 0 {
		return "—"
	}
	if lo == hi {
		return fmt.Sprintf("%.1f", lo)
	}
	return fmt.Sprintf("%.1f–%.1f", lo, hi)
}
