package guiapp

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	goruntime "runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Eureka-o/FanControlPortable/internal/appmeta"
	"github.com/Eureka-o/FanControlPortable/internal/ipc"
	"github.com/wailsapp/wails/v2/pkg/options"
	wailsruntime "github.com/wailsapp/wails/v2/pkg/runtime"
)

var wailsContext *context.Context
var wailsAppInstance *App
var ensureCoreServiceRunningMu sync.Mutex
var monitorOnlySession atomic.Bool
var skipBatteryMonitorOnlySession atomic.Bool

const coreServiceReadyWait = 10 * time.Second

// SetMonitorOnlySession keeps the temporary homepage choice across a core restart.
func SetMonitorOnlySession(enabled bool) {
	monitorOnlySession.Store(enabled)
}

// SetSkipBatteryAutoMonitorOnly suppresses startup battery auto monitor-only
// across a core restart (used when explicitly exiting monitor-only mode).
func SetSkipBatteryAutoMonitorOnly(enabled bool) {
	skipBatteryMonitorOnlySession.Store(enabled)
}

// SetWailsContext 保存当前 Wails 上下文，供单实例回调恢复窗口使用。
func SetWailsContext(ctx context.Context) {
	wailsContext = &ctx
}

// SetWailsApp 注册 GUI App 实例，供单实例回调唤醒时恢复隐藏状态与遥测。
func SetWailsApp(app *App) {
	wailsAppInstance = app
}

// OnSecondInstanceLaunch 处理第二个 GUI 实例启动时的窗口恢复逻辑。
func OnSecondInstanceLaunch(secondInstanceData options.SecondInstanceData) {
	log := ensureGUILogger()
	log.Infof("检测到第二个实例启动，参数: %s, 工作目录: %s", strings.Join(secondInstanceData.Args, ","), secondInstanceData.WorkingDirectory)

	if wailsContext != nil {
		wailsruntime.WindowUnminimise(*wailsContext)
		if wailsAppInstance != nil {
			wailsAppInstance.ShowWindow()
		} else {
			wailsruntime.WindowShow(*wailsContext)
			restorePendingWindowMaximise(*wailsContext)
		}
		wailsruntime.WindowSetAlwaysOnTop(*wailsContext, true)
		go func() {
			time.Sleep(1 * time.Second)
			wailsruntime.WindowSetAlwaysOnTop(*wailsContext, false)
		}()

		wailsruntime.EventsEmit(*wailsContext, "secondInstanceLaunch", secondInstanceData.Args)
	}
}

// EnsureCoreServiceRunning 确保核心服务正在运行。
func EnsureCoreServiceRunning() bool {
	ensureCoreServiceRunningMu.Lock()
	defer ensureCoreServiceRunningMu.Unlock()

	log := ensureGUILogger()
	exePath, err := os.Executable()
	if err == nil {
		tempDir := os.TempDir()
		if strings.HasPrefix(exePath, tempDir) {
			log.Info("检测到绑定生成模式，跳过核心服务启动")
			return true
		}
	}

	if ipc.CheckCoreServiceReady() {
		log.Info("核心服务已经在运行")
		return true
	}
	if ipc.CheckCoreServiceRunning() {
		log.Info("核心服务命名管道已存在，等待服务完成初始化...")
		return waitForCoreServiceReady(coreServiceReadyWait)
	}

	log.Info("核心服务未运行，正在启动...")
	if err != nil {
		log.Errorf("获取可执行文件路径失败: %v", err)
		return false
	}

	exeDir := filepath.Dir(exePath)
	corePath := appmeta.FirstExistingPath(appmeta.CoreExecutableCandidates(exeDir))
	if corePath == "" {
		log.Errorf("核心服务程序不存在: %v", appmeta.CoreExecutableCandidates(exeDir))
		return false
	}

	cmd := exec.Command(corePath)
	configureCoreCommand(cmd)
	if monitorOnlySession.Load() {
		cmd.Args = append(cmd.Args, "--monitor-only-session")
	}
	if skipBatteryMonitorOnlySession.Load() {
		cmd.Args = append(cmd.Args, "--no-battery-monitor-only")
	}
	if err := cmd.Start(); err != nil {
		log.Errorf("启动核心服务失败: %v", err)
		return false
	}

	log.Infof("核心服务已启动，PID: %d", cmd.Process.Pid)
	if cmd.Process != nil {
		cmd.Process.Release()
	}

	if waitForCoreServiceReady(coreServiceReadyWait) {
		monitorOnlySession.Store(false)
		skipBatteryMonitorOnlySession.Store(false)
		return true
	}
	log.Warn("等待核心服务就绪超时（10秒）")
	return false
}

func waitForCoreServiceReady(timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for {
		if ipc.CheckCoreServiceReady() {
			return true
		}
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return false
		}
		if remaining > 100*time.Millisecond {
			remaining = 100 * time.Millisecond
		}
		time.Sleep(remaining)
	}
}

// DefaultFrameless reports whether the desktop window should use the custom Windows frame.
func DefaultFrameless() bool {
	return goruntime.GOOS == "windows"
}
