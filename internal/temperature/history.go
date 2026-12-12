package temperature

import (
	"encoding/binary"
	"fmt"
	"hash/crc32"
	"io"
	"math"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/Eureka-o/FanControlPortable/internal/types"
)

const (
	DefaultHistoryCapacity              = 720
	DefaultHistorySampleInterval        = 5 * time.Second
	DefaultHistoryRelativePath          = "telemetry/fancontrol-history.bin"
	LegacyHistoryRelativePath           = "telemetry/fancontrolportable2-history.bin"
	historyBinaryMagic                  = "THST"
	historyBinaryVersionV1       uint16 = 1
	historyBinaryVersionV2       uint16 = 2
	historyBinaryVersionV3       uint16 = 3
	historyBinaryVersion         uint16 = historyBinaryVersionV2
	historySequenceMarker        uint8  = 1
	historyJournalVersion        uint16 = 1
	historyEnabledFlag           uint8  = 1
	historyHeaderSize                   = len(historyBinaryMagic) + 20
	historyV1PointSize                  = 20
	historyV2PointSize                  = 36
	historyJournalHeaderSize            = len(historyJournalMagic) + 16
	historyJournalMagic                 = "THJR"
	maxHistoryJournalBytes       int64  = 512 * 1024

	dirtyFlushThreshold = 60
	dirtyFlushInterval  = 60 * time.Second
)

type HistoryRecorder struct {
	mutex          sync.RWMutex
	logger         types.Logger
	filePath       string
	journalPath    string
	enabled        bool
	capacity       int
	sampleInterval time.Duration
	points         []types.TemperatureHistoryPoint
	next           int
	filled         bool
	lastSampleAt   int64

	// The ring is also the pending queue. Only one worker may wait for disk.
	dirtyCount  int
	lastFlushAt time.Time
	asyncIdle   chan struct{}

	// Writers take flushMutex before mutex and release mutex before disk I/O.
	flushMutex    sync.Mutex
	journalSeq    uint64
	journalBytes  int64
	needsSnapshot bool
}

func NewHistoryRecorder(filePath string, capacity int, sampleInterval time.Duration, logger types.Logger) *HistoryRecorder {
	if capacity <= 0 {
		capacity = DefaultHistoryCapacity
	}
	if sampleInterval <= 0 {
		sampleInterval = DefaultHistorySampleInterval
	}

	recorder := &HistoryRecorder{
		logger:         logger,
		filePath:       filePath,
		journalPath:    historyJournalPath(filePath),
		capacity:       capacity,
		sampleInterval: sampleInterval,
		enabled:        true,
		lastFlushAt:    time.Now(),
		// 真正惰性分配：关闭历史或尚未采样时不保留整段容量。
		points: nil,
	}
	recorder.load()
	return recorder
}

func historyJournalPath(filePath string) string {
	if filePath == "" {
		return ""
	}
	return filePath + ".journal"
}

func (r *HistoryRecorder) SetEnabled(enabled bool) error {
	r.flushMutex.Lock()
	defer r.flushMutex.Unlock()
	r.mutex.Lock()
	r.enabled = enabled
	if !enabled {
		r.clearLocked()
	}
	r.mutex.Unlock()
	return r.persistLocked(true)
}

func (r *HistoryRecorder) IsEnabled() bool {
	r.mutex.RLock()
	defer r.mutex.RUnlock()
	return r.enabled
}

func (r *HistoryRecorder) pointsPerHourLocked() int {
	if r.sampleInterval <= 0 {
		return DefaultHistoryCapacity
	}
	points := int(time.Hour / r.sampleInterval)
	if points <= 0 {
		return DefaultHistoryCapacity
	}
	return points
}

func (r *HistoryRecorder) RetentionHours() int {
	r.mutex.RLock()
	defer r.mutex.RUnlock()
	hours := r.capacity / r.pointsPerHourLocked()
	return types.NormalizeTemperatureHistoryRetentionHours(hours)
}

func (r *HistoryRecorder) SetRetentionHours(hours int) error {
	hours = types.NormalizeTemperatureHistoryRetentionHours(hours)
	r.flushMutex.Lock()
	defer r.flushMutex.Unlock()

	r.mutex.Lock()
	newCapacity := r.pointsPerHourLocked() * hours
	if newCapacity <= 0 || newCapacity == r.capacity {
		r.mutex.Unlock()
		return nil
	}
	ordered := r.snapshotPointsLocked()
	r.capacity = newCapacity
	r.points = nil
	r.next = 0
	r.filled = false
	r.applyLoadedPointsLocked(ordered)
	r.mutex.Unlock()
	return r.persistLocked(true)
}

func (r *HistoryRecorder) Flush() error {
	// Auto flushes append a small journal. Drain it before writing a compact
	// snapshot so a shutdown leaves one self-contained file.
	r.waitAsyncFlushes()
	r.flushMutex.Lock()
	r.mutex.RLock()
	dirty := r.dirtyCount > 0
	r.mutex.RUnlock()
	if !dirty && r.journalBytes == 0 && !r.needsSnapshot {
		r.flushMutex.Unlock()
		return nil
	}
	err := r.persistLocked(true)
	r.flushMutex.Unlock()
	r.waitAsyncFlushes()
	return err
}

func (r *HistoryRecorder) Add(temp types.TemperatureData, fanData *types.FanData) (types.TemperatureHistoryPoint, bool) {
	if temp.CPUTemp <= 0 && temp.GPUTemp <= 0 {
		return types.TemperatureHistoryPoint{}, false
	}

	timestamp := normalizeTimestampMillis(temp.UpdateTime)
	if timestamp <= 0 {
		timestamp = time.Now().UnixMilli()
	}

	fanRPM := 0
	if fanData != nil {
		fanRPM = int(fanData.CurrentRPM)
	}

	gpuTemp := temp.GPUTemp
	gpuPowerWatts := temp.GPUPowerWatts
	if temp.GPUReadState == types.GPUReadStateNotPolled {
		gpuTemp = 0
		gpuPowerWatts = 0
	}

	point := types.TemperatureHistoryPoint{
		Timestamp:     timestamp,
		CPUTemp:       temp.CPUTemp,
		GPUTemp:       gpuTemp,
		FanRPM:        fanRPM,
		CPUPowerWatts: normalizePowerWatts(temp.CPUPowerWatts),
		GPUPowerWatts: normalizePowerWatts(gpuPowerWatts),
	}

	r.mutex.Lock()
	if !r.enabled {
		r.mutex.Unlock()
		return types.TemperatureHistoryPoint{}, false
	}
	if r.lastSampleAt > 0 && timestamp-r.lastSampleAt < r.sampleInterval.Milliseconds() {
		r.mutex.Unlock()
		return types.TemperatureHistoryPoint{}, false
	}

	// 未填满前用 append 惰性扩展切片；填满后覆写最旧的槽位（环形语义不变）。
	// 与上一拍的间隔明显大于采样间隔 ⇒ 中间是空洞（设备独占任务会把采样循环饿住十几秒）。
	// 标在点上，供图表断开折线用：否则那十几秒会被画成一条直线，看上去像连续采样。
	// 阈值取 max(3×采样间隔, 5s)：既不会把抖动误判成空洞，也不放过真正的停摆。
	if r.lastSampleAt > 0 {
		gapThreshold := 3 * r.sampleInterval
		if gapThreshold < 5*time.Second {
			gapThreshold = 5 * time.Second
		}
		if gapMillis := timestamp - r.lastSampleAt; time.Duration(gapMillis)*time.Millisecond >= gapThreshold {
			point.GapBeforeSeconds = int(gapMillis / 1000)
		}
	}
	r.pushPointLocked(point)
	if r.filePath != "" {
		r.dirtyCount++
		if r.asyncIdle == nil && r.flushDueLocked() {
			r.asyncIdle = make(chan struct{})
			go r.runAsyncFlushes()
		}
	}
	r.mutex.Unlock()
	return point, true
}

func (r *HistoryRecorder) pushPointLocked(point types.TemperatureHistoryPoint) {
	if !r.filled {
		r.points = append(r.points, point)
		if len(r.points) == r.capacity {
			r.filled = true
			r.next = 0
		} else {
			r.next = len(r.points)
		}
	} else {
		r.points[r.next] = point
		r.next = (r.next + 1) % r.capacity
	}
	r.lastSampleAt = point.Timestamp
}

func (r *HistoryRecorder) Snapshot() types.TemperatureHistoryPayload {
	r.mutex.RLock()
	defer r.mutex.RUnlock()

	return types.TemperatureHistoryPayload{
		Enabled:               r.enabled,
		SampleIntervalSeconds: int(r.sampleInterval / time.Second),
		RetentionHours:        types.NormalizeTemperatureHistoryRetentionHours(r.capacity / r.pointsPerHourLocked()),
		Points:                r.snapshotPointsLocked(),
	}
}

func normalizeTimestampMillis(timestamp int64) int64 {
	if timestamp <= 0 {
		return 0
	}
	if timestamp < 1_000_000_000_000 {
		return timestamp * 1000
	}
	return timestamp
}

func (r *HistoryRecorder) load() {
	if r.filePath == "" {
		return
	}

	if err := r.loadBinaryFile(r.filePath); err != nil && !os.IsNotExist(err) {
		r.logError("解析温度历史文件失败: %v", err)
	}
	if err := r.loadJournalFile(r.journalPath); err != nil && !os.IsNotExist(err) {
		r.needsSnapshot = true
		r.logError("解析温度历史增量文件失败: %v", err)
	}
}

func (r *HistoryRecorder) loadJournalFile(path string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	// Startup only. Replay each verified batch directly into the bounded ring.
	pos := 0
	for pos < len(data) {
		if len(data)-pos < historyJournalHeaderSize {
			break
		}
		if string(data[pos:pos+len(historyJournalMagic)]) != historyJournalMagic {
			break
		}
		off := pos + len(historyJournalMagic)
		if binary.LittleEndian.Uint16(data[off:off+2]) != historyJournalVersion {
			break
		}
		count := binary.LittleEndian.Uint32(data[off+4 : off+8])
		seq := binary.LittleEndian.Uint64(data[off+8 : off+16])
		if count == 0 {
			break
		}
		pointBytes := uint64(count) * uint64(historyV2PointSize)
		recordBytes := uint64(historyJournalHeaderSize) + pointBytes + 4
		if recordBytes > uint64(len(data)-pos) {
			break
		}
		payloadEnd := pos + historyJournalHeaderSize + int(pointBytes)
		if crc32.ChecksumIEEE(data[pos:payloadEnd]) != binary.LittleEndian.Uint32(data[payloadEnd:payloadEnd+4]) {
			break
		}
		if seq > r.journalSeq {
			if r.enabled {
				for i := pos + historyJournalHeaderSize; i < payloadEnd; i += historyV2PointSize {
					r.pushPointLocked(decodeHistoryPoint(data[i : i+historyV2PointSize]))
				}
			}
			r.journalSeq = seq
		}
		pos += int(recordBytes)
	}
	r.journalBytes = int64(pos)
	if pos < len(data) {
		if err := os.Truncate(path, int64(pos)); err != nil {
			return fmt.Errorf("truncate invalid history journal tail: %w", err)
		}
	}
	return nil
}

func decodeHistoryPoint(data []byte) types.TemperatureHistoryPoint {
	return types.TemperatureHistoryPoint{
		Timestamp:     int64(binary.LittleEndian.Uint64(data[0:8])),
		CPUTemp:       int(int32(binary.LittleEndian.Uint32(data[8:12]))),
		GPUTemp:       int(int32(binary.LittleEndian.Uint32(data[12:16]))),
		FanRPM:        int(int32(binary.LittleEndian.Uint32(data[16:20]))),
		CPUPowerWatts: normalizePowerWatts(math.Float64frombits(binary.LittleEndian.Uint64(data[20:28]))),
		GPUPowerWatts: normalizePowerWatts(math.Float64frombits(binary.LittleEndian.Uint64(data[28:36]))),
	}
}

func (r *HistoryRecorder) loadBinaryFile(path string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return r.loadBinaryData(data)
}

func (r *HistoryRecorder) loadBinaryData(data []byte) error {
	if len(data) < len(historyBinaryMagic) {
		return io.ErrUnexpectedEOF
	}
	if string(data[:len(historyBinaryMagic)]) != historyBinaryMagic {
		return io.ErrUnexpectedEOF
	}
	if len(data) < historyHeaderSize {
		return io.ErrUnexpectedEOF
	}

	off := len(historyBinaryMagic)
	version := binary.LittleEndian.Uint16(data[off : off+2])
	if version != historyBinaryVersionV1 && version != historyBinaryVersionV2 && version != historyBinaryVersionV3 {
		return fmt.Errorf("unsupported history version: %d", version)
	}

	flags := data[off+2]
	sampleIntervalSeconds := binary.LittleEndian.Uint32(data[off+4 : off+8])
	count := binary.LittleEndian.Uint32(data[off+8 : off+12])

	pointSize := historyV1PointSize
	if version >= historyBinaryVersionV2 {
		pointSize = historyV2PointSize
	}
	remaining := len(data) - historyHeaderSize
	if uint64(count)*uint64(pointSize) > uint64(remaining) {
		return io.ErrUnexpectedEOF
	}

	points := make([]types.TemperatureHistoryPoint, 0, count)
	pos := historyHeaderSize
	for i := uint32(0); i < count; i++ {
		timestamp := int64(binary.LittleEndian.Uint64(data[pos : pos+8]))
		cpuTemp := int32(binary.LittleEndian.Uint32(data[pos+8 : pos+12]))
		gpuTemp := int32(binary.LittleEndian.Uint32(data[pos+12 : pos+16]))
		fanRPM := int32(binary.LittleEndian.Uint32(data[pos+16 : pos+20]))
		var cpuPowerWatts float64
		var gpuPowerWatts float64
		if version >= historyBinaryVersionV2 {
			cpuPowerWatts = math.Float64frombits(binary.LittleEndian.Uint64(data[pos+20 : pos+28]))
			gpuPowerWatts = math.Float64frombits(binary.LittleEndian.Uint64(data[pos+28 : pos+36]))
		}
		pos += pointSize
		points = append(points, types.TemperatureHistoryPoint{
			Timestamp:     normalizeTimestampMillis(timestamp),
			CPUTemp:       int(cpuTemp),
			GPUTemp:       int(gpuTemp),
			FanRPM:        int(fanRPM),
			CPUPowerWatts: normalizePowerWatts(cpuPowerWatts),
			GPUPowerWatts: normalizePowerWatts(gpuPowerWatts),
		})
	}
	storedSampleInterval := time.Duration(sampleIntervalSeconds) * time.Second
	if storedSampleInterval > 0 && storedSampleInterval < r.sampleInterval {
		points = downsampleLoadedHistoryPoints(points, r.sampleInterval)
	}

	r.mutex.Lock()
	defer r.mutex.Unlock()

	r.enabled = flags&historyEnabledFlag != 0
	// Older V2 snapshots used these eight bytes for a timestamp, ignored by readers.
	if version == historyBinaryVersionV3 || (version == historyBinaryVersionV2 && data[off+3] == historySequenceMarker) {
		r.journalSeq = binary.LittleEndian.Uint64(data[off+12 : off+20])
	}
	r.applyLoadedPointsLocked(points)
	return nil
}

func downsampleLoadedHistoryPoints(points []types.TemperatureHistoryPoint, interval time.Duration) []types.TemperatureHistoryPoint {
	if len(points) < 2 || interval <= 0 {
		return points
	}
	minimumDelta := interval.Milliseconds()
	latest := points[len(points)-1]
	sampled := points[:0]
	for _, point := range points {
		if len(sampled) == 0 || point.Timestamp-sampled[len(sampled)-1].Timestamp >= minimumDelta {
			sampled = append(sampled, point)
		}
	}
	if sampled[len(sampled)-1].Timestamp != latest.Timestamp {
		sampled[len(sampled)-1] = latest
	}
	return sampled
}

func (r *HistoryRecorder) applyLoadedPointsLocked(points []types.TemperatureHistoryPoint) {
	if len(points) > r.capacity {
		points = points[len(points)-r.capacity:]
	}
	// 直接复用底层数组：reset 长度后 append，不做全槽清零。
	r.points = r.points[:0]
	r.points = append(r.points, points...)
	if len(r.points) >= r.capacity {
		r.filled = true
		r.next = 0
	} else {
		r.filled = false
		r.next = len(r.points)
	}
	if len(r.points) > 0 {
		r.lastSampleAt = r.points[len(r.points)-1].Timestamp
	} else {
		r.lastSampleAt = 0
	}
}

func (r *HistoryRecorder) snapshotPointsLocked() []types.TemperatureHistoryPoint {
	points := make([]types.TemperatureHistoryPoint, 0, r.pointCountLocked())
	if r.filled {
		points = append(points, r.points[r.next:]...)
		points = append(points, r.points[:r.next]...)
	} else {
		points = append(points, r.points[:r.next]...)
	}
	return points
}

func (r *HistoryRecorder) pointCountLocked() int {
	if r.filled {
		return r.capacity
	}
	return r.next
}

// Snapshots and journal records share the V2 point representation. Serialize
// just the last count entries, including batches that wrap around the ring.
func (r *HistoryRecorder) serializeLocked(snapshot bool, count int) []byte {
	buf := make([]byte, 0, historyHeaderSize+count*historyV2PointSize)
	if snapshot {
		var flags uint8
		if r.enabled {
			flags = historyEnabledFlag
		}
		buf = append(buf, historyBinaryMagic...)
		buf = binary.LittleEndian.AppendUint16(buf, historyBinaryVersion)
		buf = append(buf, flags, historySequenceMarker)
		buf = binary.LittleEndian.AppendUint32(buf, uint32(r.sampleInterval/time.Second))
	} else {
		buf = append(buf, historyJournalMagic...)
		buf = binary.LittleEndian.AppendUint16(buf, historyJournalVersion)
		buf = binary.LittleEndian.AppendUint16(buf, 0)
	}
	buf = binary.LittleEndian.AppendUint32(buf, uint32(count))
	buf = binary.LittleEndian.AppendUint64(buf, r.journalSeq)
	start := r.next - count
	if start < 0 {
		start += r.capacity
	}
	for i := 0; i < count; i++ {
		p := r.points[(start+i)%r.capacity]
		buf = binary.LittleEndian.AppendUint64(buf, uint64(p.Timestamp))
		buf = binary.LittleEndian.AppendUint32(buf, uint32(int32(p.CPUTemp)))
		buf = binary.LittleEndian.AppendUint32(buf, uint32(int32(p.GPUTemp)))
		buf = binary.LittleEndian.AppendUint32(buf, uint32(int32(p.FanRPM)))
		buf = binary.LittleEndian.AppendUint64(buf, math.Float64bits(p.CPUPowerWatts))
		buf = binary.LittleEndian.AppendUint64(buf, math.Float64bits(p.GPUPowerWatts))
	}
	if !snapshot {
		buf = binary.LittleEndian.AppendUint32(buf, crc32.ChecksumIEEE(buf))
	}
	return buf
}

func normalizePowerWatts(value float64) float64 {
	if math.IsNaN(value) || math.IsInf(value, 0) || value < 0.05 {
		return 0
	}
	return value
}

func (r *HistoryRecorder) flushDueLocked() bool {
	return r.dirtyCount >= dirtyFlushThreshold || (r.dirtyCount > 0 && time.Since(r.lastFlushAt) >= dirtyFlushInterval)
}

func (r *HistoryRecorder) runAsyncFlushes() {
	for {
		r.flushMutex.Lock()
		err := r.persistLocked(false)
		r.flushMutex.Unlock()
		if err != nil {
			r.logError("保存温度历史失败: %v", err)
		}
		r.mutex.Lock()
		if err != nil || !r.flushDueLocked() {
			close(r.asyncIdle)
			r.asyncIdle = nil
			r.mutex.Unlock()
			return
		}
		r.mutex.Unlock()
	}
}

func (r *HistoryRecorder) waitAsyncFlushes() {
	r.mutex.RLock()
	idle := r.asyncIdle
	r.mutex.RUnlock()
	if idle != nil {
		<-idle
	}
}

// persistLocked runs under flushMutex. The next write after any failure uses
// a full snapshot, so a partial append cannot hide subsequent valid batches.
func (r *HistoryRecorder) persistLocked(snapshot bool) error {
	if r.filePath == "" {
		return nil
	}
	r.mutex.Lock()
	count := r.dirtyCount
	if !snapshot && count == 0 {
		r.mutex.Unlock()
		return nil
	}
	if r.needsSnapshot || count > r.pointCountLocked() ||
		r.journalBytes+int64(historyJournalHeaderSize+count*historyV2PointSize+4) >= maxHistoryJournalBytes {
		snapshot = true
	}
	if snapshot {
		count = r.pointCountLocked()
	}
	r.journalSeq++
	payload := r.serializeLocked(snapshot, count)
	r.dirtyCount = 0
	r.lastFlushAt = time.Now()
	r.mutex.Unlock()

	r.needsSnapshot = true
	if snapshot {
		if err := writeFileAtomically(r.filePath, payload); err != nil {
			return err
		}
		// If interrupted here, the sequence in the snapshot suppresses replay
		// of the already incorporated journal records on the next launch.
		if err := os.Remove(r.journalPath); err != nil && !os.IsNotExist(err) {
			return err
		}
		r.journalBytes = 0
	} else {
		if err := r.appendJournal(payload); err != nil {
			return err
		}
		r.journalBytes += int64(len(payload))
	}
	r.needsSnapshot = false
	return nil
}

func (r *HistoryRecorder) appendJournal(payload []byte) error {
	if err := os.MkdirAll(filepath.Dir(r.journalPath), 0755); err != nil {
		return err
	}
	file, err := os.OpenFile(r.journalPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0644)
	if err != nil {
		return err
	}
	_, err = file.Write(payload)
	if err == nil {
		err = file.Sync()
	}
	closeErr := file.Close()
	if err != nil {
		return err
	}
	return closeErr
}

func writeFileAtomically(path string, payload []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return err
	}
	file, err := os.CreateTemp(filepath.Dir(path), ".history-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := file.Name()
	defer os.Remove(tmpPath)
	if err := file.Chmod(0644); err != nil {
		_ = file.Close()
		return err
	}
	if _, err := file.Write(payload); err != nil {
		_ = file.Close()
		return err
	}
	if err := file.Sync(); err != nil {
		_ = file.Close()
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	return os.Rename(tmpPath, path)
}

func (r *HistoryRecorder) clearLocked() {
	r.points = nil
	r.next = 0
	r.filled = false
	r.lastSampleAt = 0
}

func (r *HistoryRecorder) logError(format string, args ...any) {
	if r.logger != nil {
		r.logger.Error(format, args...)
	}
}
