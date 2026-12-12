package driver

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

var driverIDPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)

// DriverSettingsPath returns the isolated per-driver settings path <configDir>/driver-settings/<driverID>.json.
func DriverSettingsPath(configDir, driverID string) (string, error) {
	id := strings.TrimSpace(driverID)
	if !driverIDPattern.MatchString(id) {
		return "", fmt.Errorf("无效的设备驱动 ID: %s", driverID)
	}
	base := strings.TrimSpace(configDir)
	if base == "" {
		return "", fmt.Errorf("配置目录为空")
	}
	return filepath.Join(filepath.Clean(base), "driver-settings", id+".json"), nil
}

// LoadDriverSettings loads saved driver settings overlaid onto schema defaults.
func LoadDriverSettings(configDir, driverID string, schema []SettingField) (map[string]any, error) {
	result := make(map[string]any, len(schema))
	allowed := make(map[string]struct{}, len(schema))
	for _, field := range schema {
		if field.Key == "" {
			continue
		}
		allowed[field.Key] = struct{}{}
		if field.Default != nil {
			result[field.Key] = field.Default
		}
	}

	settingsPath, err := DriverSettingsPath(configDir, driverID)
	if err != nil {
		return result, err
	}
	raw, err := os.ReadFile(settingsPath)
	if err != nil {
		if os.IsNotExist(err) {
			return result, nil
		}
		return result, fmt.Errorf("读取设备驱动设置失败: %w", err)
	}

	var stored map[string]any
	if err := json.Unmarshal(raw, &stored); err != nil {
		return result, fmt.Errorf("解析设备驱动设置失败: %w", err)
	}
	for k, v := range stored {
		if schema != nil {
			if _, exists := allowed[k]; !exists {
				continue
			}
		}
		result[k] = v
	}
	return result, nil
}

// SaveDriverSettings atomically writes driver settings to <configDir>/driver-settings/<driverID>.json.
func SaveDriverSettings(configDir, driverID string, values map[string]any) error {
	settingsPath, err := DriverSettingsPath(configDir, driverID)
	if err != nil {
		return err
	}
	dir := filepath.Dir(settingsPath)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("创建设备驱动设置目录失败: %w", err)
	}
	if values == nil {
		values = map[string]any{}
	}
	payload, err := json.MarshalIndent(values, "", "  ")
	if err != nil {
		return fmt.Errorf("序列化设备驱动设置失败: %w", err)
	}
	payload = append(payload, '\n')

	tempFile, err := os.CreateTemp(dir, ".driver-settings-*.tmp")
	if err != nil {
		return fmt.Errorf("创建设备驱动设置临时文件失败: %w", err)
	}
	tempPath := tempFile.Name()
	cleanupTemp := true
	defer func() {
		if cleanupTemp {
			_ = os.Remove(tempPath)
		}
	}()

	if _, err := tempFile.Write(payload); err != nil {
		_ = tempFile.Close()
		return fmt.Errorf("写入设备驱动设置失败: %w", err)
	}
	if err := tempFile.Close(); err != nil {
		return fmt.Errorf("关闭设备驱动设置临时文件失败: %w", err)
	}
	if err := os.Rename(tempPath, settingsPath); err != nil {
		return fmt.Errorf("保存设备驱动设置失败: %w", err)
	}
	cleanupTemp = false
	return nil
}

// DeleteDriverSettings removes stored settings for driverID when uninstalling a driver with removeData.
func DeleteDriverSettings(configDir, driverID string) error {
	settingsPath, err := DriverSettingsPath(configDir, driverID)
	if err != nil {
		return err
	}
	base := strings.TrimSpace(configDir)
	rel, err := filepath.Rel(base, settingsPath)
	if err != nil {
		return err
	}
	root, err := os.OpenRoot(base)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	defer root.Close()
	if err := root.Remove(rel); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}
