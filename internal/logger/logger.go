// Package logger 提供基于 zap 的日志记录功能
package logger

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"gopkg.in/natefinch/lumberjack.v2"
)

var utf8BOM = []byte{0xEF, 0xBB, 0xBF}

// utf8BOMWriteSyncer wraps a lumberjack logger and writes a UTF-8 BOM whenever a
// new or empty log file is started so Windows viewers decode Chinese reliably.
type utf8BOMWriteSyncer struct {
	mu       sync.Mutex
	filename string
	target   *lumberjack.Logger
}

func newUTF8BOMWriteSyncer(filename string, target *lumberjack.Logger) *utf8BOMWriteSyncer {
	return &utf8BOMWriteSyncer{filename: filename, target: target}
}

func (w *utf8BOMWriteSyncer) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	if w.filename != "" {
		if info, err := os.Stat(w.filename); os.IsNotExist(err) || (err == nil && info.Size() == 0) {
			if _, bomErr := w.target.Write(utf8BOM); bomErr != nil {
				return 0, bomErr
			}
		}
	}
	return w.target.Write(p)
}

func (w *utf8BOMWriteSyncer) Sync() error {
	return nil
}

func (w *utf8BOMWriteSyncer) Close() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.target != nil {
		return w.target.Close()
	}
	return nil
}

func bracketLevelEncoder(lvl zapcore.Level, enc zapcore.PrimitiveArrayEncoder) {
	switch lvl {
	case zapcore.DebugLevel:
		enc.AppendString("[DEBUG]")
	case zapcore.InfoLevel:
		enc.AppendString("[INFO ]")
	case zapcore.WarnLevel:
		enc.AppendString("[WARN ]")
	case zapcore.ErrorLevel:
		enc.AppendString("[ERROR]")
	case zapcore.DPanicLevel, zapcore.PanicLevel:
		enc.AppendString("[PANIC]")
	case zapcore.FatalLevel:
		enc.AppendString("[FATAL]")
	default:
		enc.AppendString("[" + lvl.CapitalString() + "]")
	}
}

func isInteractiveTerminal(file *os.File) bool {
	if file == nil {
		return false
	}
	info, err := file.Stat()
	if err != nil {
		return false
	}
	return (info.Mode() & os.ModeCharDevice) != 0
}

func newConsoleCore(atom zapcore.LevelEnabler, file *os.File) zapcore.Core {
	cfg := zapcore.EncoderConfig{
		TimeKey:          "time",
		LevelKey:         "level",
		NameKey:          "logger",
		CallerKey:        "caller",
		FunctionKey:      zapcore.OmitKey,
		MessageKey:       "msg",
		StacktraceKey:    "stacktrace",
		LineEnding:       zapcore.DefaultLineEnding,
		ConsoleSeparator: " | ",
		EncodeLevel:      bracketLevelEncoder,
		EncodeTime:       zapcore.TimeEncoderOfLayout("2006-01-02 15:04:05.000"),
		EncodeDuration:   zapcore.StringDurationEncoder,
		EncodeCaller:     zapcore.ShortCallerEncoder,
	}
	if isInteractiveTerminal(file) {
		cfg.EncodeLevel = zapcore.CapitalColorLevelEncoder
	}
	return zapcore.NewCore(zapcore.NewConsoleEncoder(cfg), zapcore.AddSync(file), atom)
}

// CustomLogger zap 日志记录器封装
type CustomLogger struct {
	logger    *zap.Logger
	sugar     *zap.SugaredLogger
	debugMode *atomic.Bool
	logDir    string
	atom      zap.AtomicLevel
	appLog    *lumberjack.Logger
	debugLog  *lumberjack.Logger
}

// NewCustomLogger 创建新的日志记录器（核心服务用：`app_<日期>.log`）。
func NewCustomLogger(debugMode bool, installDir string) (*CustomLogger, error) {
	return newLogger(debugMode, installDir, "app", "debug")
}

// NewPrefixedLogger 与 NewCustomLogger 相同，但主/调试日志文件名带前缀。
func NewPrefixedLogger(debugMode bool, installDir, prefix string) (*CustomLogger, error) {
	return newLogger(debugMode, installDir, prefix, prefix+"_debug")
}

func newLogger(debugMode bool, installDir, appName, debugName string) (*CustomLogger, error) {
	logDir := defaultLogDir(installDir)
	if err := os.MkdirAll(logDir, 0755); err != nil {
		return nil, fmt.Errorf("创建日志目录失败: %v", err)
	}

	// 主日志文件路径
	day := time.Now().Format("2006-01-02")
	logFilePath := filepath.Join(logDir, fmt.Sprintf("%s_%s.log", appName, day))
	debugFilePath := filepath.Join(logDir, fmt.Sprintf("%s_%s.log", debugName, day))

	// 创建日志轮转配置
	appLogRotate := &lumberjack.Logger{
		Filename:   logFilePath,
		MaxSize:    10, // MB
		MaxBackups: 7,
		MaxAge:     7, // 天
		Compress:   true,
	}

	debugLogRotate := &lumberjack.Logger{
		Filename:   debugFilePath,
		MaxSize:    10,
		MaxBackups: 7,
		MaxAge:     7,
		Compress:   true,
	}

	// 编码器配置（人类可读纯文本格式，无 ANSI 转义序列）
	encoderConfig := zapcore.EncoderConfig{
		TimeKey:          "time",
		LevelKey:         "level",
		NameKey:          "logger",
		CallerKey:        "caller",
		FunctionKey:      zapcore.OmitKey,
		MessageKey:       "msg",
		StacktraceKey:    "stacktrace",
		LineEnding:       zapcore.DefaultLineEnding,
		ConsoleSeparator: " | ",
		EncodeLevel:      bracketLevelEncoder,
		EncodeTime:       zapcore.TimeEncoderOfLayout("2006-01-02 15:04:05.000"),
		EncodeDuration:   zapcore.StringDurationEncoder,
		EncodeCaller:     zapcore.ShortCallerEncoder,
	}

	// 设置日志级别
	atom := zap.NewAtomicLevel()
	debugEnabled := &atomic.Bool{}
	debugEnabled.Store(debugMode)
	if debugMode {
		atom.SetLevel(zapcore.DebugLevel)
	} else {
		atom.SetLevel(zapcore.InfoLevel)
	}

	fileEncoder := zapcore.NewConsoleEncoder(encoderConfig)
	appSyncer := newUTF8BOMWriteSyncer(logFilePath, appLogRotate)
	debugSyncer := newUTF8BOMWriteSyncer(debugFilePath, debugLogRotate)

	appCore := zapcore.NewCore(
		fileEncoder,
		appSyncer,
		zap.LevelEnablerFunc(func(lvl zapcore.Level) bool {
			return lvl >= zapcore.InfoLevel
		}),
	)

	debugCore := zapcore.NewCore(
		fileEncoder,
		debugSyncer,
		zap.LevelEnablerFunc(func(lvl zapcore.Level) bool {
			return debugEnabled.Load() && lvl < zapcore.InfoLevel
		}),
	)

	// 控制台输出核心（重定向到文件时自动剥离 ANSI 颜色码）
	consoleCore := newConsoleCore(atom, os.Stdout)

	// 合并核心
	core := zapcore.NewTee(appCore, debugCore, consoleCore)

	// 创建 logger
	logger := zap.New(core, zap.AddCaller(), zap.AddCallerSkip(1))
	sugar := logger.Sugar()

	return &CustomLogger{
		logger:    logger,
		sugar:     sugar,
		debugMode: debugEnabled,
		logDir:    logDir,
		atom:      atom,
		appLog:    appLogRotate,
		debugLog:  debugLogRotate,
	}, nil
}

func defaultLogDir(installDir string) string {
	return filepath.Join(installDir, "logs")
}

// Info 记录信息日志
func (l *CustomLogger) Info(format string, v ...any) {
	l.sugar.Infof(format, v...)
}

// Error 记录错误日志
func (l *CustomLogger) Error(format string, v ...any) {
	l.sugar.Errorf(format, v...)
}

// Debug 记录调试日志
func (l *CustomLogger) Debug(format string, v ...any) {
	l.sugar.Debugf(format, v...)
}

// Warn 记录警告日志
func (l *CustomLogger) Warn(format string, v ...any) {
	l.sugar.Warnf(format, v...)
}

// Fatal 记录致命错误日志并退出
func (l *CustomLogger) Fatal(format string, v ...any) {
	l.sugar.Fatalf(format, v...)
}

// Close 关闭日志
func (l *CustomLogger) Close() {
	if l.logger != nil {
		_ = l.logger.Sync()
	}
	if l.appLog != nil {
		_ = l.appLog.Close()
	}
	if l.debugLog != nil {
		_ = l.debugLog.Close()
	}
}

// CleanOldLogs 清理旧日志文件（保留7天）
func (l *CustomLogger) CleanOldLogs() {
	files, err := os.ReadDir(l.logDir)
	if err != nil {
		return
	}

	cutoff := time.Now().AddDate(0, 0, -7) // 7天前
	for _, file := range files {
		if strings.HasSuffix(file.Name(), ".log") || strings.HasSuffix(file.Name(), ".log.gz") {
			info, err := file.Info()
			if err != nil {
				continue
			}
			if info.ModTime().Before(cutoff) {
				os.Remove(filepath.Join(l.logDir, file.Name()))
			}
		}
	}
}

// SetDebugMode 设置调试模式
func (l *CustomLogger) SetDebugMode(enabled bool) {
	l.debugMode.Store(enabled)
	if enabled {
		l.atom.SetLevel(zapcore.DebugLevel)
	} else {
		l.atom.SetLevel(zapcore.InfoLevel)
	}
}

// GetLogDir 获取日志目录
func (l *CustomLogger) GetLogDir() string {
	return l.logDir
}

// GetDebugMode 获取调试模式状态
func (l *CustomLogger) GetDebugMode() bool {
	return l.debugMode.Load()
}

// GetZapLogger 获取底层 zap logger
func (l *CustomLogger) GetZapLogger() *zap.Logger {
	return l.logger
}

// GetSugar 获取 sugar logger
func (l *CustomLogger) GetSugar() *zap.SugaredLogger {
	return l.sugar
}

// GetDirectSugar 返回一个 caller 定位正确的 sugar，供直接调用 Infof/Warnf/Errorf 的调用方使用。
func (l *CustomLogger) GetDirectSugar() *zap.SugaredLogger {
	// 在自建 logger 上再叠加 -1 的 skip，正好抵消上面那层。
	return l.logger.WithOptions(zap.AddCallerSkip(-1)).Sugar()
}
