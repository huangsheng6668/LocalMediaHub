# 首页与局域网体验实施计划

对应[设计](../specs/2026-12-30-library-overview-design.md)。各任务独立提交，保留现有协议与主题。

1. Web 首页与导航。在 index.html、dashboard.js 和分层样式中提供媒体入口、服务状态、视频列表与手动重试。用 jsdom 和浏览器检查桌面、手机与深色主题。
2. Android 首页。在 HomeScreen、相关组件和 ViewModel 中区分刷新结果，保证离线入口可用，补测试并更新版本。运行 testDebugUnitTest 和 assembleDebug。
3. PC 托盘。中文菜单、复制结果、直接打开管理页。验证地址选择和 Windows 交叉构建。
4. 浏览与设置。拆分配置与可访问目录状态，隔离过期导航请求。模拟目录离线、乱序和配置保存。
5. 服务端媒体概览。复用扫描缓存和快照，合并原先三次媒体列表请求。覆盖空库、排序、缓存更新与鉴权。
6. Web 请求与启动。限制凭据目标、控制鉴权重试，统一取消和超时。验证响应头到达后停滞、取消、跨来源 URL 与 401。
7. 集成检查。运行 server 的 go test ./...、Web 的 node --test 和 tools/xsscheck，记录实际验证范围及环境依赖。
