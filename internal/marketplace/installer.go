package marketplace

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/Eureka-o/FanControlPortable/internal/ghmirror"
	"github.com/Eureka-o/FanControlPortable/internal/plugins"
	"github.com/Eureka-o/FanControlPortable/internal/theme"
)

const (
	MaxPackageDownloadBytes = 64 << 20
	MaxZipEntryCount        = 2000
	MaxExtractedBytes       = 256 << 20
	MaxLuaDriverSourceBytes = 256 << 10
)

var deviceDriverPackageMu sync.Mutex

// DownloadAndVerify fetches a .zip package from remote URL or local file path and checks its SHA256.
func DownloadAndVerify(
	ctx context.Context,
	location string,
	expectedSHA256 string,
	clientFactory HTTPClientFactory,
	onProgress func(received, total int64),
) (zipPath string, actualSHA256 string, cleanup func(), err error) {
	tempDir, err := os.MkdirTemp("", "fancontrol-mkt-*")
	if err != nil {
		return "", "", func() {}, fmt.Errorf("创建临时目录失败: %w", err)
	}
	cleanup = func() {
		_ = os.RemoveAll(tempDir)
	}

	destZip := filepath.Join(tempDir, "package.zip")
	expected := strings.ToLower(strings.TrimSpace(expectedSHA256))
	if isRemoteURL(location) {
		sha, dlErr := downloadRemoteZip(ctx, location, expected, destZip, clientFactory, onProgress)
		if dlErr != nil {
			cleanup()
			return "", "", func() {}, dlErr
		}
		actualSHA256 = sha
	} else {
		localZip := resolveLocalPath(location)
		sha, copyErr := copyLocalZip(localZip, destZip, onProgress)
		if copyErr != nil {
			cleanup()
			return "", "", func() {}, copyErr
		}
		actualSHA256 = sha
		if expected != "" && !strings.EqualFold(actualSHA256, expected) {
			cleanup()
			return "", "", func() {}, fmt.Errorf("安装包 SHA256 校验失败: 期望 %s，实际 %s", expected, actualSHA256)
		}
	}

	return destZip, actualSHA256, cleanup, nil
}

func downloadRemoteZip(
	ctx context.Context,
	rawURL string,
	expectedSHA256 string,
	destPath string,
	clientFactory HTTPClientFactory,
	onProgress func(received, total int64),
) (string, error) {
	candidates := mirrorCandidateBuilder(rawURL)
	routes := ghmirror.BuildDownloadRoutes(
		candidates,
		resolveClient(clientFactory, false),
		resolveClient(clientFactory, true),
	)
	_, shaHex, _, err := ghmirror.RaceDownload(ctx, routes, destPath, ghmirror.RaceDownloadOptions{
		Headers: map[string]string{
			"User-Agent": "FanControl-Marketplace",
		},
		MaxBytes: MaxPackageDownloadBytes,
		ValidateHeader: func(prefix []byte, resp *http.Response) error {
			if !hasZipMagic(prefix) {
				ct := ""
				if resp != nil {
					ct = strings.TrimSpace(resp.Header.Get("Content-Type"))
				}
				return fmt.Errorf("响应不是有效的 ZIP 安装包 (Content-Type: %s)", ct)
			}
			return nil
		},
		ValidateFile: func(_ string, actualSHA string, _ int64) error {
			if expectedSHA256 != "" && !strings.EqualFold(actualSHA, expectedSHA256) {
				return fmt.Errorf("安装包 SHA256 校验失败: 期望 %s，实际 %s", expectedSHA256, actualSHA)
			}
			return nil
		},
		OnProgress: onProgress,
	})
	if err != nil {
		return "", fmt.Errorf("下载包失败: %w", err)
	}
	return shaHex, nil
}

func hasZipMagic(prefix []byte) bool {
	if len(prefix) < 4 {
		return false
	}
	return prefix[0] == 'P' && prefix[1] == 'K' &&
		((prefix[2] == 0x03 && prefix[3] == 0x04) ||
			(prefix[2] == 0x05 && prefix[3] == 0x06) ||
			(prefix[2] == 0x07 && prefix[3] == 0x08))
}

func copyLocalZip(srcPath, destPath string, onProgress func(received, total int64)) (string, error) {
	info, err := os.Stat(srcPath)
	if err != nil {
		return "", fmt.Errorf("打开本地安装包失败: %w", err)
	}
	if info.Size() > MaxPackageDownloadBytes {
		return "", fmt.Errorf("安装包体积超过限制 (%d 字节)", info.Size())
	}
	f, err := os.Open(srcPath)
	if err != nil {
		return "", fmt.Errorf("打开本地安装包失败: %w", err)
	}
	defer f.Close()
	return streamToFileWithHash(f, info.Size(), destPath, onProgress)
}

func streamToFileWithHash(src io.Reader, total int64, destPath string, onProgress func(received, total int64)) (string, error) {
	out, err := os.Create(destPath)
	if err != nil {
		return "", fmt.Errorf("创建下载文件失败: %w", err)
	}
	defer out.Close()

	hasher := sha256.New()
	limited := io.LimitReader(src, MaxPackageDownloadBytes+1)
	buf := make([]byte, 32*1024)
	var received int64
	for {
		n, readErr := limited.Read(buf)
		if n > 0 {
			received += int64(n)
			if received > MaxPackageDownloadBytes {
				return "", fmt.Errorf("下载包超过大小限制 (%d MiB)", MaxPackageDownloadBytes>>20)
			}
			if _, wErr := out.Write(buf[:n]); wErr != nil {
				return "", fmt.Errorf("写入下载文件失败: %w", wErr)
			}
			_, _ = hasher.Write(buf[:n])
			if onProgress != nil {
				onProgress(received, total)
			}
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			return "", fmt.Errorf("读取下载流失败: %w", readErr)
		}
	}
	return hex.EncodeToString(hasher.Sum(nil)), nil
}

// SafeExtractZip validates zip archive entries (Zip Slip, symlinks, file count, total bytes)
// and strips a redundant single top-level wrapper folder when manifest sits one level down.
func SafeExtractZip(zipPath, destDir string) error {
	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		return fmt.Errorf("无效的 ZIP 安装包: %w", err)
	}
	defer zr.Close()

	if len(zr.File) == 0 {
		return fmt.Errorf("ZIP 安装包为空")
	}
	if len(zr.File) > MaxZipEntryCount {
		return fmt.Errorf("ZIP 文件数量超过限制 (%d)", MaxZipEntryCount)
	}

	stripPrefix := detectSingleRootStripPrefix(zr.File)

	var totalBytes uint64
	resolvedDest, err := filepath.Abs(destDir)
	if err != nil {
		return err
	}

	for _, f := range zr.File {
		if f.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("ZIP 不允许包含符号链接: %s", f.Name)
		}
		cleanZipName := filepath.ToSlash(filepath.Clean(strings.ReplaceAll(f.Name, `\`, `/`)))
		if cleanZipName == "." || cleanZipName == "" {
			continue
		}
		if strings.HasPrefix(cleanZipName, "/") || strings.HasPrefix(cleanZipName, "..") || strings.Contains(cleanZipName, ":") {
			return fmt.Errorf("检测到越界 ZIP 路径: %s", f.Name)
		}

		relName := cleanZipName
		if stripPrefix != "" {
			if relName == strings.TrimSuffix(stripPrefix, "/") {
				continue
			}
			relName = strings.TrimPrefix(relName, stripPrefix)
		}
		if relName == "" || relName == "." {
			continue
		}

		localName := filepath.FromSlash(relName)
		if !filepath.IsLocal(localName) {
			return fmt.Errorf("无效的 ZIP 路径: %s", f.Name)
		}
		targetPath := filepath.Join(resolvedDest, localName)
		relCheck, relErr := filepath.Rel(resolvedDest, targetPath)
		if relErr != nil || relCheck == ".." || strings.HasPrefix(relCheck, ".."+string(filepath.Separator)) || filepath.IsAbs(relCheck) {
			return fmt.Errorf("检测到 Zip Slip 路径穿越: %s", f.Name)
		}

		if isZipDirEntry(f) {
			if mkErr := os.MkdirAll(targetPath, 0o755); mkErr != nil {
				return mkErr
			}
			continue
		}

		if mkErr := os.MkdirAll(filepath.Dir(targetPath), 0o755); mkErr != nil {
			return mkErr
		}

		rc, openErr := f.Open()
		if openErr != nil {
			return openErr
		}
		out, createErr := os.OpenFile(targetPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
		if createErr != nil {
			_ = rc.Close()
			return createErr
		}
		n, copyErr := io.CopyN(out, rc, int64(MaxExtractedBytes-totalBytes)+1)
		_ = rc.Close()
		closeErr := out.Close()
		totalBytes += uint64(n)
		if copyErr != nil && copyErr != io.EOF {
			return fmt.Errorf("解压文件失败 (%s): %w", relName, copyErr)
		}
		if closeErr != nil {
			return closeErr
		}
		if totalBytes > MaxExtractedBytes {
			return fmt.Errorf("ZIP 解压总大小超过限制 (%d MiB)", MaxExtractedBytes>>20)
		}
	}
	return nil
}

func isZipDirEntry(f *zip.File) bool {
	return f.FileInfo().IsDir() || strings.HasSuffix(f.Name, "/") || strings.HasSuffix(f.Name, `\`)
}

func detectSingleRootStripPrefix(files []*zip.File) string {
	hasRootManifest := false
	singleTopDir := ""
	allUnderSameDir := true

	for _, f := range files {
		norm := strings.TrimPrefix(filepath.ToSlash(filepath.Clean(strings.ReplaceAll(f.Name, `\`, `/`))), "./")
		if norm == "" || norm == "." {
			continue
		}
		if norm == "plugin.json" || norm == "theme.json" {
			hasRootManifest = true
		}
		parts := strings.SplitN(norm, "/", 2)
		if len(parts) < 2 && !isZipDirEntry(f) {
			allUnderSameDir = false
		}
		top := parts[0]
		if singleTopDir == "" {
			singleTopDir = top
		} else if singleTopDir != top {
			allUnderSameDir = false
		}
	}

	if hasRootManifest || !allUnderSameDir || singleTopDir == "" {
		return ""
	}
	return singleTopDir + "/"
}

// DetectZipKind inspects a local package zip and reports whether it is a "device-driver", "plugin", or "theme".
func DetectZipKind(zipPath string) (string, error) {
	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		return "", fmt.Errorf("打开 ZIP 失败: %w", err)
	}
	defer zr.Close()

	stripPrefix := detectSingleRootStripPrefix(zr.File)
	var pluginManifestFile *zip.File
	hasTheme := false
	for _, f := range zr.File {
		if isZipDirEntry(f) {
			continue
		}
		norm := filepath.ToSlash(filepath.Clean(strings.ReplaceAll(f.Name, `\`, `/`)))
		if stripPrefix != "" {
			norm = strings.TrimPrefix(norm, stripPrefix)
		}
		switch norm {
		case "plugin.json":
			pluginManifestFile = f
		case "theme.json":
			hasTheme = true
		}
	}
	if pluginManifestFile != nil {
		if rc, openErr := pluginManifestFile.Open(); openErr == nil {
			raw, readErr := io.ReadAll(io.LimitReader(rc, 256<<10))
			_ = rc.Close()
			if readErr == nil {
				var probe struct {
					Category string          `json:"category"`
					Driver   json.RawMessage `json:"driver"`
				}
				if json.Unmarshal(raw, &probe) == nil {
					if strings.EqualFold(strings.TrimSpace(probe.Category), plugins.CategoryDeviceDriver) ||
						(len(probe.Driver) > 0 && string(probe.Driver) != "null") {
						return "device-driver", nil
					}
				}
			}
		}
		return "plugin", nil
	}
	if hasTheme {
		return "theme", nil
	}
	return "", fmt.Errorf("压缩包根目录下缺少 plugin.json 或 theme.json")
}

// InstallPluginFromZip extracts, validates, and installs (or stages for restart) an external plugin.
func InstallPluginFromZip(
	zipPath string,
	pluginsDir string,
	expectedID string,
	platform string,
	coreVersion string,
	currentlyLoadedInproc bool,
) (*InstallResult, error) {
	if strings.TrimSpace(pluginsDir) == "" {
		return nil, fmt.Errorf("插件目录未配置")
	}
	if err := os.MkdirAll(pluginsDir, 0o755); err != nil {
		return nil, fmt.Errorf("创建插件目录失败: %w", err)
	}

	unpackTemp, err := os.MkdirTemp(pluginsDir, ".unpack-*")
	if err != nil {
		return nil, fmt.Errorf("创建解压临时目录失败: %w", err)
	}
	cleanupTemp := true
	defer func() {
		if cleanupTemp {
			_ = os.RemoveAll(unpackTemp)
		}
	}()

	if err := SafeExtractZip(zipPath, unpackTemp); err != nil {
		return nil, err
	}

	info, manifest, err := plugins.InspectPluginDirLooseID(unpackTemp, platform, coreVersion)
	if err != nil {
		return nil, fmt.Errorf("插件校验失败: %w", err)
	}
	if expectedID != "" && manifest.ID != expectedID {
		return nil, fmt.Errorf("插件包 ID (%s) 与目标 (%s) 不一致", manifest.ID, expectedID)
	}

	targetDir := filepath.Join(pluginsDir, manifest.ID)
	isInproc := info.Runtime == plugins.RuntimeInprocDLL
	_, targetStatErr := os.Stat(targetDir)
	targetExists := targetStatErr == nil

	if isInproc && (currentlyLoadedInproc || targetExists) {
		if err := plugins.StagePluginDir(pluginsDir, manifest.ID, unpackTemp); err != nil {
			return nil, err
		}
		cleanupTemp = false
		return &InstallResult{
			Kind:            "plugin",
			ID:              manifest.ID,
			Name:            manifest.Name,
			Version:         manifest.Version,
			Runtime:         info.Runtime,
			RestartRequired: true,
			Message:         "进程内插件更新已暂存，重启核心服务后生效",
		}, nil
	}

	backupDir := filepath.Join(pluginsDir, ".bak-"+manifest.ID)
	_ = os.RemoveAll(backupDir)
	if targetExists {
		if err := os.Rename(targetDir, backupDir); err != nil {
			return nil, fmt.Errorf("备份现有插件目录失败: %w", err)
		}
	}
	if err := os.Rename(unpackTemp, targetDir); err != nil {
		if targetExists {
			_ = os.Rename(backupDir, targetDir)
		}
		return nil, fmt.Errorf("安装插件目录失败: %w", err)
	}
	cleanupTemp = false
	_ = os.RemoveAll(backupDir)

	restartRequired := isInproc
	msg := "插件安装完成"
	if restartRequired {
		msg = "进程内插件已安装，重启核心服务后生效"
	}
	return &InstallResult{
		Kind:            "plugin",
		ID:              manifest.ID,
		Name:            manifest.Name,
		Version:         manifest.Version,
		Runtime:         info.Runtime,
		RestartRequired: restartRequired,
		Message:         msg,
	}, nil
}

// UninstallPlugin deletes a sidecar/frontend plugin immediately or stages inproc-dll deletion for restart.
func UninstallPlugin(pluginsDir, configDir, pluginID string, isLoadedInproc, removeData bool) (*InstallResult, error) {
	if strings.TrimSpace(pluginsDir) == "" {
		return nil, fmt.Errorf("插件目录未配置")
	}
	if !plugins.IsValidPluginID(pluginID) {
		return nil, fmt.Errorf("无效的插件 ID: %q", pluginID)
	}
	if isLoadedInproc {
		if err := plugins.MarkPluginPendingDelete(pluginsDir, pluginID, removeData); err != nil {
			return nil, err
		}
		return &InstallResult{
			Kind:            "plugin",
			ID:              pluginID,
			RestartRequired: true,
			Message:         "进程内插件已标记卸载，重启核心服务后生效",
		}, nil
	}

	root, err := os.OpenRoot(pluginsDir)
	if err != nil {
		return nil, fmt.Errorf("打开插件目录失败: %w", err)
	}
	defer root.Close()
	exists, err := installedPackageDirectory(root, pluginID)
	if err != nil {
		return nil, err
	}
	if !exists {
		return nil, fmt.Errorf("未找到已安装的外部插件目录: %s", pluginID)
	}
	if err := root.RemoveAll(pluginID); err != nil {
		return nil, fmt.Errorf("删除插件目录失败: %w", err)
	}
	if removeData && strings.TrimSpace(configDir) != "" {
		_ = plugins.RemovePluginData(configDir, pluginID)
	}
	return &InstallResult{
		Kind:            "plugin",
		ID:              pluginID,
		RestartRequired: false,
		Message:         "插件已卸载",
	}, nil
}

// ValidateDeviceDriverPackageID checks an ID before it can address an installed driver directory.
func ValidateDeviceDriverPackageID(id string) error {
	if !plugins.IsValidPluginID(id) || strings.EqualFold(id, "PawnIO") {
		return fmt.Errorf("无效的外部设备驱动 ID: %q", id)
	}
	return nil
}

// DeviceDriverPackageLifecycle brackets the filesystem change with the Core runtime lifecycle.
type DeviceDriverPackageLifecycle struct {
	// ValidateLuaSource runs after package/entry checks and before any installed
	// directory is moved.
	ValidateLuaSource func(driverID, scriptName, source string) error
	Prepare           func(id string) error
	Finish            func(id string) error
	Restore           func(id string) error
}

// InstallDeviceDriverFromZip validates the complete package before preparing its runtime for replacement.
func InstallDeviceDriverFromZip(zipPath, driversDir, expectedID, platform, coreVersion string, lifecycle DeviceDriverPackageLifecycle) (*InstallResult, error) {
	if expectedID != "" {
		if err := ValidateDeviceDriverPackageID(expectedID); err != nil {
			return nil, err
		}
	}
	if strings.TrimSpace(driversDir) == "" {
		return nil, fmt.Errorf("设备驱动目录未配置")
	}
	if err := os.MkdirAll(driversDir, 0o755); err != nil {
		return nil, fmt.Errorf("创建设备驱动目录失败: %w", err)
	}
	stagedDir, err := os.MkdirTemp(driversDir, ".driver-unpack-*")
	if err != nil {
		return nil, fmt.Errorf("创建设备驱动解压目录失败: %w", err)
	}
	defer os.RemoveAll(stagedDir)

	if err := SafeExtractZip(zipPath, stagedDir); err != nil {
		return nil, err
	}
	info, manifest, err := plugins.InspectPluginDirLooseID(stagedDir, platform, coreVersion)
	if err != nil {
		return nil, fmt.Errorf("设备驱动校验失败: %w", err)
	}
	if err := ValidateDeviceDriverPackageID(manifest.ID); err != nil {
		return nil, err
	}
	if expectedID != "" && manifest.ID != expectedID {
		return nil, fmt.Errorf("设备驱动包 ID (%s) 与目标 (%s) 不一致", manifest.ID, expectedID)
	}
	if info.Category != plugins.CategoryDeviceDriver || (info.Runtime != plugins.RuntimeLuaDriver && info.Runtime != plugins.RuntimeSidecar) {
		return nil, fmt.Errorf("安装包必须包含 Lua 或 Sidecar 设备驱动")
	}
	if info.Runtime == plugins.RuntimeLuaDriver {
		source, err := readLuaDriverSource(filepath.Join(stagedDir, filepath.FromSlash(manifest.Entry)))
		if err != nil {
			return nil, fmt.Errorf("设备驱动脚本读取失败: %w", err)
		}
		if lifecycle.ValidateLuaSource == nil {
			return nil, fmt.Errorf("核心不支持 Lua 设备驱动脚本校验，已取消安装")
		}
		if err := lifecycle.ValidateLuaSource(manifest.ID, manifest.Entry, source); err != nil {
			return nil, fmt.Errorf("设备驱动脚本校验失败: %w", err)
		}
	}

	if err := changeDeviceDriverPackage(driversDir, manifest.ID, filepath.Base(stagedDir), lifecycle); err != nil {
		return nil, err
	}
	return &InstallResult{
		Kind:    "driver",
		ID:      manifest.ID,
		Name:    manifest.Name,
		Version: manifest.Version,
		Runtime: info.Runtime,
		Message: "设备驱动安装完成",
	}, nil
}

func readLuaDriverSource(path string) (string, error) {
	info, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	if info.IsDir() {
		return "", fmt.Errorf("入口是目录")
	}
	if info.Size() > MaxLuaDriverSourceBytes {
		return "", fmt.Errorf("脚本超过大小限制 (%d bytes)", MaxLuaDriverSourceBytes)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	if len(raw) > MaxLuaDriverSourceBytes {
		return "", fmt.Errorf("脚本超过大小限制 (%d bytes)", MaxLuaDriverSourceBytes)
	}
	return string(raw), nil
}

// UninstallDeviceDriver removes the package only after Core successfully reloads the driver directory.
func UninstallDeviceDriver(driversDir, id string, lifecycle DeviceDriverPackageLifecycle) (*InstallResult, error) {
	if err := changeDeviceDriverPackage(driversDir, id, "", lifecycle); err != nil {
		return nil, err
	}
	return &InstallResult{Kind: "driver", ID: id, Message: "设备驱动已卸载"}, nil
}

func changeDeviceDriverPackage(driversDir, id, stagedName string, lifecycle DeviceDriverPackageLifecycle) error {
	if err := ValidateDeviceDriverPackageID(id); err != nil {
		return err
	}
	if strings.TrimSpace(driversDir) == "" {
		return fmt.Errorf("设备驱动目录未配置")
	}

	deviceDriverPackageMu.Lock()
	defer deviceDriverPackageMu.Unlock()

	root, err := os.OpenRoot(driversDir)
	if err != nil {
		return fmt.Errorf("打开设备驱动目录失败: %w", err)
	}
	defer root.Close()

	exists, err := installedPackageDirectory(root, id)
	if err != nil {
		return err
	}
	if !exists && stagedName == "" {
		return fmt.Errorf("未找到已安装的设备驱动目录: %s", id)
	}

	var backupName string
	var oldMoved, newMoved bool
	if exists {
		backupDir, err := os.MkdirTemp(driversDir, ".driver-backup-*")
		if err != nil {
			return fmt.Errorf("创建设备驱动备份目录失败: %w", err)
		}
		backupName = filepath.Join(filepath.Base(backupDir), "package")
		defer func() {
			if !oldMoved {
				_ = root.RemoveAll(filepath.Dir(backupName))
			}
		}()
	}

	restore := func(cause error) error {
		if newMoved {
			cause = errors.Join(cause, lifecycle.Prepare(id))
			if err := root.Rename(id, stagedName); err != nil {
				if oldMoved {
					return errors.Join(cause, fmt.Errorf("撤回新设备驱动失败，旧驱动备份位于 %s: %w", filepath.Join(driversDir, backupName), err))
				}
				return errors.Join(cause, fmt.Errorf("撤回新设备驱动失败: %w", err))
			}
		}
		if oldMoved {
			if err := root.Rename(backupName, id); err != nil {
				return errors.Join(cause, fmt.Errorf("恢复旧设备驱动失败，备份位于 %s: %w", filepath.Join(driversDir, backupName), err))
			}
			oldMoved = false
		}
		return errors.Join(cause, lifecycle.Restore(id))
	}

	if err := lifecycle.Prepare(id); err != nil {
		return restore(err)
	}
	if exists {
		if err := root.Rename(id, backupName); err != nil {
			return restore(fmt.Errorf("备份现有设备驱动失败: %w", err))
		}
		oldMoved = true
	}
	if stagedName != "" {
		if err := root.Rename(stagedName, id); err != nil {
			return restore(fmt.Errorf("安装设备驱动目录失败: %w", err))
		}
		newMoved = true
	}
	if err := lifecycle.Finish(id); err != nil {
		return restore(err)
	}
	oldMoved = false
	return nil
}

func installedPackageDirectory(root *os.Root, id string) (bool, error) {
	info, err := root.Lstat(id)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("检查安装包目录失败: %w", err)
	}
	// Check junctions as well as symlinks before treating the entry as a package directory.
	parent, parentErr := filepath.EvalSymlinks(root.Name())
	resolved, resolveErr := filepath.EvalSymlinks(filepath.Join(root.Name(), id))
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 || parentErr != nil || resolveErr != nil || resolved != filepath.Join(parent, id) {
		return false, fmt.Errorf("无效的安装包目录: %s", id)
	}
	return true, nil
}

// InstallThemeFromZip validates theme.json + theme.css and atomically installs into themesDir/<id>.
func InstallThemeFromZip(zipPath, themesDir, expectedID string) (*InstallResult, error) {
	if strings.TrimSpace(themesDir) == "" {
		return nil, fmt.Errorf("主题目录未配置")
	}
	if err := os.MkdirAll(themesDir, 0o755); err != nil {
		return nil, fmt.Errorf("创建主题目录失败: %w", err)
	}

	unpackTemp, err := os.MkdirTemp(themesDir, ".unpack-*")
	if err != nil {
		return nil, fmt.Errorf("创建主题临时目录失败: %w", err)
	}
	cleanupTemp := true
	defer func() {
		if cleanupTemp {
			_ = os.RemoveAll(unpackTemp)
		}
	}()

	if err := SafeExtractZip(zipPath, unpackTemp); err != nil {
		return nil, err
	}

	rawMeta, err := os.ReadFile(filepath.Join(unpackTemp, "theme.json"))
	if err != nil {
		return nil, fmt.Errorf("缺少 theme.json: %w", err)
	}
	var meta theme.Meta
	if err := json.Unmarshal(rawMeta, &meta); err != nil {
		return nil, fmt.Errorf("解析 theme.json 失败: %w", err)
	}
	meta.ID = strings.TrimSpace(meta.ID)
	meta.Name = strings.TrimSpace(meta.Name)
	meta.Version = strings.TrimSpace(meta.Version)
	if meta.ID == "" || strings.ContainsAny(meta.ID, `/\..`) {
		return nil, fmt.Errorf("无效的主题 ID: %s", meta.ID)
	}
	if expectedID != "" && meta.ID != expectedID {
		return nil, fmt.Errorf("主题包 ID (%s) 与目标 (%s) 不一致", meta.ID, expectedID)
	}
	if meta.Name == "" {
		meta.Name = meta.ID
	}
	cssBytes, err := os.ReadFile(filepath.Join(unpackTemp, "theme.css"))
	if err != nil || len(strings.TrimSpace(string(cssBytes))) == 0 {
		return nil, fmt.Errorf("主题包缺少有效的 theme.css")
	}

	targetDir := filepath.Join(themesDir, meta.ID)
	backupDir := filepath.Join(themesDir, ".bak-"+meta.ID)
	_ = os.RemoveAll(backupDir)
	_, targetStatErr := os.Stat(targetDir)
	targetExists := targetStatErr == nil
	if targetExists {
		if err := os.Rename(targetDir, backupDir); err != nil {
			return nil, fmt.Errorf("备份现有主题失败: %w", err)
		}
	}
	if err := os.Rename(unpackTemp, targetDir); err != nil {
		if targetExists {
			_ = os.Rename(backupDir, targetDir)
		}
		return nil, fmt.Errorf("安装主题失败: %w", err)
	}
	cleanupTemp = false
	_ = os.RemoveAll(backupDir)

	return &InstallResult{
		Kind:            "theme",
		ID:              meta.ID,
		Name:            meta.Name,
		Version:         meta.Version,
		RestartRequired: false,
		Message:         "主题安装完成，可立即切换使用",
	}, nil
}

// UninstallTheme removes an installed theme folder under themesDir.
func UninstallTheme(themesDir, themeID string) error {
	id := strings.TrimSpace(themeID)
	if id == "" || strings.ContainsAny(id, `/\..`) {
		return fmt.Errorf("无效的主题 ID: %s", themeID)
	}
	if strings.TrimSpace(themesDir) == "" {
		return fmt.Errorf("主题目录未配置")
	}
	targetDir := filepath.Join(themesDir, id)
	if _, err := os.Stat(targetDir); os.IsNotExist(err) {
		return fmt.Errorf("主题未安装于当前目录: %s", id)
	}
	return os.RemoveAll(targetDir)
}
