# Android 同机对比

工具包自带第四轮和第五轮两个独立的调试 APK、84 秒无声合成视频和电脑端程序。只供本地测试，请勿对外分发。电脑端无需编译项目、配置媒体库或安装 FFmpeg。

## 运行

1. 先完整解压到可写目录。手机需支持 arm64-v8a、Android 8 或更高版本，USB 调试已授权。电脑需有 Android SDK Platform-Tools，终端中 `adb devices` 能看到状态为 `device` 的手机。程序也会查找 ANDROID_HOME、ANDROID_SDK_ROOT 和 Windows 默认 SDK 目录。
2. 只连接目标手机，解锁并保持测试窗口在前台。如系统提示允许安装测试应用，请确认两次。不要操作屏幕、切换应用、锁屏或拔线。保持屏幕刷新率和电源模式一致，避免过热。
3. Windows x64 双击 `run.cmd`。macOS 或 Linux x64 在解压目录执行 `bash run.sh`。如解压器未保留可执行权限，给对应的 device-test 程序增加执行权限。默认交替运行三对，通常约 3 至 4 分钟。多台已授权设备时用 `run.cmd -serial 设备序列号` 或 `bash run.sh -serial 设备序列号`。也可设 ANDROID_SERIAL。用 `-rounds 1` 做一对预检，最多 20 对。
4. 查看窗口汇总和同目录 `results-日期-时间.毫秒.json`。每次测量单独保存，出错时保留已有结果。只需这份 JSON 即可复核。用 `run.cmd -analyze 文件名.json` 或 `bash run.sh -analyze 文件名.json` 离线重算，无需连接手机。

## 如何读结果

- 每轮在生产视频 Activity 的首次 prepare 前计时。first 是首个 Media3 渲染回调，要求早于第 6 秒。第 6 秒定位到 48 秒，seek 是从发出定位到第 18 秒前首次收到目标位置附近（±100 ms）的 STATE_READY。这个信号不能证明新画面已经上屏。
- 第 18 到第 27 秒对播放器窗口安排 10 次左右交替的 42 dp 水平拖动，第 29 秒导出。UI P95 取该窗口内所有有效 FrameMetrics.TOTAL_DURATION 的第 95 百分位。over budget 用 Android 12 起每帧 DEADLINE，缺失时按屏幕刷新周期估算。分母仅含可确定预算的帧。missing callbacks 是监听器丢失的统计回调，和视频解码器计数 Rendered、Dropped 分开看。
- success 要求首帧、定位就绪、有效交互帧和至少一次拖动引起的定位。applied drags 显示交互窗口内 Media3 报告的定位次数和开始的拖动数，两个版本相差较大时应先核查焦点和控件遮挡。缺数据不按零毫秒计。首帧和定位的 P50、P95 按各自有效轮次取最近秩，小样本 P95 通常就是最大值。锁屏或失焦的轮次应重测。调试包有插桩开销，结果只宜同机对照。
- 电脑通过 ADB 反向转发提供固定的 H.264 MP4（960×540、30 fps），响应延迟 180 ms，每条连接约 500000 B/s。电脑从首个请求起第 11 至 13 秒中断传输，新请求返回 503。检查 Interrupted、Offline、Range 和播放事件判断播放器是否读到了故障。缓冲充足时可能没有停顿。电脑和手机计时起点不同，不能直接相减。该实验不切换真实 Wi-Fi，不触发局域网离线回调。

## 隔离和故障排查

仅绑定电脑回环地址，用手机端 tcp:19765 转发到电脑随机端口。不上传数据，不要求 root、开放公网端口或改手机系统设置。只在测试窗口内分发手势。测试包名为 `com.juziss.localmediahub.measure.before` 和 `com.juziss.localmediahub.measure.after`。预检遇到同名包或已占用的端口会停止。程序用 run-as 读取测试包私有帧记录，正常退出或 Ctrl+C 时尝试卸载自己安装的测试包并移除本次转发。正式应用和其中的数据不参与测试。

若手机不允许 USB 安装、adb reverse 或 run-as，工具会报错。异常断线或强行关闭终端可能导致残留。确认是本轮临时包后，可在手机设置里只移除 LMH Test before / after，使用 `adb reverse --list` 确认转发状态。不要卸载正式应用。SHA256SUMS 可用于核对解压后的文件。

## 从仓库构建

需具备项目的 Android、Rust 和 NDK 构建环境，另需 Bash、Go 1.22+、Python 3 和带 libx264 的 FFmpeg。在仓库根目录运行以下命令。脚本从 Git 归档创建隔离构建目录，仅向这两个临时包插入采集逻辑，产物位于 `.cache/r5/LocalMediaHub-Android-AB.zip`。

```sh
bash tools/perf/device/build.sh before
bash tools/perf/device/build.sh after HEAD
bash tools/perf/device/package.sh
```
