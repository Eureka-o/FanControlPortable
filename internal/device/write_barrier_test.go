package device

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Eureka-o/FanControlPortable/internal/types"
)

func TestWriteBarrier(t *testing.T) {
	manager := NewManager(nil)
	manager.BlockWrites()
	if !manager.writesBlocked.Load() {
		t.Fatal("writes should be blocked during suspend")
	}
	manager.isConnected = true
	manager.deviceType = types.DeviceTransportWiFi
	if manager.SetTargetSpeed(50, types.FanSpeedUnitPercent) {
		t.Fatal("target write should be rejected during suspend")
	}
	manager.DisconnectSilently()
	if manager.IsConnected() {
		t.Fatal("write barrier must not block device disconnect")
	}
	manager.UnblockWrites()
	if manager.writesBlocked.Load() {
		t.Fatal("writes should resume after a ready connection")
	}
}

func TestBlockWritesCancelsInFlightWiFiConnect(t *testing.T) {
	requestStarted := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, request *http.Request) {
		select {
		case <-requestStarted:
		default:
			close(requestStarted)
		}
		<-request.Context().Done()
	}))
	defer server.Close()

	manager := NewManager(nil)
	manager.Configure(types.DeviceTransportWiFi, server.URL)
	connectDone := make(chan struct{})
	go func() {
		manager.Connect()
		close(connectDone)
	}()

	select {
	case <-requestStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("WiFi connect request did not start")
	}
	started := time.Now()
	manager.BlockWrites()
	if elapsed := time.Since(started); elapsed > 750*time.Millisecond {
		t.Fatalf("BlockWrites waited %v for in-flight I/O instead of canceling it", elapsed)
	}
	select {
	case <-connectDone:
	case <-time.After(time.Second):
		t.Fatal("canceled WiFi connect did not finish")
	}
}

func TestDisconnectCancelsPendingSpeedPush(t *testing.T) {
	manager := NewManager(nil)
	manager.isConnected = true
	manager.deviceType = types.DeviceTransportWiFi

	firstStarted := make(chan struct{})
	releaseFirst := make(chan struct{})
	firstDone := make(chan bool, 1)
	manager.PushSpeedAsync(
		func() bool {
			close(firstStarted)
			<-releaseFirst
			return true
		},
		func(ok bool) {
			firstDone <- ok
		},
	)
	<-firstStarted

	pendingRan := make(chan struct{})
	pendingDone := make(chan bool, 1)
	manager.PushSpeedAsync(
		func() bool {
			close(pendingRan)
			return true
		},
		func(ok bool) {
			pendingDone <- ok
		},
	)

	manager.DisconnectSilently()
	close(releaseFirst)

	select {
	case <-firstDone:
	case <-time.After(time.Second):
		t.Fatal("in-flight push did not complete")
	}
	select {
	case <-pendingRan:
		t.Fatal("pending speed push ran after DisconnectSilently()")
	case <-time.After(50 * time.Millisecond):
	}
	select {
	case <-pendingDone:
		t.Fatal("canceled pending push still called done callback unexpectedly")
	default:
	}
}

func TestDisconnectWithStaleGenerationPreservesPendingPush(t *testing.T) {
	manager := NewManager(nil)
	manager.isConnected = true
	manager.deviceType = types.DeviceTransportWiFi
	manager.connectionGen.Store(5)

	firstStarted := make(chan struct{})
	releaseFirst := make(chan struct{})
	secondRan := make(chan struct{})
	manager.PushSpeedAsync(
		func() bool {
			close(firstStarted)
			<-releaseFirst
			return true
		},
		nil,
	)
	<-firstStarted
	manager.PushSpeedAsync(
		func() bool {
			close(secondRan)
			return true
		},
		nil,
	)

	// Stale generation (4 != 5) must NOT cancel pending push or disconnect current connection.
	if manager.DisconnectIfConnectionGeneration(4) {
		t.Fatal("stale generation disconnect must return false")
	}
	if !manager.IsConnected() {
		t.Fatal("stale generation disconnect closed active connection")
	}

	close(releaseFirst)
	select {
	case <-secondRan:
	case <-time.After(time.Second):
		t.Fatal("stale generation disconnect cancelled active connection's pending push")
	}
}
