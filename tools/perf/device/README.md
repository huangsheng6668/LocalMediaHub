# Android 同机对比

每个压缩包包含两个独立调试 APK、84 秒无声合成视频及电脑端程序。第五轮与第六轮包比较 1.6.3 → 1.6.4。后续复测包比较 1.6.4 → 1.6.5。before 为旧版，after 为新版。仅供本地测试，请勿对外分发。无需编译、配置媒体库或另装 FFmpeg。

## 一键运行

1. 完整解压到可写目录。手机需支持 arm64-v8a、Android 8 或以上，USB 调试已授权。电脑需有 Android SDK Platform-Tools，运行 `adb devices` 时手机应为 `device`。工具也会查找 ANDROID_HOME、ANDROID_SDK_ROOT 和 Windows 默认 SDK 目录。
2. 只连接待测手机，解锁并保持测试窗口在前台。如系统提示允许安装测试应用，请确认两次。保持同一刷新率和电源模式，避免过热。测试期间不要操作屏幕、切换应用、锁屏或拔线。
3. **Windows x64 双击 `run.cmd`**。macOS（Apple 芯片或 Intel）或 Linux x64 在解压目录执行 `bash run.sh`。如解压器丢失执行权限，给对应的 device-test 程序加执行权限。默认交替测试三对（旧新、新旧、旧新），通常需要 3 至 4 分钟。
4. 同目录生成 `results-日期-时间.毫秒.json`，每轮保存一次。完成后可直接阅读同名 `.md` 中文简报。复核只需要 JSON。出错时已有记录会保留。

多设备时用 `run.cmd -serial 设备序列号` 或 `bash run.sh -serial 设备序列号`，也可设 ANDROID_SERIAL。加 `-rounds 1` 做一对预检，最多 20 对。用 `run.cmd -analyze 文件名.json` 或 `bash run.sh -analyze 文件名.json` 离线重算，不需要连接手机。旧版第四轮与第五轮结果也能读取，其中 before/after 仍指原来的两版，缺少的松手时间不会补算。

## 先看这几项

| 指标 | 读法 |
|---|---|
| target within 100 ms | 每轮应有 10 次有效拖动。按按下时的位置及脚本最后一个 MOVE 推算 ±16 秒，与 Media3 报告的定位比较。这能检查定位提交精度，无法验证解码帧的实际时间戳。 |
| release→frame / READY / playing | 最后一次松手到新画面首帧回调、播放器就绪、恢复播放的毫秒数，含请求合并等待。commit→playing 与旧版报告口径相同。命中缓冲后若播放未中断，单列 continuous，缺失回调显示 n/a。 |
| spike | 每次手势开始后 [240, 400) ms 的窗口帧，重点看超预算比例、P95 和最大耗时。回调时间不能精确定位绘制开始时间。 |
| host later / repeat Ranges | 电脑确认中断后，排除故障结束后首个续传请求，统计后续 Range 总数及完全相同的重复请求数。该区间可能包含播放器预读。ClientClosed 按全程计数，EndMS 为 0 的请求尚未结算。新版逐块记录电脑已写入的 Bytes，未结束的请求只代表导出前的部分写入量。旧版在请求结束前记录为零。 |

- 每轮在首次 prepare 前计时。first 为第 6 秒前的首次渲染回调。第 6 秒跳至 48 秒，initial seek READY 取到第 18 秒前目标附近（±100 ms）的首次就绪事件。
- 第 18 秒起每隔 900 ms 在播放器窗口交替左右拖动 42 dp，历时约 480 ms，第 29 秒导出。UI 统计 [18, 27) 秒窗口的 FrameMetrics.TOTAL_DURATION，Android 12 起优先用每帧 DEADLINE，缺失时按刷新周期估算。Missing 是统计回调丢失，视频解码器 Dropped、Rendered 单独报告。
- 优先读配对结果。相同编号、同一探针格式的两版都需要有效起播、单跳和交互帧、10 次准确定位、末次恢复播放或持续播放、无播放器错误和有效尖峰窗口数据。按指标再选双方都有观测值的组。每版各自取最近秩 P50、P95，小样本 P95 通常就是最大值。关注失败、缺失及配对数量，调试包结果只宜同机对照。
- ADB 反向转发提供同一 H.264 MP4（960×540、30 fps）。响应前延迟 180 ms，每条连接约 500000 B/s。电脑从首个请求起第 11 到 13 秒中断传输，新请求返回 503。两版均采用与正式直连路径一致的 Last-Modified 和 Range 语义，旧工具使用 no-store。请在同一个工具包中重测两版。电脑和手机时间不能直接相减。实验不切换真实 Wi-Fi。

## 复测时还要关注的指标

- 逐次恢复统计每次定位提交到下一次松手之间的播放事件，末次截止到测试结束。命中目标不保证播放已经恢复。对比缓冲窗口 [300, 450) ms 与手势窗口，前者以进入 BUFFERING 为起点，可能包含已经恢复后的帧。
- 新探针将各次按下时的刷新率快照记入 DragHz，RefreshHz 为末尾快照。建议在相同的电源、温度、屏幕刷新率模式下对照，保留原始 JSON，勿将一次快照当作全程的实际频率。
- FrameStages 按 Frames 相同顺序记录布局测量、绘制、同步和 GPU 四个分项的纳秒耗时。负值表示不可用。不要将四项相加当作总耗时。UI 窗口帧与解码器渲染的视频帧分开统计。

## 隔离和故障排查

仅绑定电脑回环地址，手机 tcp:19765 转发到电脑随机端口。不上传数据，不要求 root、开放公网端口或修改系统设置。只在测试窗口内分发手势。测试包名是 `com.juziss.localmediahub.measure.before` 和 `com.juziss.localmediahub.measure.after`。预检遇到同名包或已被占用的转发会停止。工具通过 run-as 读取测试包私有记录，正常退出或 Ctrl+C 时尝试卸载本次安装的测试包，移除本次转发。正式应用及其数据保持不变。

若手机不允许 USB 安装、adb reverse 或 run-as，工具会报错。断线或强行关闭终端可能留下临时包。确认属于本次测试后，可在手机设置里只移除 LMH Test before / after，并用 `adb reverse --list` 确认转发。SHA256SUMS 可核对整包内容。

## 从仓库重建

需要项目的 Android、Rust 和 NDK 构建环境，另需 Bash、Go 1.22+、Python 3 和带 libx264 的 FFmpeg。脚本从 Git 归档取出隔离工程，仅对临时工程插入采样代码。以下命令产生 `.cache/r6b/LocalMediaHub-Android-1.6.4-1.6.5.zip`。两版播放器分别取自 5cc492a 和 433a163，需要本地保留这两个提交。

```sh
export LMH_COMPARE=r6-followup
bash tools/perf/device/build.sh before
bash tools/perf/device/build.sh after
bash tools/perf/device/package.sh
```

将首行改为 `export LMH_COMPARE=r5-r6` 可用同一新版探针复建 1.6.3 与 1.6.4 的对照包，版本分别固定在 ceae000 与 5cc492a。产物在 `.cache/r6/LocalMediaHub-Android-R5-R6.zip`。
