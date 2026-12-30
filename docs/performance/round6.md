# Android 连续拖动与手势起始帧（第六轮）

## 真机复测已完成

[第五轮与第六轮真机复盘及 1.6.5 后续优化](round6-device.md)使用三组配对记录。末次松手到播放从 1,032 降至 223 ms，按下后 240–400 ms 的 UI 帧 P95 从 28.700 降至 15.734 ms。真机故障续传后的新增 Range 仍为每组 10 次。前两次拖动的等待和缓冲提示附近的慢帧仍需改善。

## 第六轮受控对照

第六轮 1.6.4（19）重点减少重复取数和浮层布局。下表来自受控测试，以下数据单独衡量读取和布局成本。

| 10 次交替定位的受控负载 | 第五轮对照 | 第六轮 | 变化 |
|---|---:|---:|---:|
| HTTP Range 请求次数 | 10 | 3 | −70.0% |
| 从网络读到的正文 | 3,440 KiB | 752 KiB | −78.1% |
| 末次读满 416 KiB | 1,075.1 ms | 343.0 ms | −68.1% |
| 10 次读取耗时之和 | 9,088.6 ms | 2,126.2 ms | −76.6% |
| 首次未命中读满 336 KiB | 882.0 ms | 866.7 ms | 两版都需回源 |
| 挂载后浮层内容测量次数 | 100 | 0 | 减少 100 次 |

**固定字节负载的末次读取时间缩短约 732 ms。** 两个位置各取一次 336 KiB，随后七次都能从已有数据满足，最后一次再请求缺少的 80 KiB。第六轮的三次请求均实际访问网络。两版每轮交付给播放器的 3,440 KiB 完全相同，均逐字节通过校验。

网络指标取三组中位数。末次读取的三对观测值分别为 1,056.3 → 322.7、1,075.1 → 358.0、1,090.4 → 343.0 ms。三组数量有限，首次未命中只有十几毫秒的差异，无法据此判断冷启动改善。浮层数据来自单独的布局测试。[逐次读取与布局统计](round6/seek-workloads.json)保留原始读数，readUs 为微秒。

## 负载与边界

[读取测试](../../android/app/src/test/java/com/juziss/localmediahub/performance/SeekRangeWorkloadTest.kt)在同一 JVM 使用 Media3、OkHttp 和回环 HTTP 206 服务。对照为从 ceae000 提取的原有网络层，实验组为包装同一网络层的生产数据源。三组成对测试交替先后。使用工具包的 84 秒合成片，响应前延迟 180 ms，每 33 ms 最多写 16 KiB。通过 TransferListener 统计播放器实际从网络读到的正文，不含 HTTP 头、套接字预取或中途关闭时已在途的字节。

按真机记录，在 8,451,055 与 11,656,797 两个字节位置交替发起共十次开放区间读取，分别对应 42 秒、58 秒关键帧。前九次各读 336 KiB 后关闭，最后一次读 416 KiB，强制覆盖已读前缀以外的续传。每一步逐字节比对原片，计时从 open 到读满指定字节，校验和关闭耗时不计。各次按固定读取量依次执行，未模拟手指的 900 ms 间隔。

这组测试隔离重复读取的潜在收益。若播放器提前恢复播放，之后的手势可能落到其他关键帧。预读、解码、同一位置被重访的频率和手势间隔都会改变实际命中率。全新位置仍需回源。

[浮层测试](../../android/app/src/test/java/com/juziss/localmediahub/performance/SeekIndicatorTest.kt)在 Robolectric 中对照第五轮可视子树测试夹具与第六轮生产组件，初次挂载后开始计数。每次拖动依次显示 8 到 16 秒共九档偏移，再隐藏，共 90 次变更与 10 次隐藏。第五轮在 Text 节点记录 100 次测量，onTextLayout 也触发 100 次。第六轮常驻节点在此期间没有重新测量。绘制时仍进行文本宽度计算和绘制，结果不代表零绘制开销或 GPU 耗时。

## 实现与取舍

- [手势](../../android/app/src/main/java/com/juziss/localmediahub/ui/component/PlayerGestureDetector.kt)以按下时的播放位置为准，松手直接提交，取消、零偏移和已在目标位置时跳过。去掉上一笔手势遗留的目标，避免覆盖控制条或媒体会话发出的新定位。保留精确 seek，不增加固定等待。
- [原画取数](../../android/app/src/main/java/com/juziss/localmediahub/ui/screen/SeekRangeDataSource.kt)只在一个 Media3 数据源中按 64 KiB 分块保留最近两个区间开头，单区间最多 1.5 MiB，合计最多 3 MiB 视频数据。12 秒后重新打开不再命中，不持久化。已收到的部分可直接重放，读到缺口才按精确偏移续传。服务器或令牌变更通过 mediaVersion 区分，不保存凭证副本。
- 仅复用带 Last-Modified、有效 Content-Range 和已知总长的原画开放区间 206 响应。跳过重定向、压缩、禁止缓存响应、本地文件和 HLS。续读带 If-Unmodified-Since 并校验修改时间和长度。该时间只有秒级精度，无法区分同秒内同大小的原地改写。纯内存命中期间也不会主动探测文件变化。
- [加载策略](../../android/app/src/main/java/com/juziss/localmediahub/ui/screen/SeekLoadControl.kt)在 1.5 秒内再次拖动定位时，对已有至少 2.5 秒可播放内容的直连流暂缓进一步预读，最长 1.2 秒，倍速时相应增加所需缓冲。单次定位和缓冲不足时沿用原策略。10–45 秒前向目标、15 秒后向缓冲和 250/500 ms 起播与再缓冲阈值保留。
- [定位提示](../../android/app/src/main/java/com/juziss/localmediahub/ui/screen/SeekIndicator.kt)在挂载时准备图标和字体度量，常驻节点仅在绘制及无障碍语义中读取拖动状态。去掉淡入淡出，保留方向、时间、正负偏移和窄屏缩放。首次准备成本前移，需同时关注真机首帧。

## 复现受控对照

先按[工具说明](../../tools/perf/device/README.md)构建 ZIP，或将其解压目录中的 movie.mp4 指定给 LMH_SEEK_VIDEO。复现本页的 1.6.4 数据时，请在 5cc492a 的仓库根目录执行以下命令。未设置该变量时，单测使用快速生成的字节流，仅校验正确性和请求数，汇总程序拒绝把它计为限速样本。

```sh
export LMH_SEEK_VIDEO="$PWD/.cache/r6/device-kit/movie.mp4"
(cd android && bash gradlew :app:testDebugUnitTest --rerun --tests '*SeekRangeWorkloadTest' --tests '*SeekIndicatorTest')
python3 tools/perf/android-seek.py
(cd tools/perf/device && go test -race ./... && go vet ./...)
```

## 交付验证

- 第五轮取自 `ceae000`，第六轮播放器取自 `8d4032a`。测试包为 arm64-v8a 独立调试包，两个包的签名、包名、版本、采样入口及 ZIP 校验通过。常规应用调试包没有采样入口或手势探针。
- Android `testDebugUnitTest assembleDebug` 通过，共 532 项，0 失败、0 跳过。覆盖取消、旧目标覆盖、跨块偏移、截断、切源、凭证变化、文件替换、缓冲阈值及浮层语义。合成视频 SHA-256 为 `4b50c79b4c1821250b205aa62bfbcc4e57e050d6d08229934551ca8f0b26f1c1`。
- 工具通过 Go race 测试、vet、四个电脑平台的交叉编译及旧真机 JSON 离线复算。Linux 模拟 ADB 跑过一对，检查了 HTTP 206、JSON、中文简报和清理顺序。未在云端执行真机安装、解码或物理屏幕采样。
