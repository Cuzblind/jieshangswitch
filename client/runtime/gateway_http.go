package clientruntime

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"net/http"
	"net/http/httptrace"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

const (
	gatewayReadTimeout    = 8 * time.Second
	gatewayAttemptTimeout = 4 * time.Second
	gatewayReadAttempts   = 3
)

type gatewayErrorKind string

const (
	gatewayDNS        gatewayErrorKind = "DNS"
	gatewayTLS        gatewayErrorKind = "TLS"
	gatewayProxy      gatewayErrorKind = "代理"
	gatewayTimeout    gatewayErrorKind = "超时"
	gatewayStatus     gatewayErrorKind = "HTTP"
	gatewayResponse   gatewayErrorKind = "响应异常"
	gatewayConnection gatewayErrorKind = "连接中断"
)

type gatewayError struct {
	kind   gatewayErrorKind
	status int
	cause  error
}

func (e *gatewayError) Error() string {
	if e.status != 0 {
		return fmt.Sprintf("%s %d", e.kind, e.status)
	}
	return string(e.kind)
}

func (e *gatewayError) Unwrap() error { return e.cause }

func (e *gatewayError) hint() string {
	switch e.kind {
	case gatewayDNS:
		return "无法解析网关地址，请检查 DNS 和网络设置"
	case gatewayTLS:
		return "无法验证网关的安全连接，请检查系统时间和证书"
	case gatewayProxy:
		return "无法通过代理访问网关，请检查系统代理设置"
	case gatewayTimeout:
		return "网关响应超时，请检查网络后再试"
	case gatewayResponse:
		return "网关返回了异常响应，请稍后再试"
	case gatewayStatus:
		switch e.status {
		case http.StatusUnauthorized, http.StatusForbidden:
			return "连接凭证已失效或没有权限，请回首页重新接上"
		case http.StatusTooManyRequests:
			return "网关请求过多，请稍后再试"
		case http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
			return "网关或上游暂时不可用，请稍后再试"
		}
	}
	return "暂时连不上服务器，请检查网络后再试"
}

type gatewayTiming struct {
	total, dns, connect, tls, firstByte time.Duration
	reused                              bool
}

type gatewayResult struct {
	status     int
	body       []byte
	retryAfter string
	timing     gatewayTiming
}

func newGatewayTransport() *http.Transport {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = systemAwareProxy
	transport.MaxIdleConnsPerHost = 8
	return transport
}

func gatewayFailure(err error, status int, tlsFailed bool) *gatewayError {
	failure := &gatewayError{kind: gatewayConnection, cause: err}
	var dns *net.DNSError
	var operation *net.OpError
	var unknownAuthority x509.UnknownAuthorityError
	var hostname x509.HostnameError
	var certificate x509.CertificateInvalidError
	var timeout net.Error
	switch {
	case status == http.StatusProxyAuthRequired || (errors.As(err, &operation) && operation.Op == "proxyconnect"):
		failure.kind, failure.status = gatewayProxy, status
	case errors.As(err, &dns):
		failure.kind = gatewayDNS
	case errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &timeout) && timeout.Timeout()):
		failure.kind = gatewayTimeout
	case tlsFailed || errors.As(err, &unknownAuthority) || errors.As(err, &hostname) || errors.As(err, &certificate):
		failure.kind = gatewayTLS
	case err != nil:
		failure.kind = gatewayConnection
	default:
		failure.kind, failure.status = gatewayStatus, status
	}
	return failure
}

func boundedGatewayBody(r io.Reader, limit int64) ([]byte, error) {
	body, err := io.ReadAll(io.LimitReader(r, limit+1))
	if int64(len(body)) > limit {
		return nil, &gatewayError{kind: gatewayResponse}
	}
	return body, err
}

func gatewayAttempt(client *http.Client, req *http.Request, limit int64) (gatewayResult, *gatewayError) {
	var result gatewayResult
	var mu sync.Mutex // trace callbacks can run concurrently, including after cancellation
	var timing gatewayTiming
	var dns, handshake time.Time
	connecting := make(map[string]time.Time)
	var tlsFailed bool
	started := time.Now()
	trace := &httptrace.ClientTrace{
		DNSStart: func(httptrace.DNSStartInfo) { mu.Lock(); dns = time.Now(); mu.Unlock() },
		DNSDone:  func(httptrace.DNSDoneInfo) { mu.Lock(); timing.dns = time.Since(dns); mu.Unlock() },
		ConnectStart: func(network, addr string) {
			mu.Lock()
			connecting[network+" "+addr] = time.Now()
			mu.Unlock()
		},
		ConnectDone: func(network, addr string, _ error) {
			mu.Lock()
			if start := connecting[network+" "+addr]; !start.IsZero() {
				timing.connect = time.Since(start)
			}
			mu.Unlock()
		},
		TLSHandshakeStart: func() { mu.Lock(); handshake = time.Now(); mu.Unlock() },
		TLSHandshakeDone: func(_ tls.ConnectionState, err error) {
			mu.Lock()
			timing.tls, tlsFailed = time.Since(handshake), err != nil
			mu.Unlock()
		},
		GotConn:              func(info httptrace.GotConnInfo) { mu.Lock(); timing.reused = info.Reused; mu.Unlock() },
		GotFirstResponseByte: func() { mu.Lock(); timing.firstByte = time.Since(started); mu.Unlock() },
	}
	resp, err := client.Do(req.WithContext(httptrace.WithClientTrace(req.Context(), trace)))
	if err == nil {
		result.status, result.retryAfter = resp.StatusCode, resp.Header.Get("Retry-After")
		result.body, err = boundedGatewayBody(resp.Body, limit)
		resp.Body.Close()
	}
	mu.Lock()
	timing.total = time.Since(started)
	result.timing = timing
	failedTLS := tlsFailed
	mu.Unlock()
	// A broken or oversized error body must not mask a denial or Retry-After.
	if result.status != 0 && (result.status < 200 || result.status >= 300) {
		return result, gatewayFailure(nil, result.status, failedTLS)
	}
	if err != nil {
		var failure *gatewayError
		if errors.As(err, &failure) {
			return result, failure
		}
		return result, gatewayFailure(err, 0, failedTLS)
	}
	return result, nil
}

func gatewayRetryable(err *gatewayError) bool {
	if err == nil {
		return false
	}
	// Only the bounded GET loop uses this policy. A cold TLS connection
	// can exhaust one attempt while the parent still has time to recover.
	if err.kind == gatewayTimeout {
		return true
	}
	switch err.status {
	case 429, 502, 503, 504:
		return true
	}
	return errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) ||
		isConnResetErr(err) || errors.Is(err, syscall.EPIPE)
}

func gatewayRetryDelay(attempt int, header string, now time.Time) time.Duration {
	delay := time.Duration(40*(1<<attempt)+rand.IntN(40)) * time.Millisecond
	header = strings.TrimSpace(header)
	if seconds, err := strconv.ParseUint(header, 10, 31); err == nil {
		return max(delay, time.Duration(seconds)*time.Second)
	}
	if when, err := http.ParseTime(header); err == nil {
		return max(delay, when.Sub(now))
	}
	return delay
}

func (a *App) gatewayGet(ctx context.Context, path, secret string, limit int64) (gatewayResult, *gatewayError) {
	return a.gatewayGetAttempts(ctx, path, secret, limit, gatewayReadAttempts)
}

func (a *App) gatewayGetAttempts(ctx context.Context, path, secret string, limit int64, maxAttempts int) (gatewayResult, *gatewayError) {
	ctx, cancel := context.WithTimeout(ctx, gatewayReadTimeout)
	defer cancel()
	deadline, _ := ctx.Deadline()
	start := time.Now()
	var result gatewayResult
	var failure *gatewayError
	attempts := 0
	for attempt := range maxAttempts {
		attempts++
		attemptCtx, stop := context.WithTimeout(ctx, gatewayAttemptTimeout)
		req, err := http.NewRequestWithContext(attemptCtx, http.MethodGet, a.origin+path, nil)
		if err != nil {
			stop()
			return result, gatewayFailure(err, 0, false)
		}
		if secret != "" {
			req.Header.Set("Authorization", "Bearer "+secret)
		}
		result, failure = gatewayAttempt(a.gatewayClient(), req, limit)
		stop()
		if !gatewayRetryable(failure) || attempt+1 == maxAttempts || ctx.Err() != nil {
			break
		}
		delay := gatewayRetryDelay(attempt, result.retryAfter, time.Now())
		if delay >= time.Until(deadline) {
			break
		}
		timer := time.NewTimer(delay)
		select {
		case <-timer.C:
			continue
		case <-ctx.Done():
			timer.Stop()
		}
		break
	}
	if ctx.Err() != context.Canceled {
		a.recordGatewayHealth(strings.SplitN(path, "?", 2)[0], start, result, failure, attempts)
	}
	return result, failure
}

func (a *App) gatewayClient() *http.Client {
	if a.env.HTTP != nil {
		return a.env.HTTP
	}
	return http.DefaultClient
}

type gatewayHealth struct {
	started  time.Time
	elapsed  time.Duration
	timing   gatewayTiming
	outcome  string
	attempts int
}

func (a *App) recordGatewayHealth(label string, start time.Time, result gatewayResult, failure *gatewayError, attempts int) {
	outcome := fmt.Sprintf("HTTP %d", result.status)
	if failure != nil {
		outcome = failure.Error()
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.gatewayHealth == nil {
		a.gatewayHealth = make(map[string]gatewayHealth)
	}
	if !a.gatewayHealth[label].started.After(start) {
		a.gatewayHealthRevision++
		a.gatewayHealth[label] = gatewayHealth{start, time.Since(start), result.timing, outcome, attempts}
	}
}

// Retain one result per known service. This is request history for support,
// never a reason to disable an installed app or infer account ownership.
var diagnosticEndpoints = []string{"/v1/models", "/v1/messages", "/v1/responses", "/api/status", "/api/install/balance", "/api/install/usage", "/api/install/catalog"}

type GatewayCheck struct {
	Endpoint  string `json:"endpoint"`
	At        string `json:"at"`
	Outcome   string `json:"outcome"`
	ElapsedMS int64  `json:"elapsedMs"`
	Attempts  int    `json:"attempts"`
}

func (a *App) gatewayChecks() []GatewayCheck {
	a.mu.Lock()
	defer a.mu.Unlock()
	var checks []GatewayCheck
	for _, endpoint := range diagnosticEndpoints {
		if h, ok := a.gatewayHealth[endpoint]; ok {
			checks = append(checks, GatewayCheck{
				Endpoint: endpoint, At: h.started.Add(h.elapsed).UTC().Format(time.RFC3339),
				Outcome: h.outcome, ElapsedMS: h.elapsed.Milliseconds(), Attempts: h.attempts,
			})
		}
	}
	return checks
}

func (h gatewayHealth) String() string {
	details := []string{h.outcome, fmt.Sprintf("总耗时 %dms", h.elapsed.Milliseconds())}
	if h.attempts > 1 {
		details = append(details, fmt.Sprintf("%d 次尝试", h.attempts))
	}
	if h.timing.reused {
		details = append(details, "复用连接")
	}
	for _, stage := range []struct {
		label    string
		duration time.Duration
	}{{"DNS", h.timing.dns}, {"连接", h.timing.connect}, {"TLS", h.timing.tls}, {"首字节", h.timing.firstByte}} {
		if stage.duration > 0 {
			details = append(details, fmt.Sprintf("%s %dms", stage.label, stage.duration.Milliseconds()))
		}
	}
	return strings.Join(details, " · ")
}
