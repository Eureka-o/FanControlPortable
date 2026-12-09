//go:build windows

package hidwin

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	digcfPresent         = 0x00000002
	digcfDeviceInterface = 0x00000010
	waitObject0          = 0x00000000
	waitTimeout          = 0x00000102
	hidpStatusSuccess    = 0x00110000
)

var (
	hidDLL                       = windows.NewLazySystemDLL("hid.dll")
	setupapiDLL                  = windows.NewLazySystemDLL("setupapi.dll")
	procHidDGetHidGuid           = hidDLL.NewProc("HidD_GetHidGuid")
	procHidDGetAttributes        = hidDLL.NewProc("HidD_GetAttributes")
	procHidDGetPreparsedData     = hidDLL.NewProc("HidD_GetPreparsedData")
	procHidDFreePreparsedData    = hidDLL.NewProc("HidD_FreePreparsedData")
	procHidPGetCaps              = hidDLL.NewProc("HidP_GetCaps")
	procHidDGetInputReport       = hidDLL.NewProc("HidD_GetInputReport")
	procHidDSetOutputReport      = hidDLL.NewProc("HidD_SetOutputReport")
	procHidDGetFeature           = hidDLL.NewProc("HidD_GetFeature")
	procHidDSetFeature           = hidDLL.NewProc("HidD_SetFeature")
	procHidDGetManufacturerStr   = hidDLL.NewProc("HidD_GetManufacturerString")
	procHidDGetProductStr        = hidDLL.NewProc("HidD_GetProductString")
	procSetupDiGetClassDevsW     = setupapiDLL.NewProc("SetupDiGetClassDevsW")
	procSetupDiEnumDeviceIfaces  = setupapiDLL.NewProc("SetupDiEnumDeviceInterfaces")
	procSetupDiGetDeviceIfaceDet = setupapiDLL.NewProc("SetupDiGetDeviceInterfaceDetailW")
	procSetupDiDestroyInfoList   = setupapiDLL.NewProc("SetupDiDestroyDeviceInfoList")
)

type spDeviceInterfaceData struct {
	CbSize             uint32
	InterfaceClassGuid windows.GUID
	Flags              uint32
	Reserved           uintptr
}

type spDeviceInterfaceDetailData struct {
	CbSize     uint32
	DevicePath [1]uint16
}

type hiddAttributes struct {
	Size          uint32
	VendorID      uint16
	ProductID     uint16
	VersionNumber uint16
	_             uint16
}

type hidpCaps struct {
	Usage                     uint16
	UsagePage                 uint16
	InputReportByteLength     uint16
	OutputReportByteLength    uint16
	FeatureReportByteLength   uint16
	Reserved                  [17]uint16
	NumberLinkCollectionNodes uint16
	NumberInputButtonCaps     uint16
	NumberInputValueCaps      uint16
	NumberInputDataIndices    uint16
	NumberOutputButtonCaps    uint16
	NumberOutputValueCaps     uint16
	NumberOutputDataIndices   uint16
	NumberFeatureButtonCaps   uint16
	NumberFeatureValueCaps    uint16
	NumberFeatureDataIndices  uint16
}

var (
	quarantineMu sync.Mutex
	quarantined  = make(map[string]int)
)

func markQuarantined(normPath string) {
	quarantineMu.Lock()
	quarantined[normPath]++
	quarantineMu.Unlock()
}

func releaseQuarantine(normPath string) {
	quarantineMu.Lock()
	if n := quarantined[normPath]; n <= 1 {
		delete(quarantined, normPath)
	} else {
		quarantined[normPath] = n - 1
	}
	quarantineMu.Unlock()
}

func isQuarantined(normPath string) bool {
	quarantineMu.Lock()
	defer quarantineMu.Unlock()
	return quarantined[normPath] > 0
}

// WinProvider implements Provider using pure Win32 HID/SetupAPI syscalls (zero cgo).
type WinProvider struct{}

func NewProvider() Provider {
	return WinProvider{}
}

func (WinProvider) Enumerate(filter Filter) ([]DeviceInfo, error) {
	return Enumerate(filter)
}

func (WinProvider) OpenPath(path string) (Device, error) {
	return OpenPath(path)
}

// Enumerate lists present HID interfaces and queries exact VID/PID/Version/UsagePage/Usage/Caps.
func Enumerate(filter Filter) ([]DeviceInfo, error) {
	paths, err := enumerateHIDPaths()
	if err != nil {
		return nil, err
	}
	seen := make(map[string]bool, len(paths))
	out := make([]DeviceInfo, 0, len(paths))
	for _, p := range paths {
		norm := NormalizePath(p)
		if norm == "" || seen[norm] {
			continue
		}
		seen[norm] = true
		info, ok := probeHIDInfo(p)
		if !ok {
			continue
		}
		if !info.MatchesFilter(filter) {
			continue
		}
		out = append(out, info)
	}
	return out, nil
}

func enumerateHIDPaths() ([]string, error) {
	var guid windows.GUID
	procHidDGetHidGuid.Call(uintptr(unsafe.Pointer(&guid)))

	r1, _, err := procSetupDiGetClassDevsW.Call(
		uintptr(unsafe.Pointer(&guid)),
		0,
		0,
		uintptr(digcfPresent|digcfDeviceInterface),
	)
	if r1 == uintptr(windows.InvalidHandle) {
		return nil, err
	}
	infoSet := windows.Handle(r1)
	defer procSetupDiDestroyInfoList.Call(uintptr(infoSet))

	var paths []string
	for index := uint32(0); ; index++ {
		ifaceData := spDeviceInterfaceData{CbSize: uint32(unsafe.Sizeof(spDeviceInterfaceData{}))}
		r1, _, err = procSetupDiEnumDeviceIfaces.Call(
			uintptr(infoSet),
			0,
			uintptr(unsafe.Pointer(&guid)),
			uintptr(index),
			uintptr(unsafe.Pointer(&ifaceData)),
		)
		if r1 == 0 {
			if errors.Is(err, windows.ERROR_NO_MORE_ITEMS) {
				break
			}
			return paths, err
		}

		var required uint32
		procSetupDiGetDeviceIfaceDet.Call(
			uintptr(infoSet),
			uintptr(unsafe.Pointer(&ifaceData)),
			0,
			0,
			uintptr(unsafe.Pointer(&required)),
			0,
		)
		if required == 0 {
			continue
		}
		buf := make([]byte, required)
		detail := (*spDeviceInterfaceDetailData)(unsafe.Pointer(&buf[0]))
		detail.CbSize = uint32(unsafe.Sizeof(spDeviceInterfaceDetailData{}))
		r1, _, _ = procSetupDiGetDeviceIfaceDet.Call(
			uintptr(infoSet),
			uintptr(unsafe.Pointer(&ifaceData)),
			uintptr(unsafe.Pointer(detail)),
			uintptr(required),
			uintptr(unsafe.Pointer(&required)),
			0,
		)
		if r1 == 0 {
			continue
		}

		offset := unsafe.Offsetof(spDeviceInterfaceDetailData{}.DevicePath)
		chars := int((uintptr(required) - offset) / unsafe.Sizeof(uint16(0)))
		if chars <= 0 {
			continue
		}
		u16 := unsafe.Slice((*uint16)(unsafe.Pointer(uintptr(unsafe.Pointer(&buf[0]))+offset)), chars)
		if path := windows.UTF16ToString(u16); path != "" {
			paths = append(paths, path)
		}
	}
	return paths, nil
}

func probeHIDInfo(path string) (DeviceInfo, bool) {
	pathPtr, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return DeviceInfo{}, false
	}
	// DesiredAccess=0 allows querying attributes/caps even on shared/exclusive HID collections.
	handle, err := windows.CreateFile(
		pathPtr,
		0,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE,
		nil,
		windows.OPEN_EXISTING,
		0,
		0,
	)
	if err != nil || handle == windows.InvalidHandle {
		return DeviceInfo{}, false
	}
	defer windows.CloseHandle(handle)

	return readHandleInfo(handle, path)
}

func readHandleInfo(handle windows.Handle, path string) (DeviceInfo, bool) {
	attrs := hiddAttributes{Size: uint32(unsafe.Sizeof(hiddAttributes{}))}
	r1, _, _ := procHidDGetAttributes.Call(uintptr(handle), uintptr(unsafe.Pointer(&attrs)))
	if r1 == 0 {
		return DeviceInfo{}, false
	}

	info := DeviceInfo{
		Path:         path,
		NormalizedID: NormalizePath(path),
		VID:          attrs.VendorID,
		PID:          attrs.ProductID,
		Version:      attrs.VersionNumber,
	}

	var preparsed uintptr
	r1, _, _ = procHidDGetPreparsedData.Call(uintptr(handle), uintptr(unsafe.Pointer(&preparsed)))
	if r1 != 0 && preparsed != 0 {
		var caps hidpCaps
		status, _, _ := procHidPGetCaps.Call(preparsed, uintptr(unsafe.Pointer(&caps)))
		if uint32(status) == hidpStatusSuccess {
			info.UsagePage = caps.UsagePage
			info.Usage = caps.Usage
			info.InputReportByteLen = caps.InputReportByteLength
			info.OutputReportByteLen = caps.OutputReportByteLength
			info.FeatureReportByteLen = caps.FeatureReportByteLength
		}
		procHidDFreePreparsedData.Call(preparsed)
	}

	var strBuf [128]uint16
	if ok, _, _ := procHidDGetManufacturerStr.Call(uintptr(handle), uintptr(unsafe.Pointer(&strBuf[0])), uintptr(len(strBuf)*2)); ok != 0 {
		info.Manufacturer = windows.UTF16ToString(strBuf[:])
	}
	strBuf = [128]uint16{}
	if ok, _, _ := procHidDGetProductStr.Call(uintptr(handle), uintptr(unsafe.Pointer(&strBuf[0])), uintptr(len(strBuf)*2)); ok != 0 {
		info.Product = windows.UTF16ToString(strBuf[:])
	}
	return info, true
}

type winDevice struct {
	mu       sync.Mutex
	handle   windows.Handle
	info     DeviceInfo
	closed   atomic.Bool
	poisoned atomic.Bool
}

// OpenPath opens an exact HID interface path with FILE_FLAG_OVERLAPPED.
func OpenPath(path string) (Device, error) {
	norm := NormalizePath(path)
	if norm == "" {
		return nil, fmt.Errorf("empty HID device path")
	}
	if isQuarantined(norm) {
		return nil, ErrEndpointQuarantined
	}
	pathPtr, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	handle, err := windows.CreateFile(
		pathPtr,
		windows.GENERIC_READ|windows.GENERIC_WRITE,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE,
		nil,
		windows.OPEN_EXISTING,
		windows.FILE_FLAG_OVERLAPPED,
		0,
	)
	if err != nil {
		return nil, err
	}
	info, ok := readHandleInfo(handle, path)
	if !ok {
		_ = windows.CloseHandle(handle)
		return nil, fmt.Errorf("failed to query HID attributes for %s", path)
	}
	return &winDevice{
		handle: handle,
		info:   info,
	}, nil
}

func (d *winDevice) Info() DeviceInfo {
	return d.info
}

func (d *winDevice) currentHandle() (windows.Handle, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed.Load() || d.poisoned.Load() || d.handle == 0 || d.handle == windows.InvalidHandle {
		return windows.InvalidHandle, ErrDeviceClosed
	}
	return d.handle, nil
}

func (d *winDevice) invalidateAndClose() {
	d.poisoned.Store(true)
	d.mu.Lock()
	h := d.handle
	d.handle = windows.InvalidHandle
	d.closed.Store(true)
	d.mu.Unlock()
	if h != 0 && h != windows.InvalidHandle {
		_ = windows.CancelIoEx(h, nil)
		_ = windows.CloseHandle(h)
	}
}

func (d *winDevice) Close() error {
	d.mu.Lock()
	if d.closed.Swap(true) {
		d.mu.Unlock()
		return nil
	}
	h := d.handle
	d.handle = windows.InvalidHandle
	d.mu.Unlock()
	if h != 0 && h != windows.InvalidHandle {
		_ = windows.CancelIoEx(h, nil)
		return windows.CloseHandle(h)
	}
	return nil
}

// WriteInterrupt performs an OVERLAPPED WriteFile bounded by deadline.
// On timeout it cancels the IRP and inspects GetOverlappedResult(..., true) so callers know
// definitively whether the bytes reached the wire (preventing duplicate fallback writes).
func (d *winDevice) WriteInterrupt(report []byte, deadline time.Time) (WriteOutcome, error) {
	if len(report) == 0 {
		return WriteFailedOrCancelled, ErrInvalidReportLength
	}
	h, err := d.currentHandle()
	if err != nil {
		return WriteFailedOrCancelled, err
	}
	if d.info.OutputReportByteLen > 0 && len(report) != int(d.info.OutputReportByteLen) {
		return WriteFailedOrCancelled, fmt.Errorf("%w: got %d want %d", ErrInvalidReportLength, len(report), d.info.OutputReportByteLen)
	}

	ev, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		return WriteFailedOrCancelled, err
	}
	defer windows.CloseHandle(ev)

	ov := windows.Overlapped{HEvent: ev}
	var written uint32
	err = windows.WriteFile(h, report, &written, &ov)
	if err == nil {
		if written > 0 {
			return WriteSucceeded, nil
		}
		return WriteFailedOrCancelled, fmt.Errorf("hid WriteFile wrote 0 bytes")
	}
	if !errors.Is(err, windows.ERROR_IO_PENDING) {
		return WriteFailedOrCancelled, err
	}

	waitMs := uint32(windows.INFINITE)
	if !deadline.IsZero() {
		rem := time.Until(deadline)
		if rem <= 0 {
			waitMs = 0
		} else {
			waitMs = uint32(rem.Milliseconds())
			if waitMs == 0 {
				waitMs = 1
			}
		}
	}

	waitRes, waitErr := windows.WaitForSingleObject(ev, waitMs)
	switch waitRes {
	case waitObject0:
		var transferred uint32
		if err := windows.GetOverlappedResult(h, &ov, &transferred, false); err != nil {
			return WriteFailedOrCancelled, err
		}
		if transferred > 0 {
			return WriteSucceeded, nil
		}
		return WriteFailedOrCancelled, fmt.Errorf("hid WriteFile completed with 0 bytes")
	case waitTimeout:
		_ = windows.CancelIoEx(h, &ov)
		var transferred uint32
		resErr := windows.GetOverlappedResult(h, &ov, &transferred, true)
		if resErr == nil && transferred > 0 {
			// Completed right as timeout fired: bytes were delivered; MUST NOT fall back.
			return WriteSucceeded, nil
		}
		if errors.Is(resErr, windows.ERROR_OPERATION_ABORTED) || resErr != nil {
			return WriteFailedOrCancelled, context.DeadlineExceeded
		}
		return WriteUnknown, context.DeadlineExceeded
	default:
		_ = windows.CancelIoEx(h, &ov)
		var transferred uint32
		_ = windows.GetOverlappedResult(h, &ov, &transferred, true)
		return WriteUnknown, fmt.Errorf("hid WriteFile wait failed: %v", waitErr)
	}
}

// runSyncControlBounded isolates synchronous hid.dll control transfers (which lack OVERLAPPED)
// behind a hard deadline. On timeout, the handle is closed to unwind the kernel IRP and the
// physical endpoint is quarantined until the helper goroutine exits.
func (d *winDevice) runSyncControlBounded(deadline time.Time, fn func(h windows.Handle) error) error {
	h, err := d.currentHandle()
	if err != nil {
		return err
	}
	if !deadline.IsZero() && !time.Now().Before(deadline) {
		return context.DeadlineExceeded
	}

	done := make(chan error, 1)
	normPath := d.info.NormalizedID
	go func() {
		done <- fn(h)
	}()

	if deadline.IsZero() {
		return <-done
	}
	timer := time.NewTimer(time.Until(deadline))
	defer timer.Stop()

	select {
	case err := <-done:
		return err
	case <-timer.C:
		// Deadline expired while blocking syscall is still inside kernel:
		// quarantine endpoint until goroutine exits and close handle to trigger cancellation.
		markQuarantined(normPath)
		d.invalidateAndClose()
		go func() {
			<-done
			releaseQuarantine(normPath)
		}()
		return context.DeadlineExceeded
	}
}

func (d *winDevice) SetOutputReport(report []byte, deadline time.Time) error {
	if len(report) == 0 {
		return ErrInvalidReportLength
	}
	if d.info.OutputReportByteLen > 0 && len(report) != int(d.info.OutputReportByteLen) {
		return fmt.Errorf("%w: got %d want %d", ErrInvalidReportLength, len(report), d.info.OutputReportByteLen)
	}
	buf := append([]byte(nil), report...)
	return d.runSyncControlBounded(deadline, func(h windows.Handle) error {
		r1, _, callErr := procHidDSetOutputReport.Call(
			uintptr(h),
			uintptr(unsafe.Pointer(&buf[0])),
			uintptr(len(buf)),
		)
		if r1 == 0 {
			return fmt.Errorf("HidD_SetOutputReport failed: %w", callErr)
		}
		return nil
	})
}

func (d *winDevice) WriteWithFallback(report []byte, deadline time.Time) error {
	return ExecuteWriteWithFallback(
		time.Now,
		300*time.Millisecond,
		deadline,
		func(stepDeadline time.Time) (WriteOutcome, error) {
			return d.WriteInterrupt(report, stepDeadline)
		},
		func(finalDeadline time.Time) error {
			return d.SetOutputReport(report, finalDeadline)
		},
	)
}

func (d *winDevice) ReadInterrupt(deadline time.Time) ([]byte, error) {
	h, err := d.currentHandle()
	if err != nil {
		return nil, err
	}
	length := int(d.info.InputReportByteLen)
	if length <= 0 {
		length = 64
	}
	buf := make([]byte, length)

	ev, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		return nil, err
	}
	defer windows.CloseHandle(ev)

	ov := windows.Overlapped{HEvent: ev}
	var read uint32
	err = windows.ReadFile(h, buf, &read, &ov)
	if err == nil {
		return buf[:read], nil
	}
	if !errors.Is(err, windows.ERROR_IO_PENDING) {
		return nil, err
	}

	waitMs := uint32(windows.INFINITE)
	if !deadline.IsZero() {
		rem := time.Until(deadline)
		if rem <= 0 {
			waitMs = 0
		} else {
			waitMs = uint32(rem.Milliseconds())
			if waitMs == 0 {
				waitMs = 1
			}
		}
	}

	waitRes, waitErr := windows.WaitForSingleObject(ev, waitMs)
	switch waitRes {
	case waitObject0:
		var transferred uint32
		if err := windows.GetOverlappedResult(h, &ov, &transferred, false); err != nil {
			return nil, err
		}
		return buf[:transferred], nil
	case waitTimeout:
		_ = windows.CancelIoEx(h, &ov)
		var transferred uint32
		if err := windows.GetOverlappedResult(h, &ov, &transferred, true); err == nil && transferred > 0 {
			return buf[:transferred], nil
		}
		return nil, context.DeadlineExceeded
	default:
		_ = windows.CancelIoEx(h, &ov)
		var transferred uint32
		_ = windows.GetOverlappedResult(h, &ov, &transferred, true)
		return nil, fmt.Errorf("hid ReadFile wait failed: %v", waitErr)
	}
}

func (d *winDevice) GetInputReport(reportID byte, length int, deadline time.Time) ([]byte, error) {
	if length <= 0 {
		length = int(d.info.InputReportByteLen)
	}
	if length <= 0 {
		return nil, ErrInvalidReportLength
	}
	if d.info.InputReportByteLen > 0 && length != int(d.info.InputReportByteLen) {
		return nil, fmt.Errorf("%w: got %d want %d", ErrInvalidReportLength, length, d.info.InputReportByteLen)
	}
	buf := make([]byte, length)
	buf[0] = reportID
	err := d.runSyncControlBounded(deadline, func(h windows.Handle) error {
		r1, _, callErr := procHidDGetInputReport.Call(
			uintptr(h),
			uintptr(unsafe.Pointer(&buf[0])),
			uintptr(len(buf)),
		)
		if r1 == 0 {
			return fmt.Errorf("HidD_GetInputReport failed: %w", callErr)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return buf, nil
}

func (d *winDevice) GetFeatureReport(reportID byte, length int, deadline time.Time) ([]byte, error) {
	if length <= 0 {
		length = int(d.info.FeatureReportByteLen)
	}
	if length <= 0 {
		return nil, ErrInvalidReportLength
	}
	if d.info.FeatureReportByteLen > 0 && length != int(d.info.FeatureReportByteLen) {
		return nil, fmt.Errorf("%w: got %d want %d", ErrInvalidReportLength, length, d.info.FeatureReportByteLen)
	}
	buf := make([]byte, length)
	buf[0] = reportID
	err := d.runSyncControlBounded(deadline, func(h windows.Handle) error {
		r1, _, callErr := procHidDGetFeature.Call(
			uintptr(h),
			uintptr(unsafe.Pointer(&buf[0])),
			uintptr(len(buf)),
		)
		if r1 == 0 {
			return fmt.Errorf("HidD_GetFeature failed: %w", callErr)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return buf, nil
}

func (d *winDevice) SetFeatureReport(report []byte, deadline time.Time) error {
	if len(report) == 0 {
		return ErrInvalidReportLength
	}
	if d.info.FeatureReportByteLen > 0 && len(report) != int(d.info.FeatureReportByteLen) {
		return fmt.Errorf("%w: got %d want %d", ErrInvalidReportLength, len(report), d.info.FeatureReportByteLen)
	}
	buf := append([]byte(nil), report...)
	return d.runSyncControlBounded(deadline, func(h windows.Handle) error {
		r1, _, callErr := procHidDSetFeature.Call(
			uintptr(h),
			uintptr(unsafe.Pointer(&buf[0])),
			uintptr(len(buf)),
		)
		if r1 == 0 {
			return fmt.Errorf("HidD_SetFeature failed: %w", callErr)
		}
		return nil
	})
}
