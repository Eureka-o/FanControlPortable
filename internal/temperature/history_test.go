package temperature

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"math"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/Eureka-o/FanControlPortable/internal/types"
)

func enableRecorderForTest(t *testing.T, recorder *HistoryRecorder) {
	t.Helper()
	if err := recorder.SetEnabled(true); err != nil {
		t.Fatalf("enable recorder: %v", err)
	}
}

func TestHistoryRecorderDefaultsEnabled(t *testing.T) {
	t.Parallel()

	recorder := NewHistoryRecorder(filepath.Join(t.TempDir(), "history.bin"), 8, 5*time.Second, nil)
	if !recorder.IsEnabled() {
		t.Fatal("expected history recorder to default enabled")
	}
	if got := time.Duration(DefaultHistoryCapacity) * DefaultHistorySampleInterval; got != time.Hour {
		t.Fatalf("default history span = %s, want 1h", got)
	}
}

func TestHistoryRecorderRetentionResizeKeepsLatestPoints(t *testing.T) {
	t.Parallel()

	recorder := NewHistoryRecorder(filepath.Join(t.TempDir(), "history.bin"), 12, 5*time.Second, nil)
	enableRecorderForTest(t, recorder)
	baseSeconds := int64(1_717_000_000)
	for i := int64(0); i < 12; i++ {
		if _, recorded := recorder.Add(types.TemperatureData{CPUTemp: 60 + int(i), UpdateTime: baseSeconds + i*5}, nil); !recorded {
			t.Fatalf("expected sample %d to be recorded", i)
		}
	}

	if err := recorder.SetRetentionHours(2); err != nil {
		t.Fatalf("resize to 2h: %v", err)
	}
	snapshot := recorder.Snapshot()
	if snapshot.RetentionHours != 2 || len(snapshot.Points) != 12 {
		t.Fatalf("retention resize lost data: hours=%d points=%d", snapshot.RetentionHours, len(snapshot.Points))
	}
	if snapshot.Points[0].CPUTemp != 60 || snapshot.Points[len(snapshot.Points)-1].CPUTemp != 71 {
		t.Fatalf("retention resize reordered points: %+v", snapshot.Points)
	}

	if err := recorder.SetRetentionHours(1); err != nil {
		t.Fatalf("resize to 1h: %v", err)
	}
	if got := len(recorder.Snapshot().Points); got != 12 {
		t.Fatalf("shrinking retention unexpectedly dropped recent points: %d", got)
	}
}

func TestHistoryRecorderAddNormalizesSecondTimestamp(t *testing.T) {
	t.Parallel()

	filePath := filepath.Join(t.TempDir(), "history.bin")
	recorder := NewHistoryRecorder(filePath, 8, 5*time.Second, nil)
	enableRecorderForTest(t, recorder)

	baseSeconds := int64(1_717_000_000)
	point, recorded := recorder.Add(types.TemperatureData{
		CPUTemp:       61,
		GPUTemp:       58,
		CPUPowerWatts: 25.5,
		GPUPowerWatts: 41.25,
		UpdateTime:    baseSeconds,
	}, &types.FanData{CurrentRPM: 1680})
	if !recorded {
		t.Fatal("expected first history point to be recorded")
	}
	if want := baseSeconds * 1000; point.Timestamp != want {
		t.Fatalf("expected normalized timestamp %d, got %d", want, point.Timestamp)
	}
	if point.CPUPowerWatts != 25.5 || point.GPUPowerWatts != 41.25 {
		t.Fatalf("expected power watts to be preserved, got cpu %.2f gpu %.2f", point.CPUPowerWatts, point.GPUPowerWatts)
	}

	if _, recorded := recorder.Add(types.TemperatureData{
		CPUTemp:    62,
		GPUTemp:    59,
		UpdateTime: baseSeconds + 1,
	}, &types.FanData{CurrentRPM: 1720}); recorded {
		t.Fatal("expected sample inside 5s window to be skipped")
	}

	if _, recorded := recorder.Add(types.TemperatureData{
		CPUTemp:    64,
		GPUTemp:    60,
		UpdateTime: baseSeconds + 5,
	}, &types.FanData{CurrentRPM: 1760}); !recorded {
		t.Fatal("expected sample at 5s boundary to be recorded")
	}
}

func TestHistoryRecorderPersistsBinarySnapshot(t *testing.T) {
	t.Parallel()

	filePath := filepath.Join(t.TempDir(), "history.bin")
	recorder := NewHistoryRecorder(filePath, 8, 5*time.Second, nil)
	enableRecorderForTest(t, recorder)
	_, _ = recorder.Add(types.TemperatureData{CPUTemp: 60, GPUTemp: 54, CPUPowerWatts: 22.5, GPUPowerWatts: 35.25, UpdateTime: 1_717_000_000}, &types.FanData{CurrentRPM: 1500})
	_, _ = recorder.Add(types.TemperatureData{CPUTemp: 62, GPUTemp: 55, CPUPowerWatts: 28.75, GPUPowerWatts: 43.5, UpdateTime: 1_717_000_005}, &types.FanData{CurrentRPM: 1550})
	if err := recorder.Flush(); err != nil {
		t.Fatalf("flush binary history: %v", err)
	}

	data, err := os.ReadFile(filePath)
	if err != nil {
		t.Fatalf("read binary history: %v", err)
	}
	if !bytes.HasPrefix(data, []byte(historyBinaryMagic)) {
		t.Fatalf("expected binary history to start with %q", historyBinaryMagic)
	}

	reloaded := NewHistoryRecorder(filePath, 8, 5*time.Second, nil)
	snapshot := reloaded.Snapshot()
	if len(snapshot.Points) != 2 {
		t.Fatalf("expected 2 reloaded points, got %d", len(snapshot.Points))
	}
	if snapshot.Points[1].FanRPM != 1550 {
		t.Fatalf("expected fan rpm 1550, got %d", snapshot.Points[1].FanRPM)
	}
	if snapshot.Points[1].CPUPowerWatts != 28.75 || snapshot.Points[1].GPUPowerWatts != 43.5 {
		t.Fatalf("expected power watts to reload, got cpu %.2f gpu %.2f", snapshot.Points[1].CPUPowerWatts, snapshot.Points[1].GPUPowerWatts)
	}
}

func TestHistoryRecorderResamplesLegacyIntervalAfterReload(t *testing.T) {
	t.Parallel()

	filePath := filepath.Join(t.TempDir(), "history.bin")
	legacy := NewHistoryRecorder(filePath, 20, time.Second, nil)
	enableRecorderForTest(t, legacy)
	baseSeconds := int64(1_717_000_000)
	for i := int64(0); i < 20; i++ {
		_, _ = legacy.Add(types.TemperatureData{CPUTemp: 60, UpdateTime: baseSeconds + i}, nil)
	}
	if err := legacy.Flush(); err != nil {
		t.Fatalf("flush legacy history: %v", err)
	}

	reloaded := NewHistoryRecorder(filePath, 4, 5*time.Second, nil)
	snapshot := reloaded.Snapshot()
	if got := snapshot.SampleIntervalSeconds; got != 5 {
		t.Fatalf("sample interval after reload = %ds, want 5s", got)
	}
	if len(snapshot.Points) != 4 {
		t.Fatalf("resampled points = %d, want 4", len(snapshot.Points))
	}
	if got := snapshot.Points[len(snapshot.Points)-1].Timestamp - snapshot.Points[0].Timestamp; got != 19*time.Second.Milliseconds() {
		t.Fatalf("resampled history span = %dms, want 19s", got)
	}
	if _, recorded := reloaded.Add(types.TemperatureData{CPUTemp: 61, UpdateTime: baseSeconds + 21}, nil); recorded {
		t.Fatal("expected sample inside configured 5s window to be skipped")
	}
	if _, recorded := reloaded.Add(types.TemperatureData{CPUTemp: 62, UpdateTime: baseSeconds + 24}, nil); !recorded {
		t.Fatal("expected sample at configured 5s boundary to be recorded")
	}
}

func TestHistoryRecorderBatchesWritesUntilFlush(t *testing.T) {
	t.Parallel()

	filePath := filepath.Join(t.TempDir(), "history.bin")
	recorder := NewHistoryRecorder(filePath, dirtyFlushThreshold+1, time.Second, nil)
	enableRecorderForTest(t, recorder)

	baseSeconds := int64(1_717_000_000)
	for i := 0; i < dirtyFlushThreshold-1; i++ {
		if _, recorded := recorder.Add(types.TemperatureData{
			CPUTemp:    60,
			UpdateTime: baseSeconds + int64(i),
		}, nil); !recorded {
			t.Fatalf("history point %d was not recorded", i)
		}
	}

	if got := len(NewHistoryRecorder(filePath, dirtyFlushThreshold+1, time.Second, nil).Snapshot().Points); got != 0 {
		t.Fatalf("batched history reached disk before flush: %d points", got)
	}
	if err := recorder.Flush(); err != nil {
		t.Fatalf("flush batched history: %v", err)
	}
	if got := len(NewHistoryRecorder(filePath, dirtyFlushThreshold+1, time.Second, nil).Snapshot().Points); got != dirtyFlushThreshold-1 {
		t.Fatalf("flushed history points = %d, want %d", got, dirtyFlushThreshold-1)
	}
}

func TestHistoryRecorderLoadsV1BinarySnapshot(t *testing.T) {
	t.Parallel()

	filePath := filepath.Join(t.TempDir(), "history.bin")
	data := make([]byte, 0, len(historyBinaryMagic)+24+20)
	data = append(data, historyBinaryMagic...)
	data = binary.LittleEndian.AppendUint16(data, historyBinaryVersionV1)
	data = append(data, historyEnabledFlag, 0)
	data = binary.LittleEndian.AppendUint32(data, 5)
	data = binary.LittleEndian.AppendUint32(data, 1)
	data = binary.LittleEndian.AppendUint64(data, uint64(1_717_000_010_000))
	data = binary.LittleEndian.AppendUint64(data, uint64(1_717_000_000_000))
	data = binary.LittleEndian.AppendUint32(data, uint32(int32(61)))
	data = binary.LittleEndian.AppendUint32(data, uint32(int32(54)))
	data = binary.LittleEndian.AppendUint32(data, uint32(int32(1500)))
	if err := os.WriteFile(filePath, data, 0644); err != nil {
		t.Fatalf("write v1 fixture: %v", err)
	}

	reloaded := NewHistoryRecorder(filePath, 8, 5*time.Second, nil)
	snapshot := reloaded.Snapshot()
	if len(snapshot.Points) != 1 {
		t.Fatalf("expected 1 reloaded v1 point, got %d", len(snapshot.Points))
	}
	point := snapshot.Points[0]
	if point.CPUTemp != 61 || point.GPUTemp != 54 || point.FanRPM != 1500 {
		t.Fatalf("unexpected v1 point: %+v", point)
	}
	if point.CPUPowerWatts != 0 || point.GPUPowerWatts != 0 {
		t.Fatalf("expected v1 power fields to default to 0, got cpu %.2f gpu %.2f", point.CPUPowerWatts, point.GPUPowerWatts)
	}
}

func TestNormalizePowerWattsDropsInvalidValues(t *testing.T) {
	t.Parallel()

	for _, value := range []float64{-1, 0, 0.04, math.NaN(), math.Inf(1), math.Inf(-1)} {
		if got := normalizePowerWatts(value); got != 0 {
			t.Fatalf("expected invalid power %.2f to normalize to 0, got %.2f", value, got)
		}
	}
}

func TestHistoryRecorderRejectsTruncatedBinaryPayload(t *testing.T) {
	t.Parallel()

	recorder := NewHistoryRecorder("", 8, 5*time.Second, nil)

	// Short header
	if err := recorder.loadBinaryData([]byte("THST\x02\x00")); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("short header err = %v, want io.ErrUnexpectedEOF", err)
	}

	// Valid header claiming 1 v2 point, but truncated point bytes
	header := make([]byte, 0, historyHeaderSize+10)
	header = append(header, historyBinaryMagic...)
	header = binary.LittleEndian.AppendUint16(header, historyBinaryVersionV2)
	header = append(header, historyEnabledFlag, 0)
	header = binary.LittleEndian.AppendUint32(header, 5)
	header = binary.LittleEndian.AppendUint32(header, 1)
	header = binary.LittleEndian.AppendUint64(header, uint64(1_717_000_010_000))
	header = append(header, make([]byte, 10)...)
	if err := recorder.loadBinaryData(header); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("truncated point err = %v, want io.ErrUnexpectedEOF", err)
	}
}

func TestHistoryRecorderAsyncAutoFlushCompletesBeforeExplicitFlush(t *testing.T) {
	t.Parallel()

	filePath := filepath.Join(t.TempDir(), "history.bin")
	recorder := NewHistoryRecorder(filePath, dirtyFlushThreshold+10, time.Second, nil)
	enableRecorderForTest(t, recorder)

	baseSeconds := int64(1_717_000_000)
	for i := 0; i < dirtyFlushThreshold+5; i++ {
		if _, recorded := recorder.Add(types.TemperatureData{
			CPUTemp:    55 + (i % 10),
			UpdateTime: baseSeconds + int64(i),
		}, nil); !recorded {
			t.Fatalf("point %d was not recorded", i)
		}
	}
	if err := recorder.Flush(); err != nil {
		t.Fatalf("Flush() error = %v", err)
	}
	reloaded := NewHistoryRecorder(filePath, dirtyFlushThreshold+10, time.Second, nil)
	if got := len(reloaded.Snapshot().Points); got != dirtyFlushThreshold+5 {
		t.Fatalf("reloaded point count = %d, want %d", got, dirtyFlushThreshold+5)
	}
}

func TestHistoryRecorderAsyncFlushKeepsOnlyLatestPendingSnapshot(t *testing.T) {
	t.Parallel()

	filePath := filepath.Join(t.TempDir(), "history.bin")
	recorder := NewHistoryRecorder(filePath, dirtyFlushThreshold*3+1, time.Second, nil)
	enableRecorderForTest(t, recorder)

	// Hold the disk-write lock to make several auto-flush snapshots queue up.
	recorder.flushMutex.Lock()
	baseSeconds := int64(1_717_000_000)
	for i := 0; i < dirtyFlushThreshold*3; i++ {
		if _, recorded := recorder.Add(types.TemperatureData{
			CPUTemp:    55 + i%10,
			UpdateTime: baseSeconds + int64(i),
		}, nil); !recorded {
			t.Fatalf("point %d was not recorded", i)
		}
	}

	recorder.mutex.RLock()
	idle, pending := recorder.asyncIdle, recorder.dirtyCount
	recorder.mutex.RUnlock()
	recorder.flushMutex.Unlock()
	recorder.waitAsyncFlushes()
	if idle == nil || pending != dirtyFlushThreshold*3 {
		t.Fatalf("expected one queued writer covering all samples, idle=%v pending=%d", idle, pending)
	}

	reloaded := NewHistoryRecorder(filePath, dirtyFlushThreshold*3+1, time.Second, nil)
	snapshot := reloaded.Snapshot()
	if got, want := len(snapshot.Points), dirtyFlushThreshold*3; got != want {
		t.Fatalf("persisted points = %d, want latest complete snapshot with %d points", got, want)
	}
	if got, want := snapshot.Points[len(snapshot.Points)-1].Timestamp, (baseSeconds+dirtyFlushThreshold*3-1)*1000; got != want {
		t.Fatalf("last persisted timestamp = %d, want %d", got, want)
	}
}

func addHistoryBatch(t *testing.T, r *HistoryRecorder, start int) {
	t.Helper()
	for i := start; i < start+dirtyFlushThreshold; i++ {
		if _, ok := r.Add(types.TemperatureData{
			UpdateTime: 1_717_000_000 + int64(i)*5, CPUTemp: 50 + i%30, GPUTemp: 42,
			CPUPowerWatts: 17.5, GPUPowerWatts: 6.25,
		}, &types.FanData{CurrentRPM: 1500}); !ok {
			t.Fatalf("rejected sample %d", i)
		}
	}
	r.waitAsyncFlushes()
}

func checkHistoryReload(t *testing.T, r *HistoryRecorder) *HistoryRecorder {
	t.Helper()
	reloaded := NewHistoryRecorder(r.filePath, r.capacity, r.sampleInterval, nil)
	want, got := r.Snapshot(), reloaded.Snapshot()
	if want.Enabled != got.Enabled || !slices.Equal(want.Points, got.Points) {
		t.Fatalf("history mismatch after restart: got enabled=%v count=%d, want enabled=%v count=%d", got.Enabled, len(got.Points), want.Enabled, len(want.Points))
	}
	return reloaded
}

func TestHistoryJournalReplaysMultipleBatchesAndWraps(t *testing.T) {
	t.Parallel()
	r := NewHistoryRecorder(filepath.Join(t.TempDir(), "history.bin"), 97, 5*time.Second, nil)
	for i := 0; i < 4; i++ {
		addHistoryBatch(t, r, i*dirtyFlushThreshold)
		r = checkHistoryReload(t, r)
	}
	if _, err := os.Stat(r.filePath); !os.IsNotExist(err) {
		t.Fatalf("expected journal-only recovery, stat error = %v", err)
	}
	if want := int64(4 * (historyJournalHeaderSize + dirtyFlushThreshold*historyV2PointSize + 4)); r.journalBytes != want {
		t.Fatalf("journal size = %d, want %d", r.journalBytes, want)
	}
}

func TestHistoryJournalCompactionAndSecondRestart(t *testing.T) {
	t.Parallel()
	r := NewHistoryRecorder(filepath.Join(t.TempDir(), "history.bin"), 300, 5*time.Second, nil)
	addHistoryBatch(t, r, 0)
	// Exercise the threshold crossing without hundreds of synchronous disk writes.
	r.journalBytes = maxHistoryJournalBytes - 1
	addHistoryBatch(t, r, dirtyFlushThreshold)
	if _, err := os.Stat(r.journalPath); !os.IsNotExist(err) {
		t.Fatalf("journal still present after compaction: %v", err)
	}
	r = checkHistoryReload(t, r)
	addHistoryBatch(t, r, 2*dirtyFlushThreshold)
	r = checkHistoryReload(t, r)
	stale, err := os.ReadFile(r.journalPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Flush(); err != nil {
		t.Fatal(err)
	}
	// Simulate interruption between replacing the snapshot and removing its journal.
	if err := os.WriteFile(r.journalPath, stale, 0644); err != nil {
		t.Fatal(err)
	}
	r = checkHistoryReload(t, r)
	addHistoryBatch(t, r, 3*dirtyFlushThreshold)
	checkHistoryReload(t, r)
}

func TestHistoryJournalPreservesGoodPrefix(t *testing.T) {
	for _, damage := range []string{"crc", "truncated", "partial-header"} {
		t.Run(damage, func(t *testing.T) {
			t.Parallel()
			r := NewHistoryRecorder(filepath.Join(t.TempDir(), "history.bin"), 200, 5*time.Second, nil)
			addHistoryBatch(t, r, 0)
			first := checkHistoryReload(t, r)
			addHistoryBatch(t, r, dirtyFlushThreshold)
			data, err := os.ReadFile(r.journalPath)
			if err != nil {
				t.Fatal(err)
			}
			switch damage {
			case "crc":
				data[len(data)-5] ^= 1
			case "truncated":
				data = data[:len(data)-1]
			case "partial-header":
				data = data[:first.journalBytes+2]
			}
			if err := os.WriteFile(r.journalPath, data, 0644); err != nil {
				t.Fatal(err)
			}
			recovered := checkHistoryReload(t, first)
			if info, err := os.Stat(r.journalPath); err != nil || info.Size() != first.journalBytes {
				t.Fatalf("bad suffix not removed: %v %v", info, err)
			}
			addHistoryBatch(t, recovered, dirtyFlushThreshold)
			checkHistoryReload(t, recovered)
		})
	}
}

func TestHistoryJournalRetriesFailedWrite(t *testing.T) {
	for _, retry := range []string{"exit", "next-batch", "disable"} {
		t.Run(retry, func(t *testing.T) {
			t.Parallel()
			// Using a file where a directory is required fails reliably even as administrator.
			parent := filepath.Join(t.TempDir(), "telemetry")
			r := NewHistoryRecorder(filepath.Join(parent, "history.bin"), 250, 5*time.Second, nil)
			if err := os.WriteFile(parent, nil, 0644); err != nil {
				t.Fatal(err)
			}
			addHistoryBatch(t, r, 0)
			if !r.needsSnapshot || r.journalBytes != 0 {
				t.Fatal("failed first batch must be retried even with no successful appends")
			}
			if retry == "exit" && r.Flush() == nil {
				t.Fatal("flush should report persistent failure")
			}
			if err := os.Remove(parent); err != nil {
				t.Fatal(err)
			}
			switch retry {
			case "exit":
				if err := r.Flush(); err != nil {
					t.Fatal(err)
				}
			case "next-batch":
				addHistoryBatch(t, r, dirtyFlushThreshold)
			case "disable":
				if err := r.SetEnabled(false); err != nil {
					t.Fatal(err)
				}
				r = checkHistoryReload(t, r)
				if err := r.SetEnabled(true); err != nil {
					t.Fatal(err)
				}
				addHistoryBatch(t, r, dirtyFlushThreshold)
				if len(r.Snapshot().Points) != dirtyFlushThreshold {
					t.Fatal("disabled history reappeared")
				}
			}
			checkHistoryReload(t, r)
		})
	}
}

func TestHistoryJournalBoundedOnSlowDiskAndRetentionChange(t *testing.T) {
	t.Parallel()
	r := NewHistoryRecorder(filepath.Join(t.TempDir(), "history.bin"), 900, 5*time.Second, nil)
	r.flushMutex.Lock()
	var worker chan struct{}
	for i := 0; i < 1800; i++ {
		r.Add(types.TemperatureData{CPUTemp: 61, UpdateTime: 1_717_000_000 + 5*int64(i)}, nil)
		if i == dirtyFlushThreshold-1 {
			worker = r.asyncIdle
		}
	}
	bounded := worker != nil && worker == r.asyncIdle && len(r.points) == r.capacity
	r.flushMutex.Unlock()
	r.waitAsyncFlushes()
	if !bounded {
		t.Fatal("slow disk should retain just the ring and one worker")
	}
	checkHistoryReload(t, r)
	addHistoryBatch(t, r, 1800)
	if err := r.SetRetentionHours(1); err != nil {
		t.Fatal(err)
	}
	r = checkHistoryReload(t, r)
	if len(r.Snapshot().Points) != 720 || r.journalBytes != 0 {
		t.Fatal("retention change did not compact to the latest hour")
	}
	if err := r.SetRetentionHours(2); err != nil {
		t.Fatal(err)
	}
	if len(checkHistoryReload(t, r).Snapshot().Points) != 720 {
		t.Fatal("extending retention resurrected expired samples")
	}
}

func TestHistoryJournalLegacyV2TimestampAndConcurrentFlush(t *testing.T) {
	t.Parallel()
	r := NewHistoryRecorder(filepath.Join(t.TempDir(), "history.bin"), 1000, 5*time.Second, nil)
	addHistoryBatch(t, r, 0)
	if err := r.Flush(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(r.filePath)
	if err != nil {
		t.Fatal(err)
	}
	if binary.LittleEndian.Uint16(data[4:6]) != historyBinaryVersionV2 {
		t.Fatal("compact snapshots must still be readable by V2 readers")
	}
	data[7] = 0
	binary.LittleEndian.PutUint64(data[16:24], 1_717_000_010_000)
	if err := os.WriteFile(r.filePath, data, 0644); err != nil {
		t.Fatal(err)
	}
	r = checkHistoryReload(t, r)
	if r.journalSeq != 0 {
		t.Fatal("legacy timestamp interpreted as journal sequence")
	}
	addHistoryBatch(t, r, dirtyFlushThreshold)
	r = checkHistoryReload(t, r)
	done := make(chan error, 1)
	go func() {
		for i := 0; i < 6; i++ {
			if err := r.Flush(); err != nil {
				done <- err
				return
			}
		}
		done <- nil
	}()
	for i := 2 * dirtyFlushThreshold; i < 967; i++ {
		r.Add(types.TemperatureData{CPUTemp: 61, UpdateTime: 1_717_000_000 + 5*int64(i)}, nil)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if err := r.Flush(); err != nil {
		t.Fatal(err)
	}
	checkHistoryReload(t, r)
}

func TestHistoryInMemoryNeverStartsWriter(t *testing.T) {
	t.Parallel()
	r := NewHistoryRecorder("", 90, 5*time.Second, nil)
	addHistoryBatch(t, r, 0)
	if err := r.Flush(); err != nil || r.journalPath != "" || r.journalSeq != 0 || r.dirtyCount != 0 {
		t.Fatalf("unexpected persistence in memory-only recorder: %v", err)
	}
}
