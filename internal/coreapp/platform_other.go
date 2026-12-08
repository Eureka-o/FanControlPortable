//go:build !windows

package coreapp

import "fmt"

func (a *CoreApp) ReinstallPawnIO() (map[string]any, error) {
	return nil, fmt.Errorf("当前平台不支持 PawnIO 重装")
}

func launchGUI() error {
	return fmt.Errorf("当前平台不支持启动 GUI")
}
