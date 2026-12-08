package guiapp

import (
	"time"
)

const (
	ipcWatchdogInterval       = 5 * time.Second
	ipcWatchdogHiddenInterval = 30 * time.Second
)

func nextIPCWatchdogInterval(hidden, connected bool) time.Duration {
	if hidden && connected {
		return ipcWatchdogHiddenInterval
	}
	return ipcWatchdogInterval
}

func (a *App) watchdogWakeCh() chan struct{} {
	a.watchdogWakeMu.Lock()
	defer a.watchdogWakeMu.Unlock()
	if a.watchdogWake == nil {
		a.watchdogWake = make(chan struct{}, 1)
	}
	return a.watchdogWake
}

func (a *App) wakeIPCWatchdog() {
	if a == nil {
		return
	}
	select {
	case a.watchdogWakeCh() <- struct{}{}:
	default:
	}
}

func (a *App) startIPCWatchdog() {
	stopCh := a.shutdownChan()
	wakeCh := a.watchdogWakeCh()
	var ctxDone <-chan struct{}
	if a.ctx != nil {
		ctxDone = a.ctx.Done()
	}

	go func() {
		defer func() {
			if recovered := recover(); recovered != nil {
				guiLogger.Errorf("IPC 看护协程发生 panic: %v", recovered)
			}
		}()
		connected := a.ipcClient != nil && a.ipcClient.IsConnected()
		timer := time.NewTimer(nextIPCWatchdogInterval(a.windowHidden.Load(), connected))
		defer timer.Stop()
		for {
			select {
			case <-stopCh:
				return
			case <-ctxDone:
				return
			case <-wakeCh:
				if !timer.Stop() {
					select {
					case <-timer.C:
					default:
					}
				}
				connected = a.ipcClient != nil && a.ipcClient.IsConnected()
				timer.Reset(nextIPCWatchdogInterval(a.windowHidden.Load(), connected))
			case <-timer.C:
				if a.shuttingDown.Load() {
					return
				}
				if a.ctx != nil && a.ipcClient != nil && !a.ipcClient.IsConnected() {
					a.reconnectCore()
				}
				a.maybeRunPeriodicMemoryReclaim(time.Now())
				connected = a.ipcClient != nil && a.ipcClient.IsConnected()
				timer.Reset(nextIPCWatchdogInterval(a.windowHidden.Load(), connected))
			}
		}
	}()
}

func (a *App) reconnectCore() {
	if a.shuttingDown.Load() {
		return
	}
	if err := a.ensureIPCConnected(); err != nil {
		guiLogger.Warnf("IPC 看护重连失败: %v", err)
		a.emitCoreServiceError(err.Error())
		return
	}
	guiLogger.Info("IPC 看护重连成功，请求前端重新同步核心状态")
	a.emitCoreServiceOK()
	a.emitCoreResynced()
}

func (a *App) emitCoreResynced() {
	a.emit("core-resynced", nil)
}
