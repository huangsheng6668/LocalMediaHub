# LocalMediaHub 模块与依赖

本文描述第三轮调整后的主要调用路径。图中的箭头表示调用或使用，虚线表示运行时通信。Android 仍为单个 Gradle 应用模块，Web 由 Go 嵌入发布。新的边界位于现有构建单元内，无数据库迁移和新增路由。

```mermaid
flowchart TB
    subgraph Android
        UI[Compose 屏幕] --> VM[ViewModel 与委托]
        VM --> Repo[MediaRepository]
        VM --> BleApi[BleApi]
        BleApi --> Client
        Repo --> Domains[CatalogApi / LibraryApi / ChapterSource]
        Domains --> Failover[MediaFailover]
        Domains --> Client[MediaHttp]
        Failover --> Client
        Failover --> BLE[BleTransportFallback]
    end
    subgraph Web
        App[app.js / router.js] --> Views[浏览 / 仪表盘]
        Views --> Video[videoPlayer]
        Video --> Session[videoSession]
        Session --> Transport[videoTransport]
        App --> Reader[textReader]
        Reader --> Window[reader-chapters]
        Reader --> Reading[reader-session]
        Reader --> API[api.js]
        Session --> API
        Views --> API
    end
    subgraph Go
        Server[server.New 与路由] --> Handlers[中间件与 handler]
        Handlers --> Scan[Scanner]
        Handlers --> Stream[StreamingService]
        Handlers --> Library[Book / Library / Tags]
        Server --> Assets[web.Assets]
        Scan --> Index[scanIndex]
    end
    Client -. HTTP .-> Handlers
    API -. HTTP .-> Handlers
    Transport -. Range / HLS .-> Handlers
    BLE -. GATT .-> Central[Go BLE Central]
    Central --> Provider[BLE ApiProvider]
    Provider --> Library
```

## Android

代码根目录为 [com.juziss.localmediahub](../android/app/src/main/java/com/juziss/localmediahub)。Activity 负责导航、权限和系统生命周期。屏幕用 ViewModel 获取可观察状态，浏览器继续通过导航、筛选、收藏和下载等委托组合行为。DataStore、下载 Worker、Media3 和 Coil 各有自己的资源生命周期。图中省略了这些独立路径，播放器与图片加载不经过 JSON 解码器。

| 想修改的行为 | 入口和边界 |
|---|---|
| 浏览、查找、文件操作 | [CatalogApi](../android/app/src/main/java/com/juziss/localmediahub/data/CatalogApi.kt) 生成请求，保留原路径编码、排序和分页约定 |
| 标签、书架状态、收藏 | [LibraryApi](../android/app/src/main/java/com/juziss/localmediahub/data/LibraryApi.kt) 管服务端接口，本地同步仍由 LibrarySyncManager 编排 |
| 章节和传输降级 | [ChapterSource](../android/app/src/main/java/com/juziss/localmediahub/data/ChapterSource.kt) 组合章节数据，[MediaFailover](../android/app/src/main/java/com/juziss/localmediahub/data/MediaFailover.kt) 选择 HTTP 或已连接的 BLE |
| 请求生命周期 | [MediaHttp](../android/app/src/main/java/com/juziss/localmediahub/network/MediaHttp.kt) 绑定协程和 OkHttp Call，处理状态码、流式解析与关闭。下载成功后由调用方关闭响应体 |
| 阅读 UI | [TextReaderScreen](../android/app/src/main/java/com/juziss/localmediahub/ui/screen/TextReaderScreen.kt) 持有列表、导航和进度。[reader 组件](../android/app/src/main/java/com/juziss/localmediahub/ui/component/reader) 接收状态和回调，分别绘制上下栏、目录书签、正文和翻页动画 |

[MediaRepository](../android/app/src/main/java/com/juziss/localmediahub/data/MediaRepository.kt) 保留原 Hilt 注入入口和调用签名。新增领域请求按上表归属。常规请求由 AuthInterceptor 按服务来源附加凭据。候选地址探测和配对使用关闭缓存、重定向和自动认证的客户端。JSON 上限按解压后读取的字节计，普通响应 64 MiB、BLE 控制响应 1 MiB、配对响应 16 KiB、错误详情 4 KiB，媒体流和下载独立处理。

[BleApi](../android/app/src/main/java/com/juziss/localmediahub/data/BleApi.kt) 通过共享的 HTTP 请求层协调扫描、连接与发送。GATT 降级传输则由 BleTransportFallback 串行化，同一时刻只有一组分片在组装。主机或有效密钥变化时，BleSessionBinding 先关闭旧连接，再按完整配置快照决定是否广播。

阅读器的分章、连续滚动和翻页快照共用 ReaderChapterContent。每章列表项按标题、正文块、结束标记排列，与 ReaderListLayout 的索引换算对应。拖动过程只移动当前视口，松手达到阈值才加载目标章。旧章快照保留原首项和像素偏移。

阅读字体选项属于持久化模型，Compose 字体映射保留在 UI 包。应用级协程作用域的限定注解在 util，提供实例的模块在 di。这样 data 无需反向导入 ui 或 di。ReaderTheme 仍直接保存 Compose Color，主题值由双端一致性测试保护。

## Web

[app.js](../server/internal/web/app.js) 负责初始连接和视图联动，[router.js](../server/internal/web/router.js) 处理路由。删除流程的静态依赖曾沿着「删除 → 仪表盘 → 播放器 → 删除」及「删除 → 浏览器 → 删除」形成环。现在 [delete.js](../server/internal/web/delete.js) 校验、确认和提交操作，成功时把原始路径交给入口传入的回调，入口再根据当前视图和播放文件决定刷新或关闭。待返回的列表会过滤请求期间已删除的条目，删除完成不清空后续搜索。

| 生命周期 | 编排入口 | 资源所有者 |
|---|---|---|
| 浏览目录 | [browserView.js](../server/internal/web/browserView.js) | 列表请求和分批渲染随导航失效，排序和筛选使用当前结果 |
| 阅读 | [textReader.js](../server/internal/web/textReader.js) | reader-view 生成 DOM，reader-appearance 管主题与沉浸，reader-controls 管手势、目录与设置，reader-session 管计时与进度，reader-chapters 管当前章节窗口和加载取消 |
| 视频 | [videoPlayer.js](../server/internal/web/videoPlayer.js) | 模态框持有控件与保存进度的节流状态。[videoSession.js](../server/internal/web/videoSession.js) 管播放意图、绝对时间、探测、定位和重试。[videoTransport.js](../server/internal/web/videoTransport.js) 每次绑定一个 HLS 实例或原生媒体源，解绑时使旧回调失效 |
| 请求 | [api.js](../server/internal/web/api.js) | 统一校验服务来源，传入 Bearer、超时和取消信号。DOM 媒体 URL 单独处理，HLS 的每次分片请求独立校验目标地址 |

- 阅读路由退出时调用容器上的 `_cleanupReader()`，先停止请求和滚动帧，再释放各子模块与共享状态。连续滚动的位置计算由 [progress.js](../server/internal/web/progress.js) 负责，图片重新排版后按当前布局定位。
- 视频会话对外使用绝对秒数，换源时由会话换算到当前分片的相对时间。直连优先采用浏览器时长，2 秒未获得有效值才请求服务端。转码缺少全片时长时直接查询。
- hls.js 远距离定位先检查目标播放列表，预热只读状态码，等待上限 35 秒，覆盖服务端 30 秒的槽位等待。认证失败停留在当前画面。临时错误沿用 [playbackRecovery.js](../server/internal/web/playbackRecovery.js) 的三次自动重试预算和 Retry-After 策略。切源、关闭或新的拖动会撤销旧请求。
- 生产模块位于 Web 根目录，使用带扩展名的 ES 导入，由 [web.go](../server/internal/web/web.go) 的 `*.js` 嵌入。增加新的子目录时还须显式更新嵌入范围。

## Go 服务端

[cmd/server](../server/cmd/server) 调用 [server.New](../server/internal/server/server.go) 组装服务和中间件。HTTP handler 解析请求、校验访问范围并转换响应。service 依赖 models 和 bookparser，不反向引用 handler 或 Web。BLE Central 通过 ApiProvider 适配配置与图书服务，其 HTTP 协调端点与 GATT 数据通道分开。

| 扫描模块 | 职责和并发边界 |
|---|---|
| [scanner.go](../server/internal/service/scanner.go) | 按扫描根选择当前任务，统计等待者，发布一代完整索引。读者取消只释放自己的等待。最后一位读者离开后，非后台任务可取消 |
| [scanner_walk.go](../server/internal/service/scanner_walk.go) | 只读取扩展名集合和指定根。各根独立遍历，检查上下文并跳过链接，完成后统一归并、排序 |
| [scanner_index.go](../server/internal/service/scanner_index.go) | 全量扫描和磁盘恢复共用索引构建逻辑。目录、类型、最近视频等索引一同发布 |
| [scanner_query.go](../server/internal/service/scanner_query.go) | 读取同一代只读索引。目录分页先通过 [PageBounds](../server/internal/service/pagination.go) 确认窗口，再复制目标条目。需要修改共享切片的调用方应先复制 |
| [scanner_snapshot.go](../server/internal/service/scanner_snapshot.go) | 以根、扩展名和保存时间验证快照，写入临时文件，校验代次后原子替换。硬失效时撤销旧快照 |
| [scanner_watch.go](../server/internal/service/scanner_watch.go) | 单个订阅持有后端、事件循环和防抖定时器。替换或关停时取消旧订阅，递归注册有 4096 个目录的上限 |

扫描发布后先唤醒读者，再用同一工作协程执行预热回调。每次回调带有对应的根目录快照与取消上下文。下一次发布、硬失效和关停均会取消旧回调。服务退出时先停止缩略图任务使用的外部工具，再等待扫描回调退出。

媒体文件经路径校验后由 StreamingService 服务。直连使用 Range。转码会话、编码器和槽位由 [transcode_hls.go](../server/internal/service/transcode_hls.go)、transcode_encoder.go 和 streaming.go 管理。HTTP 排空超时同样会调用 CloseHLS，停止接纳新任务，唤醒排队请求并等待转码与回收任务退出。

## 如何检查边界

- Android 的 [PackageDependencyTest](../android/app/src/test/java/com/juziss/localmediahub/PackageDependencyTest.kt) 检查应用下各一级功能包之间的显式 import 环。它不分析反射、完全限定名或根目录 Activity 的装配代码。
- Web 的 [moduleGraph.test.mjs](../server/internal/web/moduleGraph.test.mjs) 让 Node 解析根目录各生产模块的静态导入和再导出，检查文件存在性和环。动态加载的第三方 HLS 脚本另有播放会话测试。
- Go 编译器检查包级循环依赖。包内的生命周期与共享数据约束由扫描、分页、关停和竞态测试覆盖。

[第三轮设计](superpowers/specs/2026-12-30-architecture-boundaries-design.md) · [验证记录与复测命令](superpowers/plans/2026-12-30-architecture-boundaries.md) · [API 与专题索引](INDEX.md)
