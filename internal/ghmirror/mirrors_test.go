package ghmirror

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestIsTrustedMirrorHost(t *testing.T) {
	for _, host := range []string{"gh-proxy.com", "HK.GH-PROXY.ORG", "gh-proxy.org", "ghfast.top", "cdn.jsdelivr.net"} {
		if !IsTrustedMirrorHost(host) {
			t.Fatalf("expected %q to be trusted", host)
		}
	}
	for _, host := range []string{"evil.example", "gh-proxy.com.evil.test", ""} {
		if IsTrustedMirrorHost(host) {
			t.Fatalf("expected %q to be rejected", host)
		}
	}
}

func TestBuildCandidates(t *testing.T) {
	raw := "https://raw.githubusercontent.com/Eureka-o/FanControl-Plugins/main/catalog.json"
	cands := BuildCandidates(raw)
	if len(cands) != 6 {
		t.Fatalf("expected 6 candidates for raw github URL, got %d", len(cands))
	}
	if cands[len(cands)-1].URL != "https://cdn.jsdelivr.net/gh/Eureka-o/FanControl-Plugins@main/catalog.json" {
		t.Fatalf("unexpected jsdelivr URL: %q", cands[len(cands)-1].URL)
	}

	rel := "https://github.com/Eureka-o/FanControl-Plugins/releases/download/omen-fan-v1.0.0/omen-fan.zip"
	relCands := BuildCandidates(rel)
	if len(relCands) != 5 {
		t.Fatalf("expected 5 candidates for github release URL, got %d", len(relCands))
	}

	local := "https://custom.local.test/pkg.zip"
	localCands := BuildCandidates(local)
	if len(localCands) != 1 || localCands[0].URL != local {
		t.Fatalf("expected non-GitHub URL untouched, got %+v", localCands)
	}
}

func TestRaceGetSelectsFastestValidCandidate(t *testing.T) {
	slowSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
			return
		case <-time.After(350 * time.Millisecond):
			_, _ = w.Write([]byte("valid-slow"))
		}
	}))
	defer slowSrv.Close()

	badSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("<html>corrupt-fast</html>"))
	}))
	defer badSrv.Close()

	fastSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(20 * time.Millisecond)
		_, _ = w.Write([]byte("valid-fast"))
	}))
	defer fastSrv.Close()

	cands := []Candidate{
		{Name: "origin", Label: "GitHub 源站", URL: slowSrv.URL},
		{Name: "bad-mirror", Label: "故障镜像", URL: badSrv.URL},
		{Name: "fast-mirror", Label: "高速镜像", URL: fastSrv.URL},
	}

	data, winner, latencyMs, err := RaceGet(context.Background(), cands, &http.Client{Timeout: 2 * time.Second}, nil, 1024, func(b []byte) error {
		if !strings.HasPrefix(string(b), "valid-") {
			return fmt.Errorf("unexpected payload")
		}
		return nil
	})
	if err != nil {
		t.Fatalf("RaceGet failed: %v", err)
	}
	if string(data) != "valid-fast" || winner.Name != "fast-mirror" || latencyMs <= 0 {
		t.Fatalf("unexpected winner=%+v latency=%d data=%q", winner, latencyMs, string(data))
	}
}

func TestRankByLatencyOrdersFastestFirstAndFallsBack(t *testing.T) {
	slowSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(110 * time.Millisecond)
		w.WriteHeader(http.StatusOK)
	}))
	defer slowSrv.Close()

	errSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer errSrv.Close()

	fastSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Force HEAD 405 -> fallback 1-byte range GET probe.
		if r.Method == http.MethodHead {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		_, _ = w.Write([]byte("ok"))
	}))
	defer fastSrv.Close()

	cands := []Candidate{
		{Name: "origin", Label: "GitHub 源站", URL: slowSrv.URL},
		{Name: "broken", Label: "失效镜像", URL: errSrv.URL},
		{Name: "fast", Label: "低延迟镜像", URL: fastSrv.URL},
	}
	ranked := RankByLatency(context.Background(), cands, &http.Client{Timeout: 2 * time.Second}, "TestAgent")
	if len(ranked) != 3 {
		t.Fatalf("expected 3 ranked entries, got %d", len(ranked))
	}
	if ranked[0].Name != "fast" || !ranked[0].Probed {
		t.Fatalf("expected fast mirror first, got %+v", ranked[0])
	}
	if ranked[2].Name != "broken" || ranked[2].Probed {
		t.Fatalf("expected broken mirror at tail unprobed, got %+v", ranked[2])
	}
}

func TestRaceGetBestPrefersFresherAuthoritativeOverFastStaleCDN(t *testing.T) {
	staleCDN := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("stale-v1"))
	}))
	defer staleCDN.Close()

	freshMirror := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(60 * time.Millisecond)
		_, _ = w.Write([]byte("fresh-v2"))
	}))
	defer freshMirror.Close()

	slowOrigin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
			return
		case <-time.After(800 * time.Millisecond):
			_, _ = w.Write([]byte("fresh-v2"))
		}
	}))
	defer slowOrigin.Close()

	client := &http.Client{Timeout: 2 * time.Second}
	routes := []DownloadRoute{
		{Candidate: Candidate{Name: "jsdelivr", Label: "jsDelivr 镜像", URL: staleCDN.URL}, Client: client},
		{Candidate: Candidate{Name: "gh-proxy.org", Label: "gh-proxy.org 镜像", URL: freshMirror.URL}, Client: client},
		{Candidate: Candidate{Name: "origin", Label: "GitHub 源站", URL: slowOrigin.URL}, Client: client},
	}

	data, winner, _, err := RaceGetBest(
		context.Background(),
		routes,
		nil,
		1024,
		120*time.Millisecond,
		600*time.Millisecond,
		func(cand Candidate, b []byte) (RaceScore, error) {
			if string(b) == "stale-v1" {
				return RaceScore{Freshness: 100, Richness: 2, Authoritative: cand.Name != "jsdelivr"}, nil
			}
			return RaceScore{Freshness: 200, Richness: 3, Authoritative: cand.Name != "jsdelivr"}, nil
		},
	)
	if err != nil {
		t.Fatalf("RaceGetBest failed: %v", err)
	}
	if string(data) != "fresh-v2" || winner.Name != "gh-proxy.org" {
		t.Fatalf("expected fresh-v2 from gh-proxy.org, got %q from %+v", string(data), winner)
	}
}

func TestRaceGetBestFallsBackToCDNWhenAuthoritativeUnavailable(t *testing.T) {
	cdnSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("cdn-only"))
	}))
	defer cdnSrv.Close()

	brokenSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer brokenSrv.Close()

	client := &http.Client{Timeout: 2 * time.Second}
	routes := []DownloadRoute{
		{Candidate: Candidate{Name: "jsdelivr", Label: "jsDelivr 镜像", URL: cdnSrv.URL}, Client: client},
		{Candidate: Candidate{Name: "origin", Label: "GitHub 源站", URL: brokenSrv.URL}, Client: client},
	}

	data, winner, _, err := RaceGetBest(
		context.Background(),
		routes,
		nil,
		1024,
		100*time.Millisecond,
		400*time.Millisecond,
		func(cand Candidate, b []byte) (RaceScore, error) {
			return RaceScore{Freshness: 100, Authoritative: cand.Name != "jsdelivr"}, nil
		},
	)
	if err != nil {
		t.Fatalf("RaceGetBest fallback failed: %v", err)
	}
	if string(data) != "cdn-only" || winner.Name != "jsdelivr" {
		t.Fatalf("expected jsdelivr fallback, got %q from %+v", string(data), winner)
	}
}

func TestRaceDownloadSelectsFastestValidAndFailsOverFromStalledLeader(t *testing.T) {
	payload := append([]byte("PK\x03\x04"), []byte(strings.Repeat("fancontrol-payload-", 2000))...)

	corruptFast := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("<html>blocked</html>"))
	}))
	defer corruptFast.Close()

	// Fast header + >commitBytes then stalls/corrupts at EOF.
	stallingFast := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(payload[:4096])
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		_, _ = w.Write([]byte("CORRUPTED-TAIL"))
	}))
	defer stallingFast.Close()

	healthyMirror := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(45 * time.Millisecond)
		_, _ = w.Write(payload)
	}))
	defer healthyMirror.Close()

	dest := t.TempDir() + "/pkg.zip"
	client := &http.Client{Timeout: 3 * time.Second}
	routes := []DownloadRoute{
		{Candidate: Candidate{Name: "corrupt", Label: "错误镜像", URL: corruptFast.URL}, Client: client},
		{Candidate: Candidate{Name: "bad-leader", Label: "损坏领跑", URL: stallingFast.URL}, Client: client},
		{Candidate: Candidate{Name: "healthy", Label: "健康镜像", URL: healthyMirror.URL}, Client: client},
	}

	winner, shaHex, _, err := RaceDownload(context.Background(), routes, dest, RaceDownloadOptions{
		MaxBytes:    1 << 20,
		CommitBytes: 2048,
		ValidateHeader: func(prefix []byte, resp *http.Response) error {
			if len(prefix) < 4 || string(prefix[:4]) != "PK\x03\x04" {
				return fmt.Errorf("not a zip")
			}
			return nil
		},
		ValidateFile: func(path string, gotSHA string, size int64) error {
			if size != int64(len(payload)) {
				return fmt.Errorf("unexpected size %d", size)
			}
			return nil
		},
	})
	if err != nil {
		t.Fatalf("RaceDownload failed: %v", err)
	}
	if winner.Name != "healthy" || shaHex == "" {
		t.Fatalf("expected healthy winner after failover, got %+v sha=%q", winner, shaHex)
	}
}
