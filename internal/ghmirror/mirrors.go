package ghmirror

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	probeTimeout     = 4 * time.Second
	probeGraceWindow = 250 * time.Millisecond

	// DefaultRaceDownloadCommitBytes is the verified payload threshold at which the fastest
	// streaming route locks in as the leader and cancels slower competitors.
	DefaultRaceDownloadCommitBytes int64 = 256 << 10

	// DefaultRaceDownloadReadIdleTimeout aborts a stalled stream so failover can race remaining routes.
	DefaultRaceDownloadReadIdleTimeout = 15 * time.Second
)

// Candidate describes one downloadable URL route (GitHub origin or a China mirror).
type Candidate struct {
	Name  string
	Label string
	URL   string
}

// DownloadRoute pairs a URL candidate with the HTTP client used to access it.
type DownloadRoute struct {
	Candidate
	Client *http.Client
}

// RaceScore ranks valid payloads returned by RaceGetBest.
type RaceScore struct {
	Freshness     int64
	Richness      int
	Authoritative bool
}

// RaceDownloadOptions configures concurrent mirror+origin file download racing.
type RaceDownloadOptions struct {
	Headers         map[string]string
	MaxBytes        int64
	CommitBytes     int64
	ReadIdleTimeout time.Duration
	ValidateHeader  func(prefix []byte, resp *http.Response) error
	ValidateFile    func(path string, sha256Hex string, size int64) error
	OnProgress      func(received, total int64)
}

// RankedCandidate pairs a Candidate with measured probe latency.
type RankedCandidate struct {
	Candidate
	LatencyMs int64
	Probed    bool
}

var trustedMirrorHosts = map[string]bool{
	"gh-proxy.com":     true,
	"hk.gh-proxy.org":  true,
	"gh-proxy.org":     true,
	"ghfast.top":       true,
	"cdn.jsdelivr.net": true,
}

// IsTrustedMirrorHost reports whether host is a built-in GitHub acceleration mirror.
func IsTrustedMirrorHost(host string) bool {
	return trustedMirrorHosts[strings.ToLower(strings.TrimSpace(host))]
}

// BuildCandidates expands GitHub URLs into origin + China mirror candidates.
// Non-GitHub URLs (local servers, custom hosts) are returned unchanged as a single candidate.
func BuildCandidates(rawURL string) []Candidate {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return nil
	}
	parsed, err := url.Parse(trimmed)
	if err != nil {
		return []Candidate{{Name: "origin", Label: "源站", URL: trimmed}}
	}

	host := strings.ToLower(parsed.Hostname())
	switch host {
	case "raw.githubusercontent.com":
		candidates := []Candidate{
			{Name: "origin", Label: "GitHub 源站", URL: trimmed},
			{Name: "gh-proxy.com", Label: "gh-proxy.com 镜像", URL: "https://gh-proxy.com/" + trimmed},
			{Name: "hk.gh-proxy.org", Label: "hk.gh-proxy.org 镜像", URL: "https://hk.gh-proxy.org/" + trimmed},
			{Name: "gh-proxy.org", Label: "gh-proxy.org 镜像", URL: "https://gh-proxy.org/" + trimmed},
			{Name: "ghfast.top", Label: "ghfast.top 镜像", URL: "https://ghfast.top/" + trimmed},
		}
		if jsd := toJSDelivrRawURL(parsed); jsd != "" {
			candidates = append(candidates, Candidate{Name: "jsdelivr", Label: "jsDelivr 镜像", URL: jsd})
		}
		return candidates

	case "github.com", "api.github.com":
		return []Candidate{
			{Name: "origin", Label: "GitHub 源站", URL: trimmed},
			{Name: "gh-proxy.com", Label: "gh-proxy.com 镜像", URL: "https://gh-proxy.com/" + trimmed},
			{Name: "hk.gh-proxy.org", Label: "hk.gh-proxy.org 镜像", URL: "https://hk.gh-proxy.org/" + trimmed},
			{Name: "gh-proxy.org", Label: "gh-proxy.org 镜像", URL: "https://gh-proxy.org/" + trimmed},
			{Name: "ghfast.top", Label: "ghfast.top 镜像", URL: "https://ghfast.top/" + trimmed},
		}

	default:
		return []Candidate{{Name: "origin", Label: "源站", URL: trimmed}}
	}
}

func toJSDelivrRawURL(parsed *url.URL) string {
	// /<owner>/<repo>/<branch>/<path...>
	parts := strings.SplitN(strings.TrimPrefix(parsed.Path, "/"), "/", 4)
	if len(parts) < 4 || parts[0] == "" || parts[1] == "" || parts[2] == "" || parts[3] == "" {
		return ""
	}
	return fmt.Sprintf("https://cdn.jsdelivr.net/gh/%s/%s@%s/%s", parts[0], parts[1], parts[2], parts[3])
}

type raceResult struct {
	idx       int
	data      []byte
	latencyMs int64
	err       error
}

// RaceGet concurrently fetches candidates and returns the first valid HTTP 200 payload.
func RaceGet(
	ctx context.Context,
	candidates []Candidate,
	client *http.Client,
	headers map[string]string,
	maxBytes int64,
	validate func([]byte) error,
) ([]byte, Candidate, int64, error) {
	if len(candidates) == 0 {
		return nil, Candidate{}, 0, fmt.Errorf("no download candidates provided")
	}
	if client == nil {
		client = http.DefaultClient
	}

	raceCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	ch := make(chan raceResult, len(candidates))
	for i, c := range candidates {
		go func(idx int, cand Candidate) {
			start := time.Now()
			req, err := http.NewRequestWithContext(raceCtx, http.MethodGet, cand.URL, nil)
			if err != nil {
				ch <- raceResult{idx: idx, err: err}
				return
			}
			for k, v := range headers {
				req.Header.Set(k, v)
			}
			if req.Header.Get("User-Agent") == "" {
				req.Header.Set("User-Agent", "FanControl-Downloader")
			}

			resp, err := client.Do(req)
			if err != nil {
				ch <- raceResult{idx: idx, err: err}
				return
			}
			var data []byte
			var readErr error
			if maxBytes > 0 {
				data, readErr = io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
			} else {
				data, readErr = io.ReadAll(resp.Body)
			}
			_ = resp.Body.Close()

			if resp.StatusCode < 200 || resp.StatusCode >= 300 {
				ch <- raceResult{idx: idx, err: fmt.Errorf("%s HTTP %d", cand.Name, resp.StatusCode)}
				return
			}
			if readErr != nil {
				ch <- raceResult{idx: idx, err: readErr}
				return
			}
			if maxBytes > 0 && int64(len(data)) > maxBytes {
				ch <- raceResult{idx: idx, err: fmt.Errorf("%s payload exceeds limit", cand.Name)}
				return
			}
			if validate != nil {
				if vErr := validate(data); vErr != nil {
					ch <- raceResult{idx: idx, err: vErr}
					return
				}
			}
			ms := time.Since(start).Milliseconds()
			if ms < 1 {
				ms = 1
			}
			ch <- raceResult{idx: idx, data: data, latencyMs: ms}
		}(i, c)
	}

	var lastErr error
	for received := 0; received < len(candidates); received++ {
		select {
		case res := <-ch:
			if res.err == nil {
				cancel()
				return res.data, candidates[res.idx], res.latencyMs, nil
			}
			lastErr = res.err
		case <-ctx.Done():
			cancel()
			return nil, Candidate{}, 0, ctx.Err()
		}
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("all download candidates failed")
	}
	return nil, Candidate{}, 0, lastErr
}

// BuildDownloadRoutes expands candidates into concurrent proxy + direct routes when proxyClient
// actually routes requests through a proxy; otherwise it returns one route per candidate to avoid
// redundant duplicate traffic.
func BuildDownloadRoutes(candidates []Candidate, proxyClient, directClient *http.Client) []DownloadRoute {
	if len(candidates) == 0 {
		return nil
	}
	if proxyClient == nil && directClient == nil {
		routes := make([]DownloadRoute, len(candidates))
		for i, c := range candidates {
			routes[i] = DownloadRoute{Candidate: c, Client: http.DefaultClient}
		}
		return routes
	}
	if proxyClient == nil {
		routes := make([]DownloadRoute, len(candidates))
		for i, c := range candidates {
			routes[i] = DownloadRoute{Candidate: c, Client: directClient}
		}
		return routes
	}
	if directClient == nil || proxyClient == directClient {
		routes := make([]DownloadRoute, len(candidates))
		for i, c := range candidates {
			routes[i] = DownloadRoute{Candidate: c, Client: proxyClient}
		}
		return routes
	}
	if !clientUsesProxy(proxyClient, candidates) {
		routes := make([]DownloadRoute, len(candidates))
		for i, c := range candidates {
			routes[i] = DownloadRoute{Candidate: c, Client: directClient}
		}
		return routes
	}

	routes := make([]DownloadRoute, 0, len(candidates)*2)
	for _, c := range candidates {
		routes = append(routes, DownloadRoute{Candidate: c, Client: proxyClient})
	}
	for _, c := range candidates {
		routes = append(routes, DownloadRoute{Candidate: c, Client: directClient})
	}
	return routes
}

func clientUsesProxy(client *http.Client, candidates []Candidate) bool {
	if client == nil {
		return false
	}
	var proxyFn func(*http.Request) (*url.URL, error)
	if client.Transport == nil {
		proxyFn = http.ProxyFromEnvironment
	} else if tr, ok := client.Transport.(*http.Transport); ok {
		if tr.Proxy == nil {
			return false
		}
		proxyFn = tr.Proxy
	} else {
		// Custom RoundTripper (e.g. unit test double): assume distinct from directClient.
		return true
	}

	for _, c := range candidates {
		req, err := http.NewRequest(http.MethodGet, c.URL, nil)
		if err != nil {
			continue
		}
		u, err := proxyFn(req)
		if err != nil || u != nil {
			return true
		}
	}
	return false
}

type scoredRaceResult struct {
	idx       int
	data      []byte
	score     RaceScore
	latencyMs int64
	err       error
}

func isBetterRaceScore(aScore RaceScore, aLatency int64, bScore RaceScore, bLatency int64) bool {
	if aScore.Freshness != bScore.Freshness {
		return aScore.Freshness > bScore.Freshness
	}
	if aScore.Richness != bScore.Richness {
		return aScore.Richness > bScore.Richness
	}
	if aScore.Authoritative != bScore.Authoritative {
		return aScore.Authoritative
	}
	return aLatency < bLatency
}

// RaceGetBest concurrently fetches routes and returns the freshest valid HTTP 200 payload.
// Once an authoritative response arrives, it waits up to graceWindow for any fresher payload;
// if only non-authoritative (long-TTL CDN such as jsDelivr) responses have arrived, it waits up
// to nonAuthGraceWindow for an authoritative or fresher response before accepting it.
func RaceGetBest(
	ctx context.Context,
	routes []DownloadRoute,
	headers map[string]string,
	maxBytes int64,
	graceWindow time.Duration,
	nonAuthGraceWindow time.Duration,
	score func(cand Candidate, data []byte) (RaceScore, error),
) ([]byte, Candidate, int64, error) {
	if len(routes) == 0 {
		return nil, Candidate{}, 0, fmt.Errorf("no download routes provided")
	}

	raceCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	ch := make(chan scoredRaceResult, len(routes))
	for i, rt := range routes {
		go func(idx int, route DownloadRoute) {
			client := route.Client
			if client == nil {
				client = http.DefaultClient
			}
			start := time.Now()
			req, err := http.NewRequestWithContext(raceCtx, http.MethodGet, route.URL, nil)
			if err != nil {
				ch <- scoredRaceResult{idx: idx, err: err}
				return
			}
			for k, v := range headers {
				req.Header.Set(k, v)
			}
			if req.Header.Get("User-Agent") == "" {
				req.Header.Set("User-Agent", "FanControl-Downloader")
			}

			resp, err := client.Do(req)
			if err != nil {
				ch <- scoredRaceResult{idx: idx, err: err}
				return
			}
			var data []byte
			var readErr error
			if maxBytes > 0 {
				data, readErr = io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
			} else {
				data, readErr = io.ReadAll(resp.Body)
			}
			_ = resp.Body.Close()

			if resp.StatusCode < 200 || resp.StatusCode >= 300 {
				ch <- scoredRaceResult{idx: idx, err: fmt.Errorf("%s HTTP %d", route.Name, resp.StatusCode)}
				return
			}
			if readErr != nil {
				ch <- scoredRaceResult{idx: idx, err: readErr}
				return
			}
			if maxBytes > 0 && int64(len(data)) > maxBytes {
				ch <- scoredRaceResult{idx: idx, err: fmt.Errorf("%s payload exceeds limit", route.Name)}
				return
			}
			sc := RaceScore{Authoritative: true}
			if score != nil {
				var sErr error
				sc, sErr = score(route.Candidate, data)
				if sErr != nil {
					ch <- scoredRaceResult{idx: idx, err: sErr}
					return
				}
			}
			ch <- scoredRaceResult{
				idx:       idx,
				data:      data,
				score:     sc,
				latencyMs: maxProbeMs(start),
			}
		}(i, rt)
	}

	var (
		hasBest               bool
		best                  scoredRaceResult
		lastErr               error
		graceTimer            *time.Timer
		graceC                <-chan time.Time
		timerForAuthoritative bool
	)
	stopTimer := func() {
		if graceTimer != nil {
			graceTimer.Stop()
			graceTimer = nil
			graceC = nil
		}
	}
	defer stopTimer()

	for received := 0; received < len(routes); {
		select {
		case res := <-ch:
			received++
			if res.err != nil {
				lastErr = res.err
				continue
			}
			if !hasBest || isBetterRaceScore(res.score, res.latencyMs, best.score, best.latencyMs) {
				best = res
				hasBest = true
			}
			if received >= len(routes) {
				break
			}
			if best.score.Authoritative {
				if graceWindow <= 0 {
					received = len(routes)
					break
				}
				if !timerForAuthoritative {
					stopTimer()
					timerForAuthoritative = true
					graceTimer = time.NewTimer(graceWindow)
					graceC = graceTimer.C
				}
			} else {
				if nonAuthGraceWindow <= 0 {
					received = len(routes)
					break
				}
				if graceTimer == nil {
					graceTimer = time.NewTimer(nonAuthGraceWindow)
					graceC = graceTimer.C
				}
			}
		case <-graceC:
			received = len(routes)
		case <-ctx.Done():
			cancel()
			if hasBest {
				return best.data, routes[best.idx].Candidate, best.latencyMs, nil
			}
			return nil, Candidate{}, 0, ctx.Err()
		}
	}

	cancel()
	if hasBest {
		return best.data, routes[best.idx].Candidate, best.latencyMs, nil
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("all download routes failed")
	}
	return nil, Candidate{}, 0, lastErr
}

// RaceDownload concurrently downloads from origin and mirror routes, selecting whichever
// route delivers the verified payload fastest. For small files, all routes race end-to-end;
// for larger files, the first route to stream CommitBytes of valid payload locks in as leader
// and cancels slower competitors, with automatic failover to remaining routes if the leader stalls
// or fails verification.
func RaceDownload(
	ctx context.Context,
	routes []DownloadRoute,
	destPath string,
	opts RaceDownloadOptions,
) (Candidate, string, int64, error) {
	if len(routes) == 0 {
		return Candidate{}, "", 0, fmt.Errorf("no download routes provided")
	}
	commitBytes := opts.CommitBytes
	if commitBytes <= 0 {
		commitBytes = DefaultRaceDownloadCommitBytes
	}
	idleTimeout := opts.ReadIdleTimeout
	if idleTimeout <= 0 {
		idleTimeout = DefaultRaceDownloadReadIdleTimeout
	}

	workDir := filepath.Dir(destPath)
	remaining := append([]DownloadRoute(nil), routes...)
	var lastErr error

	for round := 0; len(remaining) > 0; round++ {
		if ctx.Err() != nil {
			return Candidate{}, "", 0, ctx.Err()
		}
		winner, shaHex, latencyMs, nextRemaining, err := raceDownloadRound(
			ctx, remaining, workDir, round, commitBytes, idleTimeout, opts,
		)
		if err == nil {
			_ = os.Remove(destPath)
			if renameErr := os.Rename(winner.partPath, destPath); renameErr != nil {
				_ = os.Remove(winner.partPath)
				return Candidate{}, "", 0, fmt.Errorf("保存下载文件失败: %w", renameErr)
			}
			return winner.candidate, shaHex, latencyMs, nil
		}
		lastErr = err
		remaining = nextRemaining
	}

	if lastErr == nil {
		lastErr = fmt.Errorf("all download routes failed")
	}
	return Candidate{}, "", 0, lastErr
}

type downloadWin struct {
	candidate Candidate
	partPath  string
}

func raceDownloadRound(
	ctx context.Context,
	routes []DownloadRoute,
	workDir string,
	round int,
	commitBytes int64,
	idleTimeout time.Duration,
	opts RaceDownloadOptions,
) (downloadWin, string, int64, []DownloadRoute, error) {
	roundCtx, roundCancel := context.WithCancel(ctx)
	defer roundCancel()

	routeCtxs := make([]context.Context, len(routes))
	routeCancels := make([]context.CancelFunc, len(routes))
	cancelledByPeer := make([]atomic.Bool, len(routes))
	timedOut := make([]atomic.Bool, len(routes))
	routeFailed := make([]atomic.Bool, len(routes))
	routeErrs := make([]error, len(routes))
	failRoute := func(idx int, err error) {
		routeErrs[idx] = err
		if !cancelledByPeer[idx].Load() || timedOut[idx].Load() {
			routeFailed[idx].Store(true)
		}
	}

	for i := range routes {
		routeCtxs[i], routeCancels[i] = context.WithCancel(roundCtx)
	}
	defer func() {
		for _, c := range routeCancels {
			c()
		}
	}()

	var (
		stateMu             sync.Mutex
		progressMu          sync.Mutex
		leaderIdx           = -1
		roundDone           bool
		win                 downloadWin
		winSHA              string
		winLatencyMs        int64
		maxReportedReceived int64 = -1
		wg                  sync.WaitGroup
	)

	emitProgress := func(idx int, received, total int64) {
		if opts.OnProgress == nil {
			return
		}
		stateMu.Lock()
		if roundDone || (leaderIdx != -1 && leaderIdx != idx) {
			stateMu.Unlock()
			return
		}
		shouldEmit := leaderIdx == idx || received > maxReportedReceived
		if received > maxReportedReceived {
			maxReportedReceived = received
		}
		stateMu.Unlock()
		if !shouldEmit {
			return
		}
		progressMu.Lock()
		opts.OnProgress(received, total)
		progressMu.Unlock()
	}

	cancelPeersLocked := func(keepIdx int) {
		for j := range routes {
			if j == keepIdx {
				continue
			}
			cancelledByPeer[j].Store(true)
			routeCancels[j]()
		}
	}

	for i, rt := range routes {
		wg.Add(1)
		go func(idx int, route DownloadRoute) {
			defer wg.Done()
			partPath := filepath.Join(workDir, fmt.Sprintf("race-r%d-c%d.part", round, idx))
			keepPart := false
			defer func() {
				if !keepPart {
					_ = os.Remove(partPath)
				}
			}()

			client := route.Client
			if client == nil {
				client = http.DefaultClient
			}
			start := time.Now()
			req, err := http.NewRequestWithContext(routeCtxs[idx], http.MethodGet, route.URL, nil)
			if err != nil {
				failRoute(idx, fmt.Errorf("%s: %w", route.Name, err))
				return
			}
			for k, v := range opts.Headers {
				req.Header.Set(k, v)
			}
			if req.Header.Get("User-Agent") == "" {
				req.Header.Set("User-Agent", "FanControl-Downloader")
			}

			resp, err := client.Do(req)
			if err != nil {
				failRoute(idx, fmt.Errorf("%s: %w", route.Name, err))
				return
			}
			defer resp.Body.Close()

			if resp.StatusCode < 200 || resp.StatusCode >= 300 {
				failRoute(idx, fmt.Errorf("%s 下载失败 (HTTP %d)", route.Name, resp.StatusCode))
				return
			}
			if opts.MaxBytes > 0 && resp.ContentLength > opts.MaxBytes {
				failRoute(idx, fmt.Errorf("%s 安装包体积超过限制 (%d 字节)", route.Name, resp.ContentLength))
				return
			}

			var idleTimer *time.Timer
			if idleTimeout > 0 {
				idleTimer = time.AfterFunc(idleTimeout, func() {
					timedOut[idx].Store(true)
					routeCancels[idx]()
				})
				defer idleTimer.Stop()
			}

			buf := make([]byte, 32*1024)
			var out *os.File
			closeOut := func() {
				if out != nil {
					_ = out.Close()
					out = nil
				}
			}
			defer closeOut()

			hasher := sha256.New()
			var received int64
			validatedHeader := false

			for {
				n, readErr := resp.Body.Read(buf)
				if n > 0 {
					if idleTimer != nil {
						idleTimer.Reset(idleTimeout)
					}
					chunk := buf[:n]
					if !validatedHeader {
						validatedHeader = true
						if opts.ValidateHeader != nil {
							if vErr := opts.ValidateHeader(chunk, resp); vErr != nil {
								failRoute(idx, fmt.Errorf("%s: %w", route.Name, vErr))
								return
							}
						}
						f, createErr := os.Create(partPath)
						if createErr != nil {
							failRoute(idx, fmt.Errorf("创建临时文件失败: %w", createErr))
							return
						}
						out = f
					}

					received += int64(n)
					if opts.MaxBytes > 0 && received > opts.MaxBytes {
						failRoute(idx, fmt.Errorf("%s 下载体积超过限制", route.Name))
						return
					}
					if _, wErr := out.Write(chunk); wErr != nil {
						failRoute(idx, fmt.Errorf("写入下载文件失败: %w", wErr))
						return
					}
					_, _ = hasher.Write(chunk)
					emitProgress(idx, received, resp.ContentLength)

					if len(routes) > 1 && commitBytes > 0 && received >= commitBytes && !errors.Is(readErr, io.EOF) {
						stateMu.Lock()
						if !roundDone && leaderIdx == -1 {
							leaderIdx = idx
							cancelPeersLocked(idx)
						}
						stateMu.Unlock()
					}
				}

				if errors.Is(readErr, io.EOF) {
					if !validatedHeader {
						validatedHeader = true
						if opts.ValidateHeader != nil {
							if vErr := opts.ValidateHeader(nil, resp); vErr != nil {
								failRoute(idx, fmt.Errorf("%s: %w", route.Name, vErr))
								return
							}
						}
						f, createErr := os.Create(partPath)
						if createErr != nil {
							failRoute(idx, fmt.Errorf("创建临时文件失败: %w", createErr))
							return
						}
						out = f
					}
					break
				}
				if readErr != nil {
					if timedOut[idx].Load() {
						failRoute(idx, fmt.Errorf("%s 读取超时", route.Name))
					} else {
						failRoute(idx, fmt.Errorf("%s: %w", route.Name, readErr))
					}
					return
				}
			}

			if idleTimer != nil {
				idleTimer.Stop()
			}
			closeOut()

			shaHex := hex.EncodeToString(hasher.Sum(nil))
			if opts.ValidateFile != nil {
				if vErr := opts.ValidateFile(partPath, shaHex, received); vErr != nil {
					failRoute(idx, fmt.Errorf("%s: %w", route.Name, vErr))
					return
				}
			}

			stateMu.Lock()
			if !roundDone {
				roundDone = true
				win = downloadWin{candidate: route.Candidate, partPath: partPath}
				winSHA = shaHex
				winLatencyMs = maxProbeMs(start)
				keepPart = true
				cancelPeersLocked(idx)
			}
			stateMu.Unlock()
		}(i, rt)
	}

	wg.Wait()
	if roundDone {
		return win, winSHA, winLatencyMs, nil, nil
	}

	nextRemaining := make([]DownloadRoute, 0, len(routes))
	var lastErr error
	for i, rt := range routes {
		if !routeFailed[i].Load() && cancelledByPeer[i].Load() && !timedOut[i].Load() {
			nextRemaining = append(nextRemaining, rt)
			continue
		}
		if routeErrs[i] != nil {
			lastErr = routeErrs[i]
		}
	}
	if lastErr == nil {
		if ctx.Err() != nil {
			lastErr = ctx.Err()
		} else {
			lastErr = fmt.Errorf("all download routes failed")
		}
	}
	return downloadWin{}, "", 0, nextRemaining, lastErr
}

type probeResult struct {
	idx       int
	latencyMs int64
	err       error
}

// RankByLatency concurrently probes candidates and sorts healthy responders by lowest latency first.
// Remaining unprobed or failed candidates are appended in their original order as fallbacks.
func RankByLatency(ctx context.Context, candidates []Candidate, client *http.Client, userAgent string) []RankedCandidate {
	if len(candidates) == 0 {
		return nil
	}
	if len(candidates) == 1 {
		return []RankedCandidate{{Candidate: candidates[0]}}
	}
	if client == nil {
		client = http.DefaultClient
	}
	if strings.TrimSpace(userAgent) == "" {
		userAgent = "FanControl-Downloader"
	}

	probeCtx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()

	ch := make(chan probeResult, len(candidates))
	for i, c := range candidates {
		go func(idx int, cand Candidate) {
			ms, err := probeSingleCandidate(probeCtx, client, cand.URL, userAgent)
			ch <- probeResult{idx: idx, latencyMs: ms, err: err}
		}(i, c)
	}

	healthy := make([]RankedCandidate, 0, len(candidates))
	seenHealthy := make(map[int]bool, len(candidates))
	var graceTimer *time.Timer
	var graceC <-chan time.Time

	completed := 0
	doneCollecting := false
	for completed < len(candidates) && !doneCollecting {
		select {
		case res := <-ch:
			completed++
			if res.err == nil {
				seenHealthy[res.idx] = true
				healthy = append(healthy, RankedCandidate{
					Candidate: candidates[res.idx],
					LatencyMs: res.latencyMs,
					Probed:    true,
				})
				if graceTimer == nil {
					graceTimer = time.NewTimer(probeGraceWindow)
					graceC = graceTimer.C
				}
			}
		case <-graceC:
			doneCollecting = true
		case <-probeCtx.Done():
			doneCollecting = true
		}
	}
	if graceTimer != nil {
		graceTimer.Stop()
	}
	cancel()

	sort.SliceStable(healthy, func(i, j int) bool {
		return healthy[i].LatencyMs < healthy[j].LatencyMs
	})

	ranked := make([]RankedCandidate, 0, len(candidates))
	ranked = append(ranked, healthy...)
	for i, c := range candidates {
		if !seenHealthy[i] {
			ranked = append(ranked, RankedCandidate{
				Candidate: c,
				LatencyMs: -1,
				Probed:    false,
			})
		}
	}
	return ranked
}

func probeSingleCandidate(ctx context.Context, client *http.Client, targetURL, userAgent string) (int64, error) {
	start := time.Now()
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, targetURL, nil)
	if err != nil {
		return 0, err
	}
	req.Header.Set("User-Agent", userAgent)

	resp, err := client.Do(req)
	if err == nil {
		_ = resp.Body.Close()
		if resp.StatusCode >= 200 && resp.StatusCode < 300 {
			return maxProbeMs(start), nil
		}
		if resp.StatusCode != http.StatusMethodNotAllowed && resp.StatusCode != http.StatusNotImplemented {
			return 0, fmt.Errorf("HEAD HTTP %d", resp.StatusCode)
		}
	}

	// Fallback probe using 1-byte range GET when mirrors disallow HEAD.
	reqGet, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
	if err != nil {
		return 0, err
	}
	reqGet.Header.Set("User-Agent", userAgent)
	reqGet.Header.Set("Range", "bytes=0-0")

	start = time.Now()
	respGet, err := client.Do(reqGet)
	if err != nil {
		return 0, err
	}
	_, _ = io.CopyN(io.Discard, respGet.Body, 64)
	_ = respGet.Body.Close()
	if respGet.StatusCode < 200 || respGet.StatusCode >= 300 {
		return 0, fmt.Errorf("GET range HTTP %d", respGet.StatusCode)
	}
	return maxProbeMs(start), nil
}

func maxProbeMs(start time.Time) int64 {
	ms := time.Since(start).Milliseconds()
	if ms < 1 {
		return 1
	}
	return ms
}
