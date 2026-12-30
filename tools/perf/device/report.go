package main

import (
	"cmp"
	"fmt"
	"io"
	"slices"
	"strings"
)

type measurement struct {
	label, title string
	value        func(*summary) *int64
}

var measurements = []measurement{
	{"first frame", "起播首帧", func(m *summary) *int64 { return m.FirstFrameMS }},
	{"initial seek READY", "单次定位到 READY", func(m *summary) *int64 { return m.SeekReadyMS }},
	{"first UI buffer", "交互期首段缓冲", func(m *summary) *int64 { return m.FirstBufferMS }},
	{"second UI buffer", "交互期第二段缓冲", func(m *summary) *int64 { return m.SecondBufferMS }},
	{"first two buffers", "交互期前两段缓冲合计", func(m *summary) *int64 { return m.FirstTwoBufferMS }},
	{"total UI buffering", "交互期累计缓冲", func(m *summary) *int64 { return m.BufferSumMS }},
	{"max release dispatch", "本轮最长松手分发耗时", func(m *summary) *int64 { return m.MaxDispatchMS }},
	{"early starts", "有条件提前起播获准次数", func(m *summary) *int64 { return m.EarlyStartCount }},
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
	if len(pairs[0][0].Gestures) == 10 {
		writeEarlyRecovery(w, pairs, versions)
		writeGestureTails(w, pairs, versions)
		writeReleaseFrames(w, pairs, versions)
		writeRounds(w, pairs, versions)
	}
}

type roundDetail struct {
	round, missing int
	badge          frameSummary
	release        [2]frameSummary
	reads          [10]releaseBytes
	diagnostics    bool
	closes         []int64
	interruptions  int
}

// Both timestamps use elapsedRealtime. A callback carries no draw ID.
// The probe reports loss only for the full run, so we cannot locate gaps.
func describeRound(round int, t trace) roundDetail {
	d := roundDetail{round: round, missing: t.Missing}
	d.diagnostics = len(t.RangeEvents) > 0
	d.reads = releaseReads(t)
	var start, offset int64
	for _, event := range t.RangeEvents {
		at, position, code := event[0], event[1], event[3]
		switch code {
		case -3:
			start, offset = at, position
		case -4:
			if start >= frameStartMS && start < frameEndMS && start <= at && offset == position {
				d.closes = append(d.closes, at-start)
			}
			start = 0
		case -1:
			if at >= frameStartMS && at < frameEndMS {
				d.interruptions++
			}
		}
	}
	if t.Missing != 0 {
		return d
	}
	d.release = releaseFrames(t)
	j := 0
	for i, at := range t.BadgeDrawMS {
		if at < frameStartMS || at >= frameEndMS {
			continue
		}
		until := int64(frameEndMS)
		if i+1 < len(t.BadgeDrawMS) {
			until = min(until, t.BadgeDrawMS[i+1])
		}
		for j < len(t.Frames) && (t.Frames[j][0] < at || t.Frames[j][1] <= 0) {
			j++
		}
		if j < len(t.Frames) && t.Frames[j][0] < until {
			d.badge.add(t.Frames[j][1], t.Frames[j][2])
			j++
		}
	}
	return d
}

type clientBytes struct{ reused, total float64 }

func (m *summary) clientBytes() clientBytes {
	if m.NetworkBytes == nil || m.ReplayBytes == nil {
		return clientBytes{}
	}
	r := float64(*m.ReplayBytes)
	return clientBytes{r, r + float64(*m.NetworkBytes)}
}

func (b clientBytes) rate() string {
	if b.total <= 0 {
		return "—"
	}
	return fmt.Sprintf("%.2f%%", 100*b.reused/b.total)
}

func writeRounds(w io.Writer, pairs [][2]*summary, versions [2]string) {
	pairs = slices.Clone(pairs)
	slices.SortFunc(pairs, func(a, b [2]*summary) int { return cmp.Compare(a[0].detail.round, b[0].detail.round) })
	fmt.Fprintln(w, "\n### 逐轮查看关键拖动")
	fmt.Fprintln(w, "\n编号列为对应次松手至播放回调的毫秒数。“持续”表示没有新的播放回调且播放未中断。“—”表示窗口内未观察到恢复或缺少相应数据。累计缓冲从交互期内每次进入缓冲算到恢复就绪，可能跨过多次松手。")
	fmt.Fprintln(w, "\n| 轮次 | 版本 | #2 | #6 | #7 | #8 | #9 | #10 | 累计缓冲（毫秒） | 客户端复用率 |\n|---:|---|---:|---:|---:|---:|---:|---:|---:|---:|")
	var pooled [2]clientBytes
	var matched int
	var badges bool
	for _, p := range pairs {
		reads := [2]clientBytes{p[0].clientBytes(), p[1].clientBytes()}
		if reads[0].total > 0 && reads[1].total > 0 {
			matched++
			for i, b := range reads {
				pooled[i].reused += b.reused
				pooled[i].total += b.total
			}
		}
		for i, m := range p {
			badges = badges || m.InteractiveDraws != nil
			fmt.Fprintf(w, "| %d | %s |", m.detail.round, versions[i])
			for _, n := range []int{2, 6, 7, 8, 9, 10} {
				g := m.Gestures[n-1]
				switch {
				case g.PlayingMS != nil:
					fmt.Fprintf(w, " %d |", *g.PlayingMS)
				case g.Continuous:
					fmt.Fprint(w, " 持续 |")
				default:
					fmt.Fprint(w, " — |")
				}
			}
			buffer := "—"
			if m.BufferSumMS != nil {
				buffer = fmt.Sprint(*m.BufferSumMS)
			}
			fmt.Fprintf(w, " %s | %s |\n", buffer, reads[i].rate())
		}
	}
	fmt.Fprintln(w, "\n客户端复用率 = 内存复用字节 ÷（网络读取字节 + 内存复用字节）。只计手机在第 18 至 27 秒内打开且采集结束前已关闭的原画区间，右端点除外。未采样或总字节为零时显示“—”。这个比例不能直接换算成流量节省量。")
	if matched > 0 {
		fmt.Fprintf(w, "\n按双方都有读取的 %d 组汇总字节，%s 复用率为 %s，%s 为 %s。\n", matched, versions[0], pooled[0].rate(), versions[1], pooled[1].rate())
		writeReleaseReads(w, pairs, versions)
	}
	if badges {
		writeBadgeFrames(w, pairs, versions)
	}
	var header bool
	for _, p := range pairs {
		for side, m := range p {
			d := m.detail
			if !d.diagnostics {
				continue
			}
			if !header {
				fmt.Fprintln(w, "\n### 交互期原画请求关闭与中断")
				fmt.Fprintln(w, "\n按手机时钟统计交互窗口内开始并记录到结束的上游关闭操作，耗时按发生顺序列出。中断计数仅含打开请求时观测到的中断异常，无法确定是否由手势触发。")
				fmt.Fprintln(w, "\n| 轮次 | 版本 | 关闭耗时（毫秒） | 打开中断（次） |\n|---:|---|---|---:|")
				header = true
			}
			closes := "—"
			if len(d.closes) != 0 {
				closes = fmt.Sprint(d.closes)
			}
			fmt.Fprintf(w, "| %d | %s | %s | %d |\n", d.round, versions[side], closes, d.interruptions)
		}
	}
}

func writeBadgeFrames(w io.Writer, pairs [][2]*summary, versions [2]string) {
	fmt.Fprintln(w, "\n### 交互期缓冲提示绘制后的首个 UI 回调（代理指标）")
	fmt.Fprintln(w, "\n提示首次绘制和回调都须在手机第 18 至 27 秒内，右端点除外。按毫秒时间戳取同毫秒或之后、下一次提示绘制前的首个有效回调。耗时来自该回调报告的整帧，无法确认是否对应提示绘制帧或推断提示开销。")
	fmt.Fprintln(w, "\n超预算只统计有系统期限的帧。全程有回调漏记时无法确定漏记位置，整轮跳过匹配。旧探针未记录提示时显示“—”。")
	fmt.Fprintln(w, "\n| 轮次 | 版本 | 回调匹配 / 提示 | 整帧耗时（毫秒，按出现顺序） | 超预算 / 有期限 |\n|---:|---|---:|---|---:|")
	for _, p := range pairs {
		for side, m := range p {
			d := m.detail
			match, duration, over := "—", "—", "—"
			if m.InteractiveDraws != nil {
				switch {
				case *m.InteractiveDraws == 0:
					match = "无提示"
				case d.missing > 0:
					match = fmt.Sprintf("跳过（全程漏记 %d 次）", d.missing)
				default:
					match = fmt.Sprintf("%d/%d", len(d.badge.times), *m.InteractiveDraws)
				}
			}
			if len(d.badge.times) > 0 {
				var times []string
				for _, ns := range d.badge.times {
					times = append(times, fmt.Sprintf("%.3f", millis(ns)))
				}
				duration = strings.Join(times, "、")
			}
			if d.badge.WithBudget > 0 {
				over = fmt.Sprintf("%d/%d", d.badge.OverBudget, d.badge.WithBudget)
			}
			fmt.Fprintf(w, "| %d | %s | %s | %s | %s |\n", d.round, versions[side], match, duration, over)
		}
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
	fmt.Fprintln(w, "\n松手分发从触摸松手事件发出计至返回。提前起播获准仅表示加载策略放行，实际恢复见播放回调。持续播放表示提交后始终保持就绪和播放状态且位置继续前进。没有回调时用“—”表示缺少配对数据。缓冲提示按每次首次实际绘制计数，旧记录未采样时显示“—”。")
	fmt.Fprintln(w, "\n请求和写出字节按电脑时间统计，排除故障结束后的首个续传请求。未结束请求仅计导出时已写出的部分。旧记录未保留在途字节时不比较写出量。")
	fmt.Fprintln(w, "\n缓冲从交互期内的 BUFFERING 计至 READY，可能跨多次定位。前两段合计先在每轮内相加，再取配对中位数。少于两段时该轮合计留空。原画区间仅含已关闭的有效读取，电脑端写出量包含未结束请求的快照。两者相减无法得到浪费的流量。")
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
