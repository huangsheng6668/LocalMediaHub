package main

import (
	"cmp"
	"fmt"
	"io"
	"slices"
)

func writeRebuffering(w io.Writer, pairs [][2]*summary, versions [2]string) {
	fmt.Fprintln(w, "\n### 恢复播放后再次缓冲")
	fmt.Fprintln(w, "\n从准确提交后目标附近的首次播放回调观察到下次松手，末次到采集结束。期间再次进入 BUFFERING 即计一次。分母只含有播放回调且观察时间大于零的定位。")
	fmt.Fprintln(w, "\n按手机时间匹配从本次松手至首次播放回调（含两端）的获准记录，允许早于提交回调，目标须与实际提交位置毫秒值相同。同次定位多次获准只匹配一次恢复。缺少记录或分母为零时显示“—”。未获准或未匹配到恢复时，无法判断提前播放的风险。短窗口也无法验证长期稳定性。")
	fmt.Fprintln(w, "\n| 版本 | 再次缓冲 / 可观察定位 | 观察时长中位毫秒 | 提前获准次数 | 匹配到恢复的定位数 | 匹配后再次缓冲 / 可观察匹配数 |\n|---|---:|---:|---:|---:|---:|")
	for side, version := range versions {
		var windows []int64
		var grants int64
		var stalls, matched, observed, earlyStalls int
		complete := true
		for _, pair := range pairs {
			m := pair[side]
			if m.EarlyStartCount == nil {
				complete = false
			} else {
				grants += *m.EarlyStartCount
			}
			for _, g := range m.Gestures {
				if g.earlyMatched {
					matched++
				}
				if g.observedMS <= 0 {
					continue
				}
				windows = append(windows, g.observedMS)
				if g.rebuffered {
					stalls++
				}
				if g.earlyMatched {
					observed++
					if g.rebuffered {
						earlyStalls++
					}
				}
			}
		}
		ratio, duration := "—", "—"
		if len(windows) > 0 {
			slices.Sort(windows)
			ratio = fmt.Sprintf("%d/%d", stalls, len(windows))
			duration = fmt.Sprint(percentile(windows, .5))
		}
		total, hits, earlyRatio := "—", "—", "—"
		if complete {
			total, hits = fmt.Sprint(grants), fmt.Sprint(matched)
			if observed > 0 {
				earlyRatio = fmt.Sprintf("%d/%d", earlyStalls, observed)
			}
		}
		fmt.Fprintf(w, "| %s | %s | %s | %s | %s | %s |\n", version, ratio, duration, total, hits, earlyRatio)
	}
}

func writeEarlyRecovery(w io.Writer, pairs [][2]*summary, versions [2]string) {
	fmt.Fprintln(w, "\n### 第 1、3 次松手后能否赶在下次按下前恢复")
	fmt.Fprintln(w, "\n只计双方都记录了下次按下的配对。每次按实际按下时刻截断，同毫秒的回调归入按下后。恢复含按下时仍连续播放且位置已前进的情况。最后一列统计按下前未恢复、到下次松手前才收到播放回调的次数。")
	fmt.Fprintln(w, "\n| 第几次 | 版本 | 配对数 | 至下次按下中位毫秒 | 按下前首帧 | 按下前 READY | 按下前恢复 | 其中持续 | 按下后才恢复 |\n|---:|---|---:|---:|---:|---:|---:|---:|---:|")
	for _, n := range []int{1, 3} {
		for side, version := range versions {
			var windows []int64
			var frame, ready, restored, continuous, later int
			for _, p := range pairs {
				g := p[side].Gestures[n-1]
				if g.untilDownMS <= 0 || p[1-side].Gestures[n-1].untilDownMS <= 0 {
					continue
				}
				windows = append(windows, g.untilDownMS)
				early := func(ms *int64) bool { return ms != nil && *ms < g.untilDownMS }
				if early(g.beforeDown.FrameMS) {
					frame++
				}
				if early(g.beforeDown.ReadyMS) {
					ready++
				}
				if g.advancing {
					continuous++
				}
				if early(g.beforeDown.PlayingMS) || g.advancing {
					restored++
				} else if g.PlayingMS != nil {
					later++
				}
			}
			if len(windows) == 0 {
				fmt.Fprintf(w, "| %d | %s | 0 | — | — | — | — | — | — |\n", n, version)
				continue
			}
			slices.Sort(windows)
			fmt.Fprintf(w, "| %d | %s | %d | %d | %d | %d | %d | %d | %d |\n", n, version, len(windows), percentile(windows, .5), frame, ready, restored, continuous, later)
		}
	}
}

// summarize has already validated all event and frame tuples.
func releaseTimes(t trace) []int64 {
	var releases []int64
	for _, e := range t.Events {
		if e[1] == "drag-up" {
			at, _ := integer(e[0])
			releases = append(releases, at)
		}
	}
	return releases
}

// Keep the first two callbacks in [0,50) by order, and every valid callback
// in the two disjoint halves of [0,100), including equal timestamps.
func releaseFrames(t trace) (first, halves [2]frameSummary) {
	releases := releaseTimes(t)
	j := 0
	for i, at := range releases {
		end := at + 100
		if i+1 < len(releases) {
			end = min(end, releases[i+1])
		}
		n := 0
		for j < len(t.Frames) && t.Frames[j][0] < end {
			f := t.Frames[j]
			j++
			if f[0] < at || f[1] <= 0 {
				continue
			}
			if f[0] >= at+50 {
				halves[1].add(f[1], f[2])
				continue
			}
			halves[0].add(f[1], f[2])
			if n < len(first) {
				first[n].add(f[1], f[2])
				n++
			}
		}
	}
	return first, halves
}

func (f frameSummary) budgetRatio() string {
	if f.WithBudget == 0 {
		return "—"
	}
	return fmt.Sprintf("%d/%d（%.2f%%）", f.OverBudget, f.WithBudget, 100*float64(f.OverBudget)/float64(f.WithBudget))
}

func writeReleaseFrames(w io.Writer, pairs [][2]*summary, versions [2]string) {
	var frames [2][2]frameSummary
	var windows [2][3]frameSummary
	var ups int
	for _, p := range pairs {
		if p[0].detail.missing != 0 || p[1].detail.missing != 0 {
			continue
		}
		ups += p[0].Releases
		for side, m := range p {
			for i, f := range m.detail.release {
				frames[side][i].merge(f)
			}
			for i, f := range m.detail.releaseHalves {
				windows[side][i].merge(f)
				windows[side][2].merge(f)
			}
		}
	}
	fmt.Fprintln(w, "\n### 松手后 50 毫秒内的 UI 回调")
	fmt.Fprintln(w, "\n按手机回调时间，取松手后 [0, 50) 毫秒内、下次松手前的前两个有效回调。任一版全程有漏记时跳过该配对。每版分别统计实际收到的整帧耗时，无法据此判断手势处理或视频解码耗时。超期仅统计有系统期限的帧。")
	if ups == 0 {
		fmt.Fprintln(w, "\n没有双方均无漏记的配对。")
		return
	}
	fmt.Fprintln(w, "\n| 回调 | 版本 | 样本 / 松手 | P50 毫秒 | P95 毫秒 | P99 毫秒 | 最长毫秒 | 超期 / 有期限 |\n|---|---|---:|---:|---:|---:|---:|---:|")
	for i := range frames[0] {
		for side, version := range versions {
			f := frames[side][i]
			f.finish()
			fmt.Fprintf(w, "| 第 %d 个 | %s | %d/%d |", i+1, version, f.Frames, ups)
			if f.Frames == 0 {
				fmt.Fprintln(w, " — | — | — | — | — |")
				continue
			}
			fmt.Fprintf(w, " %.3f | %.3f | %.3f | %.3f | %s |\n", f.P50MS, f.P95MS, f.P99MS, f.MaxMS, f.budgetRatio())
		}
	}
	fmt.Fprintln(w, "\n### 松手后 100 毫秒内的全部 UI 回调")
	fmt.Fprintln(w, "\n沿用上表的配对、时间和期限规则。每个窗口汇总全部有效回调，包括前两个之后的帧。完整窗口的 P95 由两个半窗的帧合并计算。")
	fmt.Fprintln(w, "\n| 松手后（毫秒） | 版本 | 帧数 | 超期 / 有期限 | P95 毫秒 | 最长毫秒 |\n|---|---|---:|---:|---:|---:|")
	for i, label := range []string{"[0, 50)", "[50, 100)", "[0, 100)"} {
		for side, version := range versions {
			f := windows[side][i]
			f.finish()
			fmt.Fprintf(w, "| %s | %s | %d | %s |", label, version, f.Frames, f.budgetRatio())
			if f.Frames == 0 {
				fmt.Fprintln(w, " — | — |")
			} else {
				fmt.Fprintf(w, " %.3f | %.3f |\n", f.P95MS, f.MaxMS)
			}
		}
	}
}

func writeGestureTails(w io.Writer, pairs [][2]*summary, versions [2]string) {
	fmt.Fprintln(w, "\n### 关键定位的播放恢复时延")
	fmt.Fprintln(w, "\n同一轮、同一次松手两版都有播放回调才计入。按松手到回调的毫秒数比较，耗时较短的一版获胜。P95 取最近秩，少于 20 对时等于最大值。")
	fmt.Fprintf(w, "\n| 第几次 | 配对数 | %s P95 毫秒 | %s P95 毫秒 | %s 胜 | 平 | %s 胜 |\n|---:|---:|---:|---:|---:|---:|---:|\n", versions[0], versions[1], versions[0], versions[1])
	for _, n := range []int{2, 6, 7, 8} {
		var before, after []int64
		var beforeWins, afterWins int
		for _, p := range pairs {
			a, b := p[0].Gestures[n-1].PlayingMS, p[1].Gestures[n-1].PlayingMS
			if a == nil || b == nil {
				continue
			}
			before, after = append(before, *a), append(after, *b)
			if *a < *b {
				beforeWins++
			} else if *a > *b {
				afterWins++
			}
		}
		if len(before) == 0 {
			fmt.Fprintf(w, "| %d | 0 | — | — | — | — | — |\n", n)
			continue
		}
		slices.Sort(before)
		slices.Sort(after)
		fmt.Fprintf(w, "| %d | %d | %d | %d | %d | %d | %d |\n", n, len(before), percentile(before, .95), percentile(after, .95), beforeWins, len(before)-beforeWins-afterWins, afterWins)
	}
}

type releaseBytes struct {
	clientBytes
	reread int64
	prior  bool
}

// SourceReads are [open time, first byte, upstream bytes, replay bytes].
// Only the suffix after replay represents data read from the network.
func networkSpan(read []int64) [2]int64 {
	start := read[1] + read[3]
	return [2]int64{start, start + read[2]}
}

// Attribute by phone open time only. Multiple closed reads in a window may
// include retries. Missing records (especially the final seek) are not hits.
func releaseReads(t trace) (out [10]releaseBytes) {
	if len(t.SourceReads) == 0 {
		return
	}
	releases := releaseTimes(t)
	if len(releases) != len(out) {
		return
	}
	var prior [][2]int64
	for _, read := range t.SourceReads {
		if read[0] < frameStartMS && read[2] > 0 {
			prior = append(prior, networkSpan(read))
		}
	}
	slices.SortFunc(prior, func(a, b [2]int64) int { return cmp.Compare(a[0], b[0]) })
	for i, at := range releases {
		out[i].prior = len(prior) > 0
		end := int64(frameEndMS)
		if i+1 < len(releases) {
			end = min(end, releases[i+1])
		}
		for _, read := range t.SourceReads {
			if read[0] >= max(at, int64(frameStartMS)) && read[0] < end {
				out[i].reused += float64(read[3])
				out[i].total += float64(read[2]) + float64(read[3])
				// Advance through the sorted union so overlapping old
				// retries cannot inflate the overlap for this transfer.
				span := networkSpan(read)
				for _, p := range prior {
					out[i].reread += max(0, min(span[1], p[1])-max(span[0], p[0]))
					span[0] = max(span[0], p[1])
				}
			}
		}
	}
	return
}

func writeReleaseReads(w io.Writer, pairs [][2]*summary, versions [2]string) {
	fmt.Fprintln(w, "\n### 逐次松手后的客户端读取")
	fmt.Fprintln(w, "\n按手机打开时间分组，从松手到下次松手前，范围限于交互窗口。只累计双方都记录到非零读取的配对，包含同一窗口内已关闭的重试。未关闭的区间没有计数，空缺不可当作零回源。")
	fmt.Fprintln(w, "\n重读只算本次网络读取中，与第 18 秒前打开的原画请求已从网络读取的文件区间重叠的字节。早期区间先去重，本次每笔网络读取单独计数。任一配对缺少早期记录时该列留空。")
	fmt.Fprintln(w, "\n| 第几次 | 配对数 | 版本 | 网络读取（B） | 内存复用（B） | 有网络读取的组数 | 其中重读（B） |\n|---:|---:|---|---:|---:|---:|---:|")
	for i := range pairs[0][0].detail.reads {
		var matched int
		var pooled [2]clientBytes
		var fetched [2]int
		var reread [2]int64
		known := true
		for _, pair := range pairs {
			if pair[0].detail.reads[i].total <= 0 || pair[1].detail.reads[i].total <= 0 {
				continue
			}
			matched++
			for side, m := range pair {
				b := m.detail.reads[i]
				pooled[side].total += b.total
				pooled[side].reused += b.reused
				known = known && b.prior
				reread[side] += b.reread
				if b.total > b.reused {
					fetched[side]++
				}
			}
		}
		if matched == 0 {
			fmt.Fprintf(w, "| %d | 0 | — | — | — | — | — |\n", i+1)
			continue
		}
		for side, b := range pooled {
			overlap := "—"
			if known {
				overlap = fmt.Sprint(reread[side])
			}
			fmt.Fprintf(w, "| %d | %d | %s | %.0f | %.0f | %d | %s |\n", i+1, matched, versions[side], b.total-b.reused, b.reused, fetched[side], overlap)
		}
	}
}
