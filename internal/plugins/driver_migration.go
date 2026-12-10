package plugins

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

func MigrateLegacyDeviceDrivers(legacyDir, driversDir, coreVersion string) error {
	migrationMarker := filepath.Join(driversDir, ".legacy-drivers-migrated")
	if _, err := os.Lstat(migrationMarker); err == nil {
		return nil
	} else if !os.IsNotExist(err) {
		return err
	}
	oldRoot, err := os.Lstat(legacyDir)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if !oldRoot.IsDir() {
		return fmt.Errorf("旧设备驱动目录不可用: %s", legacyDir)
	}
	infos, manifests := DiscoverExternalWithDev(legacyDir, nil, CurrentPlatform(), coreVersion)
	var migrationErr error
	foundDriver := false
	for _, info := range infos {
		manifest, valid := manifests[info.ID]
		if !info.Supported || !valid || manifest.Driver == nil || strings.EqualFold(info.ID, "PawnIO") {
			continue
		}
		source, err := os.Lstat(info.Path)
		if err != nil || !source.IsDir() {
			continue
		}
		if err := os.MkdirAll(driversDir, 0o755); err != nil {
			return errors.Join(migrationErr, err)
		}
		newRoot, err := os.Lstat(driversDir)
		if err != nil {
			return errors.Join(migrationErr, err)
		}
		if !newRoot.IsDir() {
			return errors.Join(migrationErr, fmt.Errorf("设备驱动目录不可用: %s", driversDir))
		}
		foundDriver = true
		target := filepath.Join(driversDir, info.ID)
		if _, err := os.Lstat(target); err == nil {
			continue
		} else if !os.IsNotExist(err) {
			migrationErr = errors.Join(migrationErr, err)
			continue
		}
		if err := os.Rename(info.Path, target); err != nil {
			migrationErr = errors.Join(migrationErr, fmt.Errorf("迁移 %s: %w", info.ID, err))
		}
	}
	if migrationErr == nil && foundDriver {
		return os.WriteFile(migrationMarker, nil, 0o644)
	}
	return migrationErr
}
