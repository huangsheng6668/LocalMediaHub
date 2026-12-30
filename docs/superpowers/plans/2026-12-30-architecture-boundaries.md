# 第三轮架构优化计划

对应[设计说明](../specs/2026-12-30-architecture-boundaries-design.md)。各端可独立实施，先拆职责，再针对热点和失败路径修复，每项独立提交且包含对应测试或检查。

1. Android 数据层分离请求执行与领域逻辑，保留原注入入口，核对调用方并升级补丁版本。
2. Android 阅读器拆分渲染、面板与屏幕职责，核对滚动定位、书签与阅读状态。
3. Web 消除删除与多个视图的静态环，测试依赖图和刷新行为。
4. Web 分离视频源和交互编排，覆盖换源、旧事件、错误恢复与关闭。
5. Web 拆分阅读器会话职责，针对滚动成本与过期请求补回归。
6. Go 拆分扫描协调、遍历、查询和监听，验证索引及排序一致性。
7. 在新的 Android 传输、Web 播放与 Go 扫描边界分别完善资源上限、认证、并发取消和弱网恢复。各项用失败场景或计数验证。
8. 跑 Web 单测、XSS 检查、Chromium 本地联调，Go 全量单测、相关竞态检查、vet 与 Windows 构建，Android 单测和 Debug 构建。整理跨端模块图与结果，记录环境限制。

## 实施结果

[模块图与维护入口](../../ARCHITECTURE.md) 记录调用方向、请求和资源的所有者。以下行数仅描述目标文件拆分，新增实现、测试和文档另计。

| 目标文件 | 第二轮末 | 第三轮 | 拆分后的职责 |
|---|---:|---:|---|
| MediaRepository.kt | 995 | 189 | Hilt 入口、领域请求委托 |
| TextReaderScreen.kt | 1454 | 770 | 阅读状态与界面编排 |
| BleTransportFallback.kt | 425 | 203 | 单次 GATT 交换、超时与分片组装 |
| textReader.js | 1080 | 119 | 挂载和释放阅读会话 |
| videoPlayer.js | 915 | 406 | 播放控件、弹窗与进度 |
| scanner.go | 868 | 248 | 调度、索引发布、失效与关停 |

## 测量与回归

- Go 的 BenchmarkCachedFolderPage 使用 5000 个空视频文件，预先构建索引，读取第 10 页的 50 条记录。Echo 路由、查询和 JSON 编码合计三次运行的分配量中位数从 583369 B/op 降至 20947 B/op，约减少 96.4%。不包含扫描和实际网络传输，不能由此推算用户端延迟。
- Web 阅读器用 4096 个有序段落模拟可视位置。原逻辑每次保存读取 4096 个段落矩形，优化后实测 13 次。图片加载将后续段落下移 250px 后，首个可见段落从索引 3074 变为 3064，仍为 13 次读取。测试用 15 次作为回归上限。
- Android 以一万段的旧章从中间段落开始翻页。初次改为惰性列表时读取 230 个不同正文块，定位到预生成列表键时也会取出段落。改用章节号和索引直接生成键后，通过低于 100 个不同块的断言。该测试不度量真机帧率。
- Chromium 使用本机 Go 服务、临时媒体库和测试令牌。检查目录切换、列表、预览、连续看图、目录查询和跳章。32 秒合成视频在原画第 10 秒暂停，切到 1.5 倍速，再切转码。模拟一次 403，手动重试遇到一次 503，随后使用真实分片恢复。向前定位至第 3 秒时另一次模拟 403 只触发一次预热请求，重试成功保持暂停与倍速，切回原画成功。该流程使用浏览器时长，服务端时长请求为 0。
- 模拟网络还覆盖切源期间关闭、元数据迟到、分片加载停止后播放缓冲帧、连续拖动、Retry-After、搜索过程中删除成功。Linux 进程夹具验证预热和转码子进程在关停时退出。

## 复测命令

在仓库根目录执行，Android 需要配置 JDK、Android SDK、NDK 和 Rust 工具链。

```bash
(cd android && ./gradlew testDebugUnitTest assembleDebug)
(cd server/internal/web && node --test)
(cd tools/xsscheck && go run . ../../server/internal/web)
(cd server && go test -count=1 ./... && go vet ./...)
(cd server && go test -race -count=1 ./internal/service ./internal/server ./internal/server/handler)
(cd server && go test ./internal/server/handler -run '^$' -bench '^BenchmarkCachedFolderPage$' -benchmem -count=3)
(cd server && GOOS=windows GOARCH=amd64 CGO_ENABLED=1 go build -ldflags="-H windowsgui -s -w" -o LocalMediaHub.exe ./cmd/server)
```

## 最终验证

- Android 1.6.1（versionCode 16）完成 testDebugUnitTest 和 assembleDebug。84 组 501 项通过，无失败或跳过。验证 APK v2 签名以及 arm64-v8a 下的 libffmpeg.so 和 liblocalmedia_native.so，原生库未改动。Debug 签名包仅供本地测试。
- Web 通过 300 项 Node 测试。XSS 静态检查扫描 43 个生产文件，未发现未转义的变量。Chromium 联调通过。
- Go 1.25.5 全量测试、vet、service / server / handler 竞态检查通过。已构建 Windows amd64 GUI 可执行文件。
- 实际运行环境为 Linux。Android 采用 Robolectric、MockWebServer 和模拟 GATT，未验证真机蓝牙或触控。Windows 仅做交叉构建。断网和服务繁忙由测试控制，未做长时间 Wi-Fi 弱网播放测试。
