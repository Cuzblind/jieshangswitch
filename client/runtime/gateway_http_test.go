package clientruntime

import (
	"context"
	"crypto/x509"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"testing/synctest"
	"time"
)

type gatewayTestTransport func(*http.Request) (*http.Response, error)

func (f gatewayTestTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestGatewayRetriesWrappedConnectionResetWithinGETBudget(t *testing.T) {
	errnos := []syscall.Errno{syscall.ECONNRESET}
	const wsaConnReset = syscall.Errno(10054)
	if runtime.GOOS == "windows" {
		errnos = append(errnos, wsaConnReset)
	} else if isConnResetErr(wsaConnReset) {
		t.Fatal("accepted a Windows-only errno on a non-Windows platform")
	}
	for _, errno := range errnos {
		var calls int
		app := NewDesktop(Env{Origin: "https://example.invalid", HTTP: &http.Client{
			Transport: gatewayTestTransport(func(r *http.Request) (*http.Response, error) {
				calls++
				if r.Method != http.MethodGet {
					t.Errorf("unexpected HTTP method: %s", r.Method)
				}
				return nil, &net.OpError{Op: "read", Net: "tcp", Err: errno}
			}),
		}}, "test")
		if _, err := app.gatewayGetAttempts(context.Background(), "/reset", "", 128, 2); !errors.Is(err, errno) || calls != 2 {
			t.Fatalf("errno %v got %d attempts and error %v", errno, calls, err)
		}
	}
}

func TestGatewayRetriesTransientGETAndRecordsTimings(t *testing.T) {
	var requests atomic.Int32
	gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.Header.Get("Authorization") != "Bearer "+fakeKey {
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
		switch requests.Add(1) {
		case 1:
			w.Header().Set("Content-Length", "100")
			_, _ = io.WriteString(w, "{")
		case 2:
			w.WriteHeader(http.StatusBadGateway)
		default:
			time.Sleep(12 * time.Millisecond)
			_, _ = io.WriteString(w, `{"data":[{"id":"test-model"}]}`)
		}
	}))
	defer gw.Close()
	app, _ := testDesktopApp(t, gw)
	if err := app.check(fakeKey); err != nil || requests.Load() != 3 {
		t.Fatalf("GET retries=%d, check=%v", requests.Load(), err)
	}
	app.mu.Lock()
	h := app.gatewayHealth["/v1/models"]
	app.mu.Unlock()
	if h.attempts != 3 || h.timing.firstByte < 10*time.Millisecond || h.elapsed < h.timing.firstByte {
		t.Fatalf("unexpected timings: %+v", h)
	}
	report := app.supportReport()
	for _, feature := range []string{"/v1/models", "HTTP 200", "总耗时", "首字节", "3 次尝试"} {
		if !strings.Contains(report, feature) {
			t.Errorf("report missing %q: %s", feature, report)
		}
	}
	if strings.Contains(report, fakeKey) {
		t.Fatal("support report exposed the credential")
	}
}

func TestGatewayRateLimitRespectsRetryAfterAndDeadline(t *testing.T) {
	var calls atomic.Int32
	gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 || r.URL.Path == "/long" {
			delay := "1"
			if r.URL.Path == "/long" {
				delay = "60"
			}
			w.Header().Set("Retry-After", delay)
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		_, _ = io.WriteString(w, "{}")
	}))
	defer gw.Close()
	app, _ := testDesktopApp(t, gw)
	start := time.Now()
	if result, err := app.gatewayGet(context.Background(), "/short", "", 256); err != nil ||
		result.status != 200 || calls.Load() != 2 || time.Since(start) < time.Second {
		t.Fatalf("Retry-After was ignored: result=%+v err=%v calls=%d elapsed=%v", result, err, calls.Load(), time.Since(start))
	}
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	if _, err := app.gatewayGet(ctx, "/long", "", 256); err == nil || err.status != 429 || calls.Load() != 3 {
		t.Fatalf("retried beyond the deadline: %v, calls=%d", err, calls.Load())
	}
	now := time.Now().Truncate(time.Second)
	if got := gatewayRetryDelay(0, now.Add(3*time.Second).UTC().Format(http.TimeFormat), now); got != 3*time.Second {
		t.Fatalf("HTTP-date Retry-After: %v", got)
	}
}

func TestGatewayDoesNotRetryAuthorizationOrUnboundedBodies(t *testing.T) {
	var calls atomic.Int32
	gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Path == "/denied" {
			w.WriteHeader(http.StatusUnauthorized)
		}
		_, _ = io.WriteString(w, strings.Repeat("x", 8192))
	}))
	defer gw.Close()
	app, _ := testDesktopApp(t, gw)
	for path, kind := range map[string]gatewayErrorKind{"/ok": gatewayResponse, "/denied": gatewayStatus} {
		res, err := app.gatewayGet(context.Background(), path, fakeKey, 128)
		if err == nil || err.kind != kind || len(res.body) > 128 {
			t.Fatalf("%s: result=%+v err=%v", path, res, err)
		}
	}
	if calls.Load() != 2 {
		t.Fatalf("nontransient gateway responses were retried: %d", calls.Load())
	}
}

func TestGatewayDiagnosticsClassifyNetworkFailures(t *testing.T) {
	for _, tc := range []struct {
		kind gatewayErrorKind
		err  error
	}{
		{gatewayDNS, &net.DNSError{Err: "fixture", Name: "private-host"}},
		{gatewayTLS, x509.UnknownAuthorityError{}},
		{gatewayProxy, &net.OpError{Op: "proxyconnect", Net: "tcp", Err: errors.New("private-proxy")}},
		{gatewayTimeout, context.DeadlineExceeded},
		{gatewayConnection, io.EOF},
	} {
		t.Run(string(tc.kind), func(t *testing.T) {
			got := gatewayFailure(tc.err, 0, false)
			if got.kind != tc.kind || strings.Contains(got.Error()+got.hint(), "private-") || !errors.Is(got, tc.err) {
				t.Fatalf("wrong or unsanitized diagnostic: %v", got)
			}
		})
	}
}

func TestGatewayMutationsNeverRetryOrReplay(t *testing.T) {
	for _, status := range []int{http.StatusServiceUnavailable, http.StatusTemporaryRedirect} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			var claims, puts, chats, redirects atomic.Int32
			gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/install/claim":
					claims.Add(1)
				case "/api/install/tier":
					puts.Add(1)
				case "/v1/responses":
					chats.Add(1)
				case "/again":
					redirects.Add(1)
				case "/api/install/catalog":
					_, _ = io.WriteString(w, `{"success":true,"data":{"enabled":true,"models":[{"id":"test-model"}]}}`)
					return
				default:
					t.Errorf("unexpected endpoint: %s", r.URL.Path)
				}
				if status == http.StatusTemporaryRedirect {
					w.Header().Set("Location", "/again")
				}
				w.WriteHeader(status)
			}))
			defer gw.Close()
			app, _ := testDesktopApp(t, gw)
			app.env.Configured = func(string, string) (string, bool) { return fakeKey, true }
			if _, err := app.claim("test-ticket", webTicket); err == nil {
				t.Fatal("claim succeeded")
			}
			if _, err := app.requestDesktopTier(fakeKey, "stable"); err == nil {
				t.Fatal("tier mutation succeeded")
			}
			if _, _, err := app.testChat("codex"); err == nil {
				t.Fatal("inference succeeded")
			}
			if claims.Load() != 1 || puts.Load() != 1 || chats.Load() != 1 || redirects.Load() != 0 {
				t.Fatalf("mutation replayed: claims=%d puts=%d chats=%d redirects=%d", claims.Load(), puts.Load(), chats.Load(), redirects.Load())
			}
		})
	}
}

func TestGatewayGETHonorsCompiledOriginRedirectPolicy(t *testing.T) {
	var foreignRequests atomic.Int32
	foreign := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { foreignRequests.Add(1) }))
	defer foreign.Close()
	local := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/allowed":
			http.Redirect(w, r, "/ok", http.StatusFound)
		case "/ok":
			_, _ = io.WriteString(w, "{}")
		default:
			http.Redirect(w, r, foreign.URL, http.StatusFound)
		}
	}))
	defer local.Close()
	old := TestOrigin
	t.Cleanup(func() { TestOrigin = old })
	TestOrigin = local.URL
	env, err := DesktopEnv()
	if err != nil {
		t.Fatal(err)
	}
	app := NewDesktop(env, "test")
	if _, err := app.gatewayGet(context.Background(), "/allowed", fakeKey, 128); err != nil {
		t.Fatalf("same-origin redirect: %v", err)
	}
	if _, err := app.gatewayGet(context.Background(), "/foreign", fakeKey, 128); err == nil || foreignRequests.Load() != 0 {
		t.Fatalf("escaped compiled TestOrigin: err=%v foreign requests=%d", err, foreignRequests.Load())
	}
}

func TestGatewayGetRecoversFromAttemptTimeout(t *testing.T) {
	var calls int
	app := NewDesktop(Env{Origin: ProductionOrigin, HTTP: &http.Client{
		Transport: gatewayTestTransport(func(r *http.Request) (*http.Response, error) {
			calls++
			if r.Method != http.MethodGet || r.URL.Path != "/v1/models" {
				t.Fatal("retried a non-probe request")
			}
			if calls == 1 {
				<-r.Context().Done()
				return nil, r.Context().Err()
			}
			// The retry also takes longer than the old two-second deadline.
			select {
			case <-time.After(2500 * time.Millisecond):
			case <-r.Context().Done():
				return nil, r.Context().Err()
			}
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"data":[{"id":"gpt-test"}]}`))}, nil
		}),
	}}, "test")
	synctest.Test(t, func(t *testing.T) {
		if err := app.check(fakeKey); err != nil || calls != 2 {
			t.Fatalf("attempts=%d, err=%v", calls, err)
		}
	})
}

func TestGatewayChecksTrackOnlyLatestSafeEndpointResults(t *testing.T) {
	gw := httptest.NewServer(http.NotFoundHandler())
	defer gw.Close()
	app, _ := testDesktopApp(t, gw)
	now := time.Now().UTC().Add(-7 * time.Second)
	app.recordGatewayHealth("/v1/responses", now, gatewayResult{}, &gatewayError{kind: gatewayStatus, status: 503, cause: errors.New("PRIVATE")}, 1)
	app.recordGatewayHealth("/api/install/catalog?secret=PRIVATE", now, gatewayResult{status: 401}, nil, 1)
	app.recordGatewayHealth("/private", now, gatewayResult{status: 500}, nil, 1)
	app.recordGatewayHealth("/v1/responses", now.Add(-time.Second), gatewayResult{status: 200}, nil, 1)
	samples := app.DesktopState().GatewayChecks
	if len(samples) != 1 || samples[0].Endpoint != "/v1/responses" || samples[0].Outcome != "HTTP 503" || samples[0].Attempts != 1 || samples[0].ElapsedMS < 7000 {
		t.Fatalf("wrong latest request: %+v", samples)
	}
	if _, err := time.Parse(time.RFC3339, samples[0].At); err != nil {
		t.Fatal(err)
	}
	app.recordGatewayHealth("/v1/responses", time.Now(), gatewayResult{status: 200}, nil, 1)
	if next := app.DesktopState().GatewayChecks; len(next) != 1 || next[0].Outcome != "HTTP 200" || samples[0].Outcome != "HTTP 503" {
		t.Fatalf("stale service failure after recovery or mutated old snapshot: %+v", next)
	}
}
