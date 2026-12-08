package notifier

import (
	"path/filepath"
	"testing"

	toast "git.sr.ht/~jackmordaunt/go-toast/v2"
	"github.com/Eureka-o/FanControlPortable/internal/appmeta"
)

func TestNotifyBuildsExpectedToastAndSkipsEmptyMessage(t *testing.T) {
	var pushed []*toast.Notification
	m := &Manager{
		iconPath: filepath.Join("testdata", "icon.ico"),
		pushFunc: func(n *toast.Notification) error {
			copyNotif := *n
			pushed = append(pushed, &copyNotif)
			return nil
		},
	}

	m.Notify("ignored", "   ")
	if len(pushed) != 0 {
		t.Fatalf("empty message should not push notification, got %d", len(pushed))
	}

	m.Notify("   ", "  智能变频已开启  ")
	m.Notify("  FanControl 快捷键  ", "温控曲线已切换: 静音")

	if len(pushed) != 2 {
		t.Fatalf("pushed count = %d, want 2", len(pushed))
	}

	wantIcon, err := filepath.Abs(m.iconPath)
	if err != nil {
		t.Fatalf("filepath.Abs() err = %v", err)
	}

	if pushed[0].AppID != appmeta.AppName ||
		pushed[0].Title != "功能变动" ||
		pushed[0].Body != "智能变频已开启" ||
		pushed[0].Icon != wantIcon ||
		pushed[0].Duration != toast.Short ||
		pushed[0].Audio != toast.Silent {
		t.Fatalf("unexpected default-title notification: %+v", pushed[0])
	}

	if pushed[1].Title != "FanControl 快捷键" || pushed[1].Body != "温控曲线已切换: 静音" {
		t.Fatalf("unexpected custom-title notification: %+v", pushed[1])
	}
}
