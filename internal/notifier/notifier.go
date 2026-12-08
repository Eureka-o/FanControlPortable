package notifier

import (
	"os"
	"path/filepath"
	"strings"
	"sync"

	toast "git.sr.ht/~jackmordaunt/go-toast/v2"
	"github.com/Eureka-o/FanControlPortable/internal/appmeta"
	"github.com/Eureka-o/FanControlPortable/internal/types"
)

// Manager 发送系统桌面通知。
type Manager struct {
	logger      types.Logger
	iconPath    string
	appDataOnce sync.Once
	pushFunc    func(*toast.Notification) error
}

func NewManager(logger types.Logger, iconData []byte) *Manager {
	return &Manager{
		logger:   logger,
		iconPath: ensureNotificationIcon(iconData, logger),
	}
}

func (m *Manager) Notify(title, message string) {
	notification, ok := m.buildNotification(title, message)
	if !ok {
		return
	}

	push := m.pushFunc
	if push == nil {
		m.appDataOnce.Do(func() {
			if err := toast.SetAppData(toast.AppData{
				AppID:    notification.AppID,
				IconPath: notification.Icon,
			}); err != nil && m.logger != nil {
				m.logger.Debug("注册通知应用元数据失败: %v", err)
			}
		})
		push = func(n *toast.Notification) error {
			return n.Push()
		}
	}

	if err := push(&notification); err != nil {
		if m.logger != nil {
			m.logger.Debug("系统通知发送失败: %v", err)
		}
	}
}

func (m *Manager) buildNotification(title, message string) (toast.Notification, bool) {
	title = strings.TrimSpace(title)
	message = strings.TrimSpace(message)
	if message == "" {
		return toast.Notification{}, false
	}

	toastTitle := "功能变动"
	if title != "" {
		toastTitle = title
	}

	iconPath := strings.TrimSpace(m.iconPath)
	if iconPath != "" {
		if absPath, err := filepath.Abs(iconPath); err == nil {
			iconPath = absPath
		}
	}

	return toast.Notification{
		AppID:    appmeta.AppName,
		Title:    toastTitle,
		Body:     message,
		Icon:     iconPath,
		Duration: toast.Short,
		Audio:    toast.Silent,
	}, true
}

func ensureNotificationIcon(iconData []byte, logger types.Logger) string {
	if len(iconData) == 0 {
		return ""
	}

	cacheDir, err := os.UserCacheDir()
	if err != nil || cacheDir == "" {
		cacheDir = os.TempDir()
	}

	iconDir := filepath.Join(cacheDir, appmeta.NotificationCacheDir)
	if err := os.MkdirAll(iconDir, 0755); err != nil {
		if logger != nil {
			logger.Debug("创建通知图标缓存目录失败: %v", err)
		}
		return ""
	}

	iconPath := filepath.Join(iconDir, "notify-icon.ico")
	if err := os.WriteFile(iconPath, iconData, 0644); err != nil {
		if logger != nil {
			logger.Debug("写入通知图标缓存失败: %v", err)
		}
		return ""
	}

	return iconPath
}
