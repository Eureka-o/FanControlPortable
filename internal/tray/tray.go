// Package tray 提供系统托盘管理功能
package tray

import (
	"fmt"
	"math"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"fyne.io/systray"
	"github.com/Eureka-o/FanControlPortable/internal/appmeta"
	"github.com/Eureka-o/FanControlPortable/internal/types"
)

const (
	// trayAutoStartSettleDelay 是自启动首次注册托盘前，要求任务栏通知区域持续稳定的时长。
	trayAutoStartSettleDelay = 2 * time.Second
	// trayFirstRegisterSettleDelay 是登录初期非自启动进程首次注册前的短稳定等待时长。
	trayFirstRegisterSettleDelay = 1 * time.Second
	// trayAutoStartSettleTimeout 是等待通知区域稳定的最长时间，超时后仍继续尝试注册并由后续监控兜底。
	trayAutoStartSettleTimeout = 25 * time.Second
	// trayLoginPhaseWindow 开机后视为登录初期的窗口；超过此时长才启动的实例不再追加稳定等待。
	trayLoginPhaseWindow = 3 * time.Minute
	// trayStartupIconWatchWindow 注册后持续核验托盘图标是否真实存在的开机/启动观察窗口。
	trayStartupIconWatchWindow = 60 * time.Second
	// trayStartupIconWatchInterval 启动观察窗口内检查通知区域和图标状态的间隔。
	trayStartupIconWatchInterval = 2 * time.Second
	// trayShellRestartWatchInterval 启动观察窗结束后的稳态检查间隔，兼顾 Explorer 重启检测与极低唤醒开销。
	trayShellRestartWatchInterval = 10 * time.Second
	// trayMissingIconReannounceCooldown 避免图标丢失探测在启动窗口或手动刷新期间高频重复补发消息。
	trayMissingIconReannounceCooldown = 4 * time.Second
	// trayHealthMissingIconMaxBackoff 定期健康检查在图标持续不可见（如锁屏桌面不可访问）时的最大退避间隔。
	trayHealthMissingIconMaxBackoff = 5 * time.Minute
	// trayStartupReadyTimeout systray.Run 进入后若长期未回调 onTrayReady，则尽快重建恢复。
	trayStartupReadyTimeout = 15 * time.Second
	// trayStartupReadyPollInterval 启动就绪看门狗轮询间隔，仅在 onTrayReady 回调前的极短阶段运行。
	trayStartupReadyPollInterval = 250 * time.Millisecond
	// trayStartupWindowReadyGrace fyne/systray 在 NIM_ADD 失败后会保留已创建的 SystrayClass 窗口并
	// 继续卡在 GetMessageW；若窗口已创建超过此时长仍未进入 onTrayReady，则立即关闭并由 supervise 重试。
	trayStartupWindowReadyGrace = 1500 * time.Millisecond
	// trayShellRestartSettleDelay 是 Explorer/通知区域重建后补注册托盘前的稳定等待时间。
	trayShellRestartSettleDelay = 2 * time.Second
	// trayShellRestartSettleTimeout 是补注册托盘前等待通知区域恢复的最长时间。
	trayShellRestartSettleTimeout = 12 * time.Second
	// trayShellRestartReannounceAttempts covers the short race between a stable
	// TrayNotifyWnd and Explorer accepting the first NIM_ADD.
	trayShellRestartReannounceAttempts = 3
	trayReadyRecoveryDelay             = 30 * time.Second
	trayRestartThrottle                = 45 * time.Second
	maxSystrayInstances                = 200
)

// Manager 系统托盘管理器
type Manager struct {
	logger          types.Logger
	initialized     int32 // atomic: 0=未初始化, 1=已初始化
	readyState      int32 // atomic: 0=未就绪, 1=就绪
	mutex           sync.Mutex
	done            chan struct{} // 关闭此通道以通知所有 goroutine 退出（进程级，仅退出时关闭）
	uiQueue         chan func()
	iconData        []byte
	menuItems       *MenuItems
	onShowWindow    func()
	onQuit          func()
	onToggleAuto    func() bool
	onSetCurve      func(profileID string) string
	getCurveOptions func() ([]CurveOption, string)
	getStatus       func() Status
	curveMenuItems  map[string]*systray.MenuItem

	superviseOnce sync.Once
	instanceMu    sync.Mutex
	instanceDone  chan struct{}

	// 监控托盘健康状态
	lastIconRefresh  atomic.Int64
	consecutiveFails atomic.Int32 // 连续失败计数
	readyFalseSince  atomic.Int64
	lastRestartTry   atomic.Int64

	// 防止托盘动作重入导致偶发无响应
	showWindowInFlight int32
	toggleAutoInFlight int32
	quitInFlight       int32

	// 开机自启动相关：自启动或登录初期首次注册前等待任务栏通知区域稳定。
	autoStartLaunch     int32 // atomic: 1=本次进程由开机自启动触发
	autoStartSettled    int32 // atomic: 1=首次托盘注册前稳定等待已执行
	instanceCount       int32 // atomic: systray 实例运行计数，用于限制重建次数
	systrayRunning      int32 // atomic: 1=当前正处于 systray.Run 生命周期中
	lastReannounceUnix  atomic.Int64
	missingIconAttempts atomic.Int32
	missingIconLogged   atomic.Bool

	// Explorer 重启时系统通知区会删除所有图标；防止补注册动作重复堆积。
	shellReannounceInFlight int32
}

// MenuItems 托盘菜单项结构
type MenuItems struct {
	Show           *systray.MenuItem
	DeviceStatus   *systray.MenuItem
	CPUTemperature *systray.MenuItem
	GPUTemperature *systray.MenuItem
	CPUPower       *systray.MenuItem
	GPUPower       *systray.MenuItem
	FanSpeed       *systray.MenuItem
	CurveSelect    *systray.MenuItem
	AutoControl    *systray.MenuItem
	Quit           *systray.MenuItem
}

// CurveOption 托盘曲线选项
type CurveOption struct {
	ID   string
	Name string
}

// Status 状态信息
type Status struct {
	Connected            bool
	MonitorOnly          bool
	DeviceName           string
	CPUTemp              int
	GPUTemp              int
	CPUPowerWatts        float64
	GPUPowerWatts        float64
	GPUReadState         string
	CurrentRPM           uint16
	SpeedUnit            string
	AutoControlState     bool
	ActiveCurveProfileID string
	CurveProfiles        []CurveOption
}

type trayMenuRenderState struct {
	deviceStatus string
	cpuTemp      string
	gpuTemp      string
	cpuPower     string
	gpuPower     string
	fanSpeed     string
	curveTitle   string
	autoTitle    string
	tooltip      string
	fanEnabled   bool
	curveEnabled bool
	autoEnabled  bool
	autoChecked  bool
	curveSig     string
	activeCurve  string
}

type trayStatusSnapshotKey struct {
	connected     bool
	monitorOnly   bool
	deviceName    string
	cpuTemp       int
	gpuTemp       int
	cpuPowerKey   int64
	gpuPowerKey   int64
	gpuReadState  string
	currentRPM    uint16
	speedUnit     string
	autoControl   bool
	activeCurveID string
	curveSig      string
}

func quantizeTrayPowerWatts(watts float64) int64 {
	if watts <= 0 || math.IsNaN(watts) || math.IsInf(watts, 0) {
		return -1
	}
	if watts < 10 {
		return int64(math.Round(watts * 10))
	}
	return 1000 + int64(math.Round(watts))
}

func trayCurveOptionsEqual(a, b []CurveOption) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func makeTrayStatusSnapshotKey(status Status, curveSig string) trayStatusSnapshotKey {
	cpuTemp := status.CPUTemp
	if cpuTemp < 0 {
		cpuTemp = 0
	}
	gpuTemp := status.GPUTemp
	if gpuTemp < 0 {
		gpuTemp = 0
	}
	gpuPowerKey := quantizeTrayPowerWatts(status.GPUPowerWatts)
	if status.GPUReadState == types.GPUReadStateNotPolled {
		gpuTemp = 0
		gpuPowerKey = -1
	}
	currentRPM := status.CurrentRPM
	speedUnit := types.NormalizeFanSpeedUnit(status.SpeedUnit)
	if status.MonitorOnly {
		currentRPM = 0
		speedUnit = ""
	}
	return trayStatusSnapshotKey{
		connected:     status.Connected,
		monitorOnly:   status.MonitorOnly,
		deviceName:    strings.TrimSpace(status.DeviceName),
		cpuTemp:       cpuTemp,
		gpuTemp:       gpuTemp,
		cpuPowerKey:   quantizeTrayPowerWatts(status.CPUPowerWatts),
		gpuPowerKey:   gpuPowerKey,
		gpuReadState:  status.GPUReadState,
		currentRPM:    currentRPM,
		speedUnit:     speedUnit,
		autoControl:   status.AutoControlState,
		activeCurveID: status.ActiveCurveProfileID,
		curveSig:      curveSig,
	}
}

func trayCurveSignature(options []CurveOption) string {
	var b strings.Builder
	for _, option := range options {
		if option.ID == "" {
			continue
		}
		b.WriteString(option.ID)
		b.WriteByte(0)
		b.WriteString(option.Name)
		b.WriteByte(0)
	}
	return b.String()
}

// NewManager 创建新的托盘管理器
func NewManager(logger types.Logger, iconData []byte) *Manager {
	return &Manager{
		logger:         logger,
		done:           make(chan struct{}),
		uiQueue:        make(chan func(), 64),
		iconData:       iconData,
		curveMenuItems: make(map[string]*systray.MenuItem),
	}
}

// SetCallbacks 设置回调函数
func (m *Manager) SetCallbacks(
	onShowWindow func(),
	onQuit func(),
	onToggleAuto func() bool,
	onSetCurve func(profileID string) string,
	getCurveOptions func() ([]CurveOption, string),
	getStatus func() Status,
) {
	m.onShowWindow = onShowWindow
	m.onQuit = onQuit
	m.onToggleAuto = onToggleAuto
	m.onSetCurve = onSetCurve
	m.getCurveOptions = getCurveOptions
	m.getStatus = getStatus
}

// SetAutoStartLaunch 标记本次进程是否由开机自启动触发。
//
// 自启动场景下，托盘会在首次注册前等待任务栏通知区域稳定，避免开机快速启动时
// 因通知区域尚未就绪导致图标被静默丢弃。应在 Init 之前调用。
func (m *Manager) SetAutoStartLaunch(v bool) {
	if v {
		atomic.StoreInt32(&m.autoStartLaunch, 1)
	} else {
		atomic.StoreInt32(&m.autoStartLaunch, 0)
	}
}

func (m *Manager) isAutoStartLaunch() bool {
	return atomic.LoadInt32(&m.autoStartLaunch) == 1
}

// Init 初始化系统托盘
func (m *Manager) Init() {
	m.mutex.Lock()
	defer m.mutex.Unlock()

	// 检查是否已经初始化
	if !atomic.CompareAndSwapInt32(&m.initialized, 0, 1) {
		m.logDebug("托盘已经初始化，跳过重复初始化")
		return
	}

	m.logInfo("正在初始化系统托盘")

	// 启动监督协程：负责等待外壳就绪、运行 systray，并在消息循环异常退出后自动重建。
	m.superviseOnce.Do(func() {
		go m.supervise()
	})
}

// supervise 监督系统托盘实例，确保其在意外退出后能够自动恢复。
//
// 正常情况下 systray 的消息循环会一直阻塞直到进程退出；只有当消息循环因错误/外部原因
// 退出时，本协程才会重建实例。这能应对“开机自启动时外壳未就绪”以及“休眠唤醒/Explorer
// 重启后消息循环失效”导致的托盘永久失效问题。
func (m *Manager) supervise() {
	defer func() {
		if r := recover(); r != nil {
			m.logError("托盘监督协程发生panic: %v", r)
		}
	}()

	backoff := time.Second
	const maxBackoff = 30 * time.Second

	for {
		select {
		case <-m.done:
			return
		default:
		}
		if m.systrayBudgetExhausted() {
			m.logError("系统托盘已重建 %d 次仍未稳定，停止继续重建；请重启 FanControl 核心服务", atomic.LoadInt32(&m.instanceCount))
			return
		}

		ran := m.runSystrayInstance()

		select {
		case <-m.done:
			return
		default:
		}

		// 实例已退出但进程未请求退出，说明托盘消息循环异常终止，尝试重建。
		if ran > 60*time.Second {
			backoff = time.Second // 长时间正常运行后重置退避
		}
		m.logError("系统托盘消息循环已退出（运行时长 %v），%v 后尝试重建托盘", ran.Round(time.Second), backoff)

		select {
		case <-m.done:
			return
		case <-time.After(backoff):
		}

		if backoff < maxBackoff {
			backoff *= 2
			if backoff > maxBackoff {
				backoff = maxBackoff
			}
		}
	}
}

func firstRegisterSettleDelay(isAutoStart bool, uptime time.Duration) time.Duration {
	if isAutoStart {
		return trayAutoStartSettleDelay
	}
	if uptime <= trayLoginPhaseWindow {
		return trayFirstRegisterSettleDelay
	}
	return 0
}

// runSystrayInstance 运行一次完整的 systray 生命周期，阻塞直到消息循环退出，返回本次运行时长。
func (m *Manager) runSystrayInstance() (ran time.Duration) {
	defer func() {
		if r := recover(); r != nil {
			m.logError("托盘实例运行过程中发生panic: %v", r)
		}
	}()

	// 为本次实例创建独立的停止信号，旧实例的附属 goroutine 据此退出。
	instanceDone := make(chan struct{})
	m.instanceMu.Lock()
	m.instanceDone = instanceDone
	m.menuItems = nil
	m.curveMenuItems = make(map[string]*systray.MenuItem)
	m.instanceMu.Unlock()
	atomic.StoreInt32(&m.readyState, 0)

	// 等待 Windows 外壳就绪，避免 Shell_NotifyIcon(NIM_ADD) 在外壳未启动时失败。
	if !waitForShellReady(m.done, 60*time.Second) {
		close(instanceDone)
		return 0
	}

	// 开机阶段外壳窗口可能创建得很早，但通知区域尚未稳定，过早注册会导致图标被
	// 静默丢弃；自启动及登录初期首次启动均短暂等待其稳定，超时后仍继续尝试注册并
	// 由后续监控兜底，避免卡死在空等循环里。
	if atomic.LoadInt32(&m.autoStartSettled) == 0 {
		settle := firstRegisterSettleDelay(m.isAutoStartLaunch(), systemUptime())
		atomic.StoreInt32(&m.autoStartSettled, 1)
		if settle > 0 {
			m.logInfo("等待任务栏通知区域稳定 %v 后再注册系统托盘（自启动=%v）", settle, m.isAutoStartLaunch())
			if !waitForTraySettle(m.done, settle, trayAutoStartSettleTimeout) {
				select {
				case <-m.done:
					close(instanceDone)
					return 0
				default:
				}
				m.logInfo("任务栏通知区域未在 %v 内完全稳定，继续尝试注册系统托盘", trayAutoStartSettleTimeout)
			} else {
				select {
				case <-m.done:
					close(instanceDone)
					return 0
				default:
				}
				m.logInfo("任务栏通知区域已就绪，开始注册系统托盘")
			}
		}
	}

	select {
	case <-m.done:
		close(instanceDone)
		return 0
	default:
	}

	atomic.AddInt32(&m.instanceCount, 1)
	m.readyFalseSince.Store(time.Now().Unix())
	atomic.StoreInt32(&m.systrayRunning, 1)
	go m.watchStartupReadyTimeout(instanceDone)

	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	start := time.Now()
	func() {
		defer func() {
			if r := recover(); r != nil {
				m.logError("托盘消息循环发生panic: %v", r)
			}
		}()
		// onReady 由 systray 在内部 goroutine 触发；消息循环在此阻塞。
		systray.Run(m.onTrayReady, m.onTrayExit)
	}()
	ran = time.Since(start)

	atomic.StoreInt32(&m.systrayRunning, 0)
	atomic.StoreInt32(&m.readyState, 0)
	m.readyFalseSince.Store(time.Now().Unix())
	// 通知本实例的附属 goroutine 退出。
	close(instanceDone)
	return ran
}

func shouldAbortStalledStartupTray(elapsed, windowElapsed time.Duration, hasWindow bool) (bool, string) {
	if hasWindow && windowElapsed >= trayStartupWindowReadyGrace {
		return true, "托盘窗口已创建但启动初始化未就绪，立即重建"
	}
	if elapsed >= trayStartupReadyTimeout {
		return true, "托盘启动初始化未就绪，准备重建"
	}
	return false, ""
}

func (m *Manager) watchStartupReadyTimeout(instanceDone <-chan struct{}) {
	startedAt := time.Now()
	var windowSeenAt time.Time
	ticker := time.NewTicker(trayStartupReadyPollInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ticker.C:
		case <-instanceDone:
			return
		case <-m.done:
			return
		}

		if atomic.LoadInt32(&m.readyState) != 0 || atomic.LoadInt32(&m.systrayRunning) == 0 {
			return
		}

		now := time.Now()
		hasWindow := hasOwnSystrayWindow()
		var windowElapsed time.Duration
		if hasWindow {
			if windowSeenAt.IsZero() {
				windowSeenAt = now
			}
			windowElapsed = now.Sub(windowSeenAt)
		} else {
			windowSeenAt = time.Time{}
		}

		shouldAbort, reason := shouldAbortStalledStartupTray(now.Sub(startedAt), windowElapsed, hasWindow)
		if !shouldAbort {
			continue
		}
		if isShellReady() {
			m.abortStalledStartupTray(reason)
			return
		}
	}
}

// abortStalledStartupTray exits a startup systray.Run that stalled before onTrayReady.
// Unlike requestTrayRestart, it bypasses the 45s runtime throttle so autostart can retry
// promptly under supervise()'s exponential backoff until Explorer accepts NIM_ADD.
func (m *Manager) abortStalledStartupTray(reason string) {
	if atomic.LoadInt32(&m.readyState) != 0 || atomic.LoadInt32(&m.systrayRunning) == 0 {
		return
	}
	m.logError("系统托盘状态异常，准备重建: %s", reason)
	atomic.StoreInt32(&m.readyState, 0)
	go m.quitSystrayInstance()
}

// currentInstanceDone 返回当前实例的停止信号通道。
func (m *Manager) currentInstanceDone() <-chan struct{} {
	m.instanceMu.Lock()
	defer m.instanceMu.Unlock()
	return m.instanceDone
}

// onTrayReady 托盘准备就绪时的回调
func (m *Manager) onTrayReady() {
	defer func() {
		if r := recover(); r != nil {
			m.logError("托盘回调函数中发生panic: %v", r)
			atomic.StoreInt32(&m.readyState, 0)
		}
	}()

	m.logInfo("托盘回调函数已启动")

	if !allowTaskbarCreatedMessage() {
		m.logDebug("放行 TaskbarCreated 消息过滤器未生效，将依赖主动通知区域检测兜底")
	}

	if err := m.setupIcon(); err != nil {
		m.logError("设置托盘图标失败: %v", err)
		atomic.StoreInt32(&m.readyState, 0)
		m.quitSystrayInstance()
		return
	}

	// 左键单击托盘图标：显示主窗口；右键保持默认行为（打开托盘菜单）
	systray.SetOnTapped(func() {
		m.logDebug("托盘图标左键点击: 显示主窗口")
		if m.onShowWindow != nil {
			m.runTrayActionAsync("icon-show-window", &m.showWindowInFlight, m.onShowWindow)
		}
	})

	// 创建托盘菜单
	menuItems, err := m.createMenu()
	if err != nil {
		m.logError("创建托盘菜单失败: %v", err)
		atomic.StoreInt32(&m.readyState, 0)
		m.quitSystrayInstance()
		return
	}
	m.menuItems = menuItems
	instanceDone := m.currentInstanceDone()
	m.startUIWorker(instanceDone)

	atomic.StoreInt32(&m.readyState, 1)
	m.readyFalseSince.Store(0)
	m.lastIconRefresh.Store(time.Now().Unix())
	m.consecutiveFails.Store(0)
	m.missingIconAttempts.Store(0)
	m.missingIconLogged.Store(false)
	m.logInfo("系统托盘初始化完成")

	// 处理托盘菜单事件
	go m.handleMenuEvents(instanceDone)

	// 定期更新托盘菜单状态
	go m.updateMenuStatus(instanceDone)

	// 启动托盘健康监控（核验图标是否存在并在丢失时通过 NIM_ADD 恢复）
	go m.startIconHealthMonitor(instanceDone)

	// 监控 Explorer/通知区域重建及启动稳定窗口；必要时补发 TaskbarCreated，让 systray 执行 NIM_ADD。
	go m.startShellRestartMonitor(instanceDone)
}

// setupIcon 设置托盘图标
func (m *Manager) setupIcon() (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("设置托盘图标时发生panic: %v", r)
		}
	}()

	if len(m.iconData) == 0 {
		return fmt.Errorf("托盘图标数据为空")
	}
	if cacheErr := ensureSystrayTempIconFile(m.iconData); cacheErr != nil {
		m.logDebug("校验或修复托盘临时图标缓存失败: %v", cacheErr)
	}

	systray.SetIcon(m.iconData)
	systray.SetTitle(appmeta.AppName)
	systray.SetTooltip(appmeta.AppName + " - 运行中")
	return nil
}

// createMenu 创建托盘菜单
func (m *Manager) createMenu() (items *MenuItems, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("创建托盘菜单时发生panic: %v", r)
		}
	}()

	items = &MenuItems{}

	items.Show = systray.AddMenuItem("打开 FanControl", "显示 FanControl 主窗口")
	systray.AddSeparator()

	items.DeviceStatus = systray.AddMenuItem(deviceStatusTitle("", false, false), "查看散热器连接状态")
	items.DeviceStatus.Disable()

	items.CPUTemperature = systray.AddMenuItem("CPU 温度：无数据", "显示当前 CPU 温度")
	items.CPUTemperature.Disable()

	items.GPUTemperature = systray.AddMenuItem("GPU 温度：无数据", "显示当前 GPU 温度")
	items.GPUTemperature.Disable()

	items.CPUPower = systray.AddMenuItem("CPU 功耗：-- W", "显示当前 CPU 功耗")
	items.CPUPower.Disable()

	items.GPUPower = systray.AddMenuItem("GPU 功耗：-- W", "显示当前 GPU 功耗")
	items.GPUPower.Disable()

	items.FanSpeed = systray.AddMenuItem("风扇速度：无数据", "显示当前风扇速度")
	items.FanSpeed.Disable()
	items.CurveSelect = systray.AddMenuItem("温控曲线", "切换温控曲线")

	if m.getCurveOptions != nil {
		profiles, activeID := m.getCurveOptions()
		m.ensureCurveMenuItems(items.CurveSelect, profiles)
		m.updateCurveMenuSelection(activeID)
	}

	// 智能变频状态 - 获取当前配置状态
	autoControlEnabled := false
	if m.getStatus != nil {
		autoControlEnabled = m.getStatus().AutoControlState
	}
	items.AutoControl = systray.AddMenuItemCheckbox("智能温控", "启用或关闭智能温控", autoControlEnabled)

	systray.AddSeparator()
	items.Quit = systray.AddMenuItem("退出 FanControl", "完全退出本软件")

	return items, nil
}

// handleMenuEvents 处理托盘菜单事件
func (m *Manager) handleMenuEvents(instanceDone <-chan struct{}) {
	defer func() {
		if r := recover(); r != nil {
			m.logError("处理托盘菜单事件时发生panic: %v", r)
		}
	}()

	if m.menuItems == nil || m.menuItems.Show == nil || m.menuItems.AutoControl == nil || m.menuItems.Quit == nil {
		m.logError("托盘菜单未正确初始化，无法处理菜单事件")
		return
	}

	for {
		select {
		case <-m.menuItems.Show.ClickedCh:
			m.logDebug("托盘菜单: 显示主窗口")
			if m.onShowWindow != nil {
				m.runTrayActionAsync("menu-show-window", &m.showWindowInFlight, m.onShowWindow)
			}
		case <-m.menuItems.AutoControl.ClickedCh:
			m.logDebug("托盘菜单: 切换智能变频状态")
			if m.onToggleAuto != nil {
				m.runTrayActionAsync("menu-toggle-auto", &m.toggleAutoInFlight, func() {
					newState := m.onToggleAuto()
					m.enqueueUI("menu-toggle-auto-ui", func() {
						if m.menuItems == nil || m.menuItems.AutoControl == nil {
							return
						}
						if newState {
							m.menuItems.AutoControl.Check()
						} else {
							m.menuItems.AutoControl.Uncheck()
						}
					})
				})
			}
		case <-m.menuItems.Quit.ClickedCh:
			m.logInfo("托盘菜单: 用户请求退出应用")
			if m.onQuit != nil {
				m.runTrayActionAsync("menu-quit", &m.quitInFlight, m.onQuit)
			}
			return
		case <-instanceDone:
			return
		case <-m.done:
			return
		}
	}
}

// runTrayActionAsync 异步执行托盘动作，避免阻塞托盘消息处理
func (m *Manager) runTrayActionAsync(action string, inFlight *int32, fn func()) {
	if fn == nil {
		return
	}

	if inFlight != nil && !atomic.CompareAndSwapInt32(inFlight, 0, 1) {
		m.logDebug("托盘动作[%s]仍在执行，忽略重复触发", action)
		return
	}

	go func() {
		startedAt := time.Now()
		defer func() {
			if inFlight != nil {
				atomic.StoreInt32(inFlight, 0)
			}
			if r := recover(); r != nil {
				m.logError("托盘动作[%s]发生panic: %v", action, r)
			}

			d := time.Since(startedAt)
			if d > 800*time.Millisecond {
				m.logError("托盘动作[%s]执行耗时较长: %v", action, d)
			} else {
				m.logDebug("托盘动作[%s]执行完成: %v", action, d)
			}
		}()

		fn()
	}()
}

func formatPowerWatts(watts float64) string {
	if watts < 0.05 || math.IsNaN(watts) || math.IsInf(watts, 0) {
		return "-- W"
	}
	if watts < 10 {
		rounded := math.Round(watts*10) / 10
		if rounded <= 0 {
			return "-- W"
		}
		return fmt.Sprintf("%.1f W", rounded)
	}
	return fmt.Sprintf("%.0f W", math.Round(watts))
}

func formatFanSpeedForTray(speed uint16, unit string) string {
	if speed == 0 {
		return ""
	}
	unit = types.NormalizeFanSpeedUnit(unit)
	if types.IsRPMSpeedUnit(unit) {
		return fmt.Sprintf("%d %s", speed, types.FanSpeedDisplaySuffix(unit))
	}
	return fmt.Sprintf("%d%s", speed, types.FanSpeedDisplaySuffix(unit))
}

func formatTrayDeviceName(name string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		return "设备"
	}
	const maxRunes = 18
	runes := []rune(name)
	if len(runes) <= maxRunes {
		return name
	}
	return string(runes[:maxRunes]) + "…"
}

func deviceStatusTitle(deviceName string, connected, monitorOnly bool) string {
	if monitorOnly {
		return "仅监控模式：运行中"
	}
	statusText := "未连接"
	if connected {
		statusText = "已连接"
	}
	return fmt.Sprintf("%s：%s", formatTrayDeviceName(deviceName), statusText)
}

func formatTrayTemperaturePowerLine(label string, temp int, watts float64) string {
	tempText := "--°C"
	if temp > 0 {
		tempText = fmt.Sprintf("%d°C", temp)
	}
	return fmt.Sprintf("%s %s %s", label, tempText, formatPowerWatts(watts))
}

func formatTrayGPUTemperaturePowerLine(status Status) string {
	if status.GPUReadState == types.GPUReadStateNotPolled {
		return "GPU 未读取 0 W"
	}
	return formatTrayTemperaturePowerLine("GPU", status.GPUTemp, status.GPUPowerWatts)
}

func formatTrayTooltip(status Status, fanSpeedText string) string {
	modeText := "手动"
	if status.MonitorOnly {
		modeText = "仅监控"
	} else if status.AutoControlState {
		modeText = "智能"
	}
	lines := []string{fmt.Sprintf("%s %s", appmeta.AppName, modeText)}
	if !status.MonitorOnly && fanSpeedText != "" {
		lines = append(lines, fmt.Sprintf("风扇 %s", fanSpeedText))
	}
	lines = append(lines,
		formatTrayTemperaturePowerLine("CPU", status.CPUTemp, status.CPUPowerWatts),
		formatTrayGPUTemperaturePowerLine(status),
	)
	return strings.Join(lines, "\n")
}

// updateMenuStatus 定期更新托盘菜单状态
func (m *Manager) updateMenuStatus(instanceDone <-chan struct{}) {
	defer func() {
		if r := recover(); r != nil {
			m.logError("更新托盘菜单状态时发生panic: %v", r)
		}
	}()

	ticker := time.NewTicker(3 * time.Second)
	defer ticker.Stop()
	var lastApplied *trayMenuRenderState
	var lastMenuItems *MenuItems
	var lastKey trayStatusSnapshotKey
	var hasLastKey bool
	var lastCurveProfiles []CurveOption
	var lastCurveSig string

	for {
		select {
		case <-ticker.C:
			// 如果托盘不可用，跳过本次更新但不退出，等待恢复
			if atomic.LoadInt32(&m.readyState) == 0 || atomic.LoadInt32(&m.initialized) == 0 {
				continue
			}

			if m.getStatus == nil {
				continue
			}

			status := m.getStatus()
			if !trayCurveOptionsEqual(lastCurveProfiles, status.CurveProfiles) {
				lastCurveSig = trayCurveSignature(status.CurveProfiles)
				lastCurveProfiles = append(lastCurveProfiles[:0], status.CurveProfiles...)
			}
			key := makeTrayStatusSnapshotKey(status, lastCurveSig)
			if hasLastKey && key == lastKey {
				continue
			}

			fanSpeedText := formatFanSpeedForTray(status.CurrentRPM, status.SpeedUnit)
			state := trayMenuRenderState{
				deviceStatus: deviceStatusTitle(status.DeviceName, status.Connected, status.MonitorOnly),
				cpuTemp:      "CPU 温度：无数据",
				gpuTemp:      "GPU 温度：无数据",
				cpuPower:     fmt.Sprintf("CPU 功耗：%s", formatPowerWatts(status.CPUPowerWatts)),
				gpuPower:     fmt.Sprintf("GPU 功耗：%s", formatPowerWatts(status.GPUPowerWatts)),
				fanSpeed:     "风扇速度：无数据",
				curveTitle:   "温控曲线",
				autoTitle:    "智能温控",
				fanEnabled:   !status.MonitorOnly,
				curveEnabled: !status.MonitorOnly,
				autoEnabled:  !status.MonitorOnly,
				autoChecked:  !status.MonitorOnly && status.AutoControlState,
				curveSig:     lastCurveSig,
				activeCurve:  status.ActiveCurveProfileID,
			}
			if status.CPUTemp > 0 {
				state.cpuTemp = fmt.Sprintf("CPU 温度：%d°C", status.CPUTemp)
			}
			if status.GPUReadState == types.GPUReadStateNotPolled {
				state.gpuTemp = "GPU 温度：未读取"
			} else if status.GPUTemp > 0 {
				state.gpuTemp = fmt.Sprintf("GPU 温度：%d°C", status.GPUTemp)
			}
			if status.GPUReadState == types.GPUReadStateNotPolled {
				state.gpuPower = "GPU 功耗：0 W"
			}
			if status.MonitorOnly {
				state.fanSpeed = "风扇速度：仅监控不可用"
				state.curveTitle = "温控曲线（仅监控不可用）"
				state.autoTitle = "智能温控（仅监控不可用）"
			} else if fanSpeedText != "" {
				state.fanSpeed = fmt.Sprintf("风扇速度：%s", fanSpeedText)
			}
			if status.MonitorOnly || status.Connected {
				state.tooltip = formatTrayTooltip(status, fanSpeedText)
			} else {
				state.tooltip = appmeta.AppName + " - 设备未连接"
			}

			if m.enqueueUI("update-menu-status", func() {
				if m.menuItems == nil {
					return
				}

				previous := lastApplied
				if lastMenuItems != m.menuItems {
					previous = nil
					lastMenuItems = m.menuItems
				}
				if previous == nil || previous.deviceStatus != state.deviceStatus {
					m.menuItems.DeviceStatus.SetTitle(state.deviceStatus)
				}
				if previous == nil || previous.cpuTemp != state.cpuTemp {
					m.menuItems.CPUTemperature.SetTitle(state.cpuTemp)
				}
				if previous == nil || previous.gpuTemp != state.gpuTemp {
					m.menuItems.GPUTemperature.SetTitle(state.gpuTemp)
				}
				if m.menuItems.CPUPower != nil && (previous == nil || previous.cpuPower != state.cpuPower) {
					m.menuItems.CPUPower.SetTitle(state.cpuPower)
				}
				if m.menuItems.GPUPower != nil && (previous == nil || previous.gpuPower != state.gpuPower) {
					m.menuItems.GPUPower.SetTitle(state.gpuPower)
				}
				if previous == nil || previous.fanSpeed != state.fanSpeed {
					m.menuItems.FanSpeed.SetTitle(state.fanSpeed)
				}
				if previous == nil || previous.fanEnabled != state.fanEnabled {
					if state.fanEnabled {
						m.menuItems.FanSpeed.Enable()
					} else {
						m.menuItems.FanSpeed.Disable()
					}
				}
				if m.menuItems.CurveSelect != nil {
					if previous == nil || previous.curveTitle != state.curveTitle {
						m.menuItems.CurveSelect.SetTitle(state.curveTitle)
					}
					if previous == nil || previous.curveEnabled != state.curveEnabled {
						if state.curveEnabled {
							m.menuItems.CurveSelect.Enable()
						} else {
							m.menuItems.CurveSelect.Disable()
						}
					}
					if state.curveEnabled && (previous == nil || previous.curveSig != state.curveSig) {
						m.ensureCurveMenuItems(m.menuItems.CurveSelect, status.CurveProfiles)
					}
					if state.curveEnabled && (previous == nil || previous.activeCurve != state.activeCurve || previous.curveSig != state.curveSig) {
						m.updateCurveMenuSelection(state.activeCurve)
					}
				}
				if previous == nil || previous.autoTitle != state.autoTitle {
					m.menuItems.AutoControl.SetTitle(state.autoTitle)
				}
				if previous == nil || previous.autoEnabled != state.autoEnabled {
					if state.autoEnabled {
						m.menuItems.AutoControl.Enable()
					} else {
						m.menuItems.AutoControl.Disable()
					}
				}
				if state.autoEnabled && (previous == nil || previous.autoChecked != state.autoChecked) {
					if state.autoChecked {
						m.menuItems.AutoControl.Check()
					} else {
						m.menuItems.AutoControl.Uncheck()
					}
				}
				if previous == nil || previous.tooltip != state.tooltip {
					systray.SetTooltip(state.tooltip)
				}
				lastApplied = &state
			}) {
				lastKey = key
				hasLastKey = true
			}
		case <-instanceDone:
			return
		case <-m.done:
			return
		}
	}
}

// onTrayExit 托盘退出时的回调
//
// 注意：此处只清除就绪状态，不重置 initialized。initialized 表示托盘子系统（监督协程）
// 是否处于活动状态，仅在 Init/Quit 时变更；这样消息循环临时退出并被监督协程重建期间，
// 健康检查与状态上报仍能正确反映子系统在运行。
func (m *Manager) onTrayExit() {
	m.logDebug("托盘退出回调被触发")
	atomic.StoreInt32(&m.readyState, 0)
	m.readyFalseSince.Store(time.Now().Unix())
}

// startIconHealthMonitor 启动托盘图标健康监控
func (m *Manager) startIconHealthMonitor(instanceDone <-chan struct{}) {
	defer func() {
		if r := recover(); r != nil {
			m.logError("托盘图标健康监控发生panic: %v", r)
		}
	}()

	// 每30秒核验托盘图标是否仍存在于通知区域；若已丢失则通过 TaskbarCreated (NIM_ADD) 恢复。
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-ticker.C:
			if atomic.LoadInt32(&m.readyState) == 0 || atomic.LoadInt32(&m.initialized) == 0 {
				continue // 不退出，等待恢复
			}
			m.ensureTrayIconPresent("health-monitor", false)
		case <-instanceDone:
			return
		case <-m.done:
			return
		}
	}
}

func (m *Manager) startShellRestartMonitor(instanceDone <-chan struct{}) {
	defer func() {
		if r := recover(); r != nil {
			m.logError("托盘外壳重建监控发生panic: %v", r)
		}
	}()

	lastTray, lastPID := trayNotifyState()
	shellWasMissing := lastTray == 0
	startedAt := time.Now()

	// 注册后 500ms 先核验一次图标是否已被通知区域接收，应对登录期静默丢包。
	initVerifyTimer := time.NewTimer(500 * time.Millisecond)
	defer initVerifyTimer.Stop()

	ticker := time.NewTicker(trayStartupIconWatchInterval)
	defer ticker.Stop()
	steadyWatch := false

	for {
		select {
		case <-initVerifyTimer.C:
			if atomic.LoadInt32(&m.readyState) != 0 && atomic.LoadInt32(&m.initialized) != 0 {
				m.ensureTrayIconPresent("init-verify", false)
			}
		case <-ticker.C:
			if atomic.LoadInt32(&m.readyState) == 0 || atomic.LoadInt32(&m.initialized) == 0 {
				continue
			}

			currentTray, currentPID := trayNotifyState()
			if currentTray == 0 {
				if !shellWasMissing {
					m.logInfo("检测到 Windows 通知区域暂时不可用，等待恢复")
				}
				shellWasMissing = true
				continue
			}

			if lastTray == 0 {
				lastTray = currentTray
				lastPID = currentPID
				if shellWasMissing {
					shellWasMissing = false
					m.reannounceTrayIconAfterShellRestart(instanceDone, 0, 0, currentTray, currentPID)
					continue
				}
			}

			if shellWasMissing || currentTray != lastTray || (currentPID != 0 && currentPID != lastPID) {
				previousTray := lastTray
				previousPID := lastPID
				lastTray = currentTray
				lastPID = currentPID
				shellWasMissing = false
				m.reannounceTrayIconAfterShellRestart(instanceDone, previousTray, previousPID, currentTray, currentPID)
				continue
			}

			// 登录/启动初期（尤其是 Win11 XAML 任务栏延迟初始化）可能不销毁 TrayNotifyWnd
			// 句柄即丢失首次注册的图标；观察窗内通过 Shell_NotifyIconGetRect 主动校验，过窗后切到稳态间隔。
			if time.Since(startedAt) <= trayStartupIconWatchWindow {
				m.ensureTrayIconPresent("startup-watch", false)
			} else if !steadyWatch {
				ticker.Reset(trayShellRestartWatchInterval)
				steadyWatch = true
			}
		case <-instanceDone:
			return
		case <-m.done:
			return
		}
	}
}

func (m *Manager) reannounceTrayIconAfterShellRestart(instanceDone <-chan struct{}, previousTray uintptr, previousPID uint32, currentTray uintptr, currentPID uint32) {
	if !atomic.CompareAndSwapInt32(&m.shellReannounceInFlight, 0, 1) {
		return
	}
	m.missingIconAttempts.Store(0)

	go func() {
		defer atomic.StoreInt32(&m.shellReannounceInFlight, 0)
		defer func() {
			if r := recover(); r != nil {
				m.logError("重新注册托盘图标时发生panic: %v", r)
			}
		}()

		m.logInfo("检测到 Windows 通知区域重建（hwnd 0x%x/%d -> 0x%x/%d），等待稳定后恢复托盘图标", previousTray, previousPID, currentTray, currentPID)

		if !waitForTraySettle(m.done, trayShellRestartSettleDelay, trayShellRestartSettleTimeout) {
			// Explorer can keep rebuilding the notification area. Preserve the
			// existing reannounce attempt; the monitor will handle later changes.
			m.logInfo("通知区域未在期限内稳定，继续尝试补注册托盘图标")
		}

		select {
		case <-instanceDone:
			return
		case <-m.done:
			return
		default:
		}

		_ = allowTaskbarCreatedMessage()

		for attempt := 0; attempt < trayShellRestartReannounceAttempts; attempt++ {
			if attempt > 0 {
				if checked, present := trayIconPresent(); checked && present {
					m.missingIconLogged.Store(false)
					m.consecutiveFails.Store(0)
					m.lastIconRefresh.Store(time.Now().Unix())
					m.logInfo("系统托盘图标在通知区域重建后已恢复")
					return
				}
			}
			if !postTaskbarCreated() {
				m.logError("补发 TaskbarCreated 消息失败（第 %d/%d 次）", attempt+1, trayShellRestartReannounceAttempts)
			}
			m.refreshTrayIcon()

			if !shouldRetryTrayReannounce(attempt) {
				return
			}
			select {
			case <-instanceDone:
				return
			case <-m.done:
				return
			case <-time.After(time.Second):
			}
		}
	}()
}

func shouldRetryTrayReannounce(attempt int) bool {
	return attempt+1 < trayShellRestartReannounceAttempts
}

func missingIconReannounceCooldown(source string, force bool, attempts int32) time.Duration {
	if force {
		return 0
	}
	if (source == "health-monitor" || source == "health-stale") && attempts > 0 {
		shift := min(int(attempts), 4)
		backoff := (30 * time.Second) << shift
		if backoff > trayHealthMissingIconMaxBackoff {
			return trayHealthMissingIconMaxBackoff
		}
		return backoff
	}
	return trayMissingIconReannounceCooldown
}

func (m *Manager) ensureTrayIconPresent(source string, force bool) {
	if atomic.LoadInt32(&m.readyState) == 0 || !isShellReady() {
		return
	}

	checked, present := trayIconPresent()
	if checked && present {
		m.consecutiveFails.Store(0)
		m.missingIconAttempts.Store(0)
		m.lastIconRefresh.Store(time.Now().Unix())
		if m.missingIconLogged.Swap(false) {
			m.logInfo("系统托盘图标已恢复显示（%s）", source)
		}
		return
	}

	if !checked {
		if force || (source == "health-monitor" && !canVerifyTrayIconPresence()) {
			m.refreshTrayIcon()
		}
		return
	}

	now := time.Now().Unix()
	cooldown := missingIconReannounceCooldown(source, force, m.missingIconAttempts.Load())
	if cooldown > 0 {
		last := m.lastReannounceUnix.Load()
		if last > 0 && now-last < int64(cooldown/time.Second) {
			return
		}
		if !m.lastReannounceUnix.CompareAndSwap(last, now) {
			return
		}
	} else {
		m.lastReannounceUnix.Store(now)
	}

	if source == "health-monitor" || source == "health-stale" {
		m.missingIconAttempts.Add(1)
	}
	if !m.missingIconLogged.Swap(true) {
		m.logInfo("检测到系统托盘图标未在通知区域显示（%s），正在补注册（NIM_ADD）", source)
	}
	_ = allowTaskbarCreatedMessage()
	if !postTaskbarCreated() {
		m.logDebug("补发 TaskbarCreated 消息失败（%s）", source)
	}
	m.refreshTrayIcon()
}

// refreshTrayIcon 刷新托盘图标
func (m *Manager) refreshTrayIcon() {
	defer func() {
		if r := recover(); r != nil {
			m.logError("刷新托盘图标时发生panic: %v", r)
			m.consecutiveFails.Add(1)
		}
	}()

	queued := m.enqueueUI("refresh-tray-icon", func() {
		if len(m.iconData) == 0 {
			m.consecutiveFails.Add(1)
			m.logError("刷新托盘图标失败: 图标数据为空")
			return
		}
		if cacheErr := ensureSystrayTempIconFile(m.iconData); cacheErr != nil {
			m.logDebug("校验或修复托盘临时图标缓存失败: %v", cacheErr)
		}

		systray.SetIcon(m.iconData)

		m.consecutiveFails.Store(0)
		m.lastIconRefresh.Store(time.Now().Unix())

		m.logDebug("托盘图标已刷新")
	})

	if !queued {
		m.consecutiveFails.Add(1)
	}
}

func (m *Manager) startUIWorker(instanceDone <-chan struct{}) {
	go func() {
		defer func() {
			if r := recover(); r != nil {
				m.logError("托盘UI队列处理发生panic: %v", r)
			}
		}()

		for {
			select {
			case fn := <-m.uiQueue:
				if fn != nil {
					fn()
				}
			case <-instanceDone:
				return
			case <-m.done:
				return
			}
		}
	}()
}

func (m *Manager) enqueueUI(action string, fn func()) bool {
	if fn == nil {
		return false
	}

	select {
	case <-m.done:
		return false
	default:
	}

	wrapped := func() {
		defer func() {
			if r := recover(); r != nil {
				m.logError("托盘UI动作[%s]发生panic: %v", action, r)
			}
		}()
		fn()
	}

	select {
	case m.uiQueue <- wrapped:
		return true
	default:
		m.logError("托盘UI队列繁忙，丢弃动作: %s", action)
		return false
	}
}

// IsReady 检查托盘是否就绪
func (m *Manager) IsReady() bool {
	return atomic.LoadInt32(&m.readyState) == 1
}

// IsInitialized 检查托盘是否已初始化
func (m *Manager) IsInitialized() bool {
	return atomic.LoadInt32(&m.initialized) == 1
}

// Quit 退出托盘
func (m *Manager) Quit() {
	atomic.StoreInt32(&m.readyState, 0)

	m.mutex.Lock()
	select {
	case <-m.done:
		// 已经关闭
	default:
		close(m.done)
	}
	m.mutex.Unlock()

	m.quitSystrayInstance()
}

// RefreshIcon 主动刷新托盘图标。
//
// 主要用于系统从休眠/睡眠唤醒、或 Explorer 重启后，及时恢复通知区域图标，
// 避免出现图标丢失或显示异常。
func (m *Manager) RefreshIcon() {
	if atomic.LoadInt32(&m.initialized) == 0 {
		return
	}
	if atomic.LoadInt32(&m.readyState) == 0 {
		// 电源恢复或 Explorer 重建期间，systray 可能已经退出或卡在初始化阶段；
		// 仅在消息循环已进入 systray.Run 后才触发重启，避免过早调用 systray.Quit() 触发 panic。
		if isShellReady() && atomic.LoadInt32(&m.systrayRunning) == 1 {
			m.requestTrayRestart("主动刷新时托盘未就绪")
		}
		return
	}
	m.ensureTrayIconPresent("manual-refresh", true)
}

// CheckHealth 检查托盘健康状态
func (m *Manager) CheckHealth() {
	defer func() {
		if r := recover(); r != nil {
			m.logError("检查托盘健康状态时发生panic: %v", r)
		}
	}()

	// 如果托盘未初始化，无需检查
	if atomic.LoadInt32(&m.initialized) == 0 {
		return
	}
	if atomic.LoadInt32(&m.readyState) == 0 {
		m.recoverNotReadyTray()
		return
	}
	m.readyFalseSince.Store(0)

	// 检查图标是否长时间未刷新；若后台健康监控已在退避重试缺失图标则不再重复强制触发。
	lastRefresh := m.lastIconRefresh.Load()
	if lastRefresh > 0 && time.Now().Unix()-lastRefresh > 90 && m.missingIconAttempts.Load() == 0 {
		m.logInfo("检测到托盘图标长时间未刷新，尝试核验并恢复")
		m.ensureTrayIconPresent("health-stale", true)
	}

	// 如果连续失败，也强制核验恢复图标
	if m.consecutiveFails.Load() >= 3 {
		m.logError("检测到托盘连续失败，尝试核验并恢复图标")
		m.ensureTrayIconPresent("health-fails", true)
	}
}

func (m *Manager) recoverNotReadyTray() {
	if atomic.LoadInt32(&m.systrayRunning) == 0 {
		return
	}
	now := time.Now()
	first := m.readyFalseSince.Load()
	if first == 0 {
		m.readyFalseSince.CompareAndSwap(0, now.Unix())
		return
	}
	if now.Sub(time.Unix(first, 0)) < trayReadyRecoveryDelay || !isShellReady() {
		return
	}
	m.requestTrayRestart("ready=false 持续超时")
}

func (m *Manager) requestTrayRestart(reason string) {
	now := time.Now().Unix()
	last := m.lastRestartTry.Load()
	if last > 0 && now-last < int64(trayRestartThrottle/time.Second) {
		return
	}
	if !m.lastRestartTry.CompareAndSwap(last, now) {
		return
	}
	m.logError("系统托盘状态异常，准备重建: %s", reason)
	atomic.StoreInt32(&m.readyState, 0)
	go m.quitSystrayInstance()
}

func (m *Manager) systrayBudgetExhausted() bool {
	return atomic.LoadInt32(&m.instanceCount) >= maxSystrayInstances
}

// quitSystrayInstance bypasses fyne/systray's process-wide quitOnce during recovery.
func (m *Manager) quitSystrayInstance() {
	defer func() {
		if r := recover(); r != nil {
			m.logDebug("结束系统托盘消息循环时发生错误（可忽略）: %v", r)
		}
	}()
	if postSystrayClose() {
		return
	}
	if atomic.LoadInt32(&m.systrayRunning) == 0 {
		return
	}
	systray.Quit()
}

// 日志辅助方法
func (m *Manager) logInfo(format string, v ...any) {
	if m.logger != nil {
		m.logger.Info(format, v...)
	}
}

func (m *Manager) logError(format string, v ...any) {
	if m.logger != nil {
		m.logger.Error(format, v...)
	}
}

func (m *Manager) logDebug(format string, v ...any) {
	if m.logger != nil {
		m.logger.Debug(format, v...)
	}
}

func (m *Manager) ensureCurveMenuItems(parent *systray.MenuItem, options []CurveOption) {
	if parent == nil {
		return
	}

	if len(options) == 0 {
		if len(m.curveMenuItems) == 0 {
			emptyItem := parent.AddSubMenuItem("暂无可用曲线", "")
			emptyItem.Disable()
			m.curveMenuItems["__empty__"] = emptyItem
		}
		return
	}

	if empty, ok := m.curveMenuItems["__empty__"]; ok && empty != nil {
		empty.Hide()
		delete(m.curveMenuItems, "__empty__")
	}

	activeIDs := map[string]bool{}
	for _, option := range options {
		if option.ID != "" {
			activeIDs[option.ID] = true
		}
	}
	for id, item := range m.curveMenuItems {
		if id == "__empty__" || item == nil {
			continue
		}
		if !activeIDs[id] {
			item.Hide()
			delete(m.curveMenuItems, id)
		}
	}

	for _, option := range options {
		if option.ID == "" {
			continue
		}
		if existing, ok := m.curveMenuItems[option.ID]; ok && existing != nil {
			existing.Show()
			existing.SetTitle(option.Name)
			continue
		}

		item := parent.AddSubMenuItemCheckbox(option.Name, "切换温控曲线", false)
		m.curveMenuItems[option.ID] = item

		profileID := option.ID
		instanceDone := m.currentInstanceDone()
		go func(menuItem *systray.MenuItem, pid string, instanceDone <-chan struct{}) {
			for {
				select {
				case <-menuItem.ClickedCh:
					if m.onSetCurve == nil {
						continue
					}
					m.runTrayActionAsync("menu-set-curve", nil, func() {
						_ = m.onSetCurve(pid)
						m.enqueueUI("menu-set-curve-ui", func() {
							m.updateCurveMenuSelection(pid)
						})
					})
				case <-instanceDone:
					return
				case <-m.done:
					return
				}
			}
		}(item, profileID, instanceDone)
	}
}

func (m *Manager) updateCurveMenuSelection(activeID string) {
	for id, item := range m.curveMenuItems {
		if item == nil || id == "__empty__" {
			continue
		}
		if id == activeID {
			item.Check()
		} else {
			item.Uncheck()
		}
	}
}
