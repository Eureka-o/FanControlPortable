package main

import (
	_ "embed"
	"fmt"
	"os"
	"os/signal"
	"runtime"
	"runtime/debug"
	"syscall"

	"github.com/Eureka-o/FanControlPortable/internal/autostart"
	"github.com/Eureka-o/FanControlPortable/internal/coreapp"
)

//go:embed icon.ico
var iconData []byte

func main() {
	// 后台常驻进程限制调度器并发与堆膨胀倍率，并在 24MiB 设软上限以压低空闲 RSS；
	// 常驻稳态分配极低，收紧阈值对 CPU 开销可忽略不计。
	if runtime.NumCPU() > 2 {
		runtime.GOMAXPROCS(2)
	}
	debug.SetGCPercent(40)
	debug.SetMemoryLimit(24 << 20)

	if autostart.IsInstallAutoStartRequest(os.Args[1:]) {
		os.Exit(runInstallAutoStart())
	}

	closeFatalOutput, fatalLogPath := setupFatalOutput()
	defer closeFatalOutput()
	if fatalLogPath != "" {
		fmt.Fprintf(os.Stderr, "fatal output: %s\n", fatalLogPath)
	}

	releaseInstanceLock, alreadyRunning, err := acquireCoreInstanceLock()
	if err != nil {
		fmt.Fprintf(os.Stderr, "acquire core instance lock: %v\n", err)
		os.Exit(1)
	}
	if alreadyRunning {
		return
	}
	defer releaseInstanceLock()

	var app *coreapp.CoreApp

	defer func() {
		if r := recover(); r != nil {
			coreapp.CapturePanic(app, "main", r)

			if app != nil {
				func() {
					defer func() {
						if stopPanic := recover(); stopPanic != nil {
							coreapp.CapturePanic(app, "main.Stop", stopPanic)
						}
					}()
					app.Stop()
				}()
			}

			os.Exit(1)
		}
	}()

	// 检测命令行参数
	debugMode := false
	isAutoStart := false
	monitorOnlySession := false
	skipBatteryAutoMonitorOnly := false

	for _, arg := range os.Args {
		switch arg {
		case "--debug", "/debug", "-debug":
			debugMode = true
		case "--autostart", "/autostart", "-autostart":
			isAutoStart = true
		case "--monitor-only-session":
			monitorOnlySession = true
		case "--no-battery-monitor-only":
			skipBatteryAutoMonitorOnly = true
		}
	}

	// 创建核心应用
	app = coreapp.NewCoreApp(debugMode, isAutoStart, iconData)
	if monitorOnlySession {
		app.SetSessionMonitorOnly(true)
	}
	if skipBatteryAutoMonitorOnly {
		app.SetSkipBatteryAutoMonitorOnly(true)
	}

	// 启动应用
	if err := app.Start(); err != nil {
		panic(fmt.Sprintf("启动核心服务失败: %v", err))
	}

	// 等待退出信号
	sigChan := make(chan os.Signal, 1)
	signal.Notify(sigChan, syscall.SIGINT, syscall.SIGTERM)

	select {
	case <-sigChan:
		app.LogInfo("收到系统退出信号")
	case <-app.QuitChan():
		app.LogInfo("收到应用退出请求")
	}

	app.Stop()
}
