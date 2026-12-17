# FanControl 3.1.0

## 外置设备驱动与新增设备支持
### External Device Drivers & New Hardware Support

- **独立外置设备驱动体系 / External Device Driver Architecture**
  引入轻量化外置设备驱动架构，飞智、黑鲨等主流散热器继续保持内置，新增或社区散热器驱动可在「设备管理 → 获取更多设备」按需在线下载、导入本地 `.zip` 驱动包或卸载，无需膨胀主程序体积，也不额外常驻独立进程。外置驱动与「插件与扩展」完全分离存储与检索，统一在「我的设备」中查看、启停、配置与卸载。
  Introduced a lightweight external device driver architecture. Core FlyDigi and Black Shark coolers stay built in, while additional or community cooler drivers can be installed on demand under **Device Management → Get More Devices**, imported from local `.zip` packages, or removed without bloating the main binary or spawning extra background processes. External drivers are stored and listed separately from **Plugins & Extensions**, with unified management and removal in **My Devices**.

- **新增外置驱动：HKC F50 Pro / New External Driver: HKC F50 Pro**
  现可在「设备管理 → 获取更多设备」在线获取 HKC F50 Pro 散热器外置 HID 驱动。支持首页仪表盘、顶栏、温度历史图、系统托盘与 RTSS OSD 统一显示真实物理 RPM 转速；同时保留 0%–100%（0.1% 精度）PWM 风扇曲线、固定转速与手动档位控制，支持 0% 停转、20% 起转保护及设备独立的曲线方案与自适应学习偏移。
  Now available on demand in **Device Management → Get More Devices** as an external HID driver package. Reports real physical RPM across the homepage gauge, titlebar, history charts, system tray, and RTSS OSD while keeping 0%–100% PWM control (0.1% precision, 0% fan stop, and 20% minimum start floor) for fan curves, fixed speed, and manual gears, with isolated per-device curves and adaptive learning offsets.

- **新增内置设备：黑鲨风神（BRB03） / New Built-in Device: Black Shark BRB03**
  新增对「黑鲨（Black Shark）风神（BRB03）」散热器的内置支持，兼容 USB 与蓝牙（BLE）双连接，支持 1200–4000 RPM 实时转速回读与控速、四点温控曲线下发、CPU/GPU 温度同步、灯效模式调节以及供电不足提醒。
  Added built-in USB and BLE support for the **Black Shark BRB03** cooler, featuring 1200–4000 RPM telemetry and speed control, 4-point curve sync, CPU/GPU temperature reporting, RGB lighting mode controls, and insufficient-power alerts.

- **统一设备仲裁与重连恢复 / Unified Device Arbitration & Sleep Recovery**
  建立统一的设备所有权仲裁、写入闸门与停转检测机制，外置驱动与内置设备共用重连记忆、插拔响应及睡眠/休眠唤醒恢复逻辑；同时加固飞智 Windows 原生 HID 读写与黑鲨心跳超时断连检测。
  Added unified device ownership arbitration, write gating, and stall detection so external drivers share reconnect memory, hot-plug handling, and sleep/wake recovery with built-in devices, alongside hardened FlyDigi native HID I/O and Black Shark heartbeat-timeout detection.

## 在线市场与下载加速
### Marketplace Freshness & Faster Downloads

- **目录新鲜度竞速与镜像/源站并发下载 / Freshness-Aware Catalog & Concurrent Mirror Racing**
  重构驱动、插件与主题市场的目录拉取及安装包下载流程：目录请求综合更新时间与源站优先级竞速，避免第三方 CDN 缓存滞后导致新上架设备或版本更新刷新不出来；安装包下载改为直接并发竞速 GitHub 源站与多条镜像线路（启用代理时同时竞速代理与直连），省去前置测速等待，并在主线路卡顿或校验失败时自动切换备用线路。
  Rebuilt catalog fetching and package downloads across Drivers, Plugins, and Themes. Catalog fetches now race by update time and source authority so stale CDN caches never hide newly published items, while package downloads race GitHub origin and mirrors concurrently (and proxy alongside direct routes when a proxy is active), removing pre-probe latency and failing over automatically on stalls or integrity errors.

- **驱动市场自动刷新 / Automatic Store Refresh**
  切换至「获取更多设备」、安装/导入/卸载驱动或点击右上角刷新按钮时自动拉取最新目录，消除首次打开列表时短暂闪现空状态的问题。
  Automatically refreshes the driver catalog when opening **Get More Devices**, after install/import/uninstall actions, or when clicking the page refresh button, eliminating transient empty-state flashes on initial open.

## 续航优化、独显保护与内存占用
### Battery Efficiency, dGPU Protection & Memory Footprint

- **离电启动仅监控（节能） / Battery Launch Monitor-Only Mode**
  在「系统设置」新增「离电启动仅监控（节能）」（支持「仅开机自启离电」「每次离电启动」「关闭」）：使用电池启动时自动进入单次仅监控模式，跳过外设搜索与连接以减少续航损耗；运行期间插拔电源不打断当前状态，如需恢复控扇可在首页一键退出仅监控并重启。
  Added **Battery launch monitor-only** in Settings (`Autostart on battery`, `Every battery launch`, `Off`). Launching on battery automatically starts a single-session monitor-only mode that skips device discovery and connection to save battery without disrupting mid-session power changes, with a one-click toggle on Home to restart into normal mode.

- **窗口材质与能效策略 / Mica Default Backdrop & Power Efficiency**
  默认窗口材质调整为开销更低的 Mica，使用电池启动时若当前设置为 Acrylic 会自动降级为 Mica；配合系统能效模式与离电节能策略，进一步降低笔记本移动使用时的后台功耗。
  Changed the default Windows backdrop to lighter **Mica** (automatically falling back from Acrylic to Mica when launching on battery) and combined it with Windows efficiency mode and battery policies to reduce background power draw on laptops.

- **温度采集与内存回收优化 / TempBridge dGPU Detection & Memory Trimming**
  升级温度采集辅助进程的独显活跃状态分级检测，为异常回退查询加入退避机制以减少误唤醒与无效开销；新增按负载和电源状态触发的内存自动回收策略，并移除外部 JSON 依赖以缩减辅助进程体积与内存占用。
  Upgraded discrete GPU activity detection in the temperature helper with backoff on fallback probe failures to avoid unnecessary wake-ups, added load- and power-aware memory trimming, and removed external JSON library overhead to lower helper size and memory usage.

## 历史记录、界面响应与稳定性
### History Storage, UI Responsiveness & Stability

- **增量历史写入与页面渲染优化 / Append-Only History & Faster UI Rendering**
  温度与转速历史改用带完整性校验的增量追加日志（定期自动整理快照），减少长时间运行下的重复整文件改写；将历史图表模块与曲线编辑器解耦，并为黑鲨屏幕预设缩略图加入按需加载，提升页面切换流畅度。
  Switched temperature and fan history storage to an integrity-checked append-only journal with periodic snapshot compaction to avoid repeated full-file rewrites, decoupled the history chart from the curve editor, and added lazy loading for Black Shark screen preset thumbnails for smoother navigation.

- **通知、托盘与连接稳定性 / Notifications, Tray & Runtime Stability**
  升级 Windows 桌面通知实现，修复托盘刷新、前后端守护重连、日志管理及插件生命周期中的边界问题；官方自定义主题字体子集已同步适配 3.1.0 新增界面文案。
  Upgraded Windows desktop toast notifications, fixed edge cases in tray refreshes, service watchdog recovery, logging, and plugin lifecycle handling, and refreshed official custom theme font subsets for new 3.1.0 interface text.

## 兼容性说明
### Compatibility Notes

- **覆盖安装与数据迁移 / In-place Upgrade & Data Migration**
  可直接覆盖安装旧版本；设备配置、风扇曲线、学习数据、历史记录、已安装插件、外置驱动、自定义主题与托盘设置均会保留，旧版历史文件与早期测试版外置驱动目录将在首次启动时自动兼容迁移。
  You can install directly over previous versions. Device settings, fan curves, learning data, history, plugins, external drivers, custom themes, and tray settings are preserved, with automatic migration for legacy history files and early external driver directories.

- **官方自定义主题更新建议 / Official Custom Theme Update**
  如已安装「初音未来」「小八 Plus」「蜡笔小新」等自带字体的官方主题，升级后建议在「系统设置 → 界面主题 → 主题市场」中更新对应主题，以完整显示 3.1.0 新增页面的主题字体。
  If you use official custom themes with embedded UI fonts (such as Miku, Xiaoba Plus, or Crayon Shin-chan), update them in **Settings → Theme → Theme Store** after upgrading so all new 3.1.0 text uses the theme font.
