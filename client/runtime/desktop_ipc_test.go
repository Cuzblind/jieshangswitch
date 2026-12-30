package clientruntime

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type runtimePipe struct {
	input   *io.PipeWriter
	replies chan desktopReply
	done    chan struct{}
}

func startRuntimePipe(t *testing.T, app *App) runtimePipe {
	t.Helper()
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	p := runtimePipe{input: inW, replies: make(chan desktopReply, 32), done: make(chan struct{})}
	stopReading := make(chan struct{})
	served := make(chan error, 1)
	readErr := make(chan error, 1)
	go func() {
		served <- app.ServeDesktop(inR, outW)
		_ = outW.Close()
		close(p.done)
	}()
	go func() {
		defer close(p.replies)
		scanner := bufio.NewScanner(outR)
		scanner.Buffer(make([]byte, 4096), 512<<10)
		for scanner.Scan() {
			var reply desktopReply
			if err := json.Unmarshal(scanner.Bytes(), &reply); err != nil {
				readErr <- err
				return
			}
			select {
			case p.replies <- reply:
			case <-stopReading:
				return
			}
		}
		readErr <- scanner.Err()
	}()
	t.Cleanup(func() {
		_ = inW.Close()
		close(stopReading)
		_ = outR.Close()
		waitDesktopRead(t, p.done)
		if err := <-served; err != nil {
			t.Errorf("ServeDesktop: %v", err)
		}
		select {
		case err := <-readErr:
			if err != nil && err != io.ErrClosedPipe {
				t.Errorf("reading desktop stdout: %v", err)
			}
		default:
		}
	})
	return p
}

func (p runtimePipe) send(t *testing.T, line string) {
	t.Helper()
	sent := make(chan error, 1)
	go func() { _, err := io.WriteString(p.input, line+"\n"); sent <- err }()
	select {
	case err := <-sent:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("desktop stopped reading input")
	}
}

func (p runtimePipe) receive(t *testing.T, id string) desktopReply {
	t.Helper()
	timeout := time.After(3 * time.Second)
	for {
		select {
		case reply, ok := <-p.replies:
			if !ok {
				t.Fatal("desktop closed stdout")
			}
			if reply.ID == id {
				return reply
			}
		case <-timeout:
			t.Fatalf("no desktop reply for %q", id)
		}
	}
}

func TestDesktopRequestFramesDrainAndRecover(t *testing.T) {
	gw := httptest.NewServer((&fakeGW{models: 200}).handler())
	defer gw.Close()
	app, _ := testDesktopApp(t, gw)
	p := startRuntimePipe(t, app)
	prefix, suffix := `{"id":"large","action":"state","content":"`, `"}`
	payload := strings.Repeat("字", 32<<10)
	p.send(t, prefix+payload+suffix)
	if r := p.receive(t, "large"); r.Error != "" || r.State == nil {
		t.Fatalf("valid request of %d bytes: %+v", len(payload), r)
	}
	p.send(t, prefix+strings.Repeat("x", desktopRequestLimit-len(prefix)-len(suffix))+suffix)
	if r := p.receive(t, "large"); r.Error != "" || r.State == nil {
		t.Fatalf("request at exact limit: %+v", r)
	}
	p.send(t, `{"id":"oversized","action":"state","content":"`+strings.Repeat("x", 3*desktopRequestLimit)+suffix)
	if r := p.receive(t, "oversized"); r.Error != errDesktopRequestTooLarge.Error() || r.State != nil {
		t.Fatalf("oversized request: %+v", r)
	}
	p.send(t, `{"id":"recovered","action":"home"}`)
	if r := p.receive(t, "recovered"); r.Error != "" || r.State == nil || r.State.View.Screen != "home" {
		t.Fatalf("engine did not recover: %+v", r)
	}
}

func TestDesktopDecodeErrorsSettleTheOriginalRequest(t *testing.T) {
	gw := httptest.NewServer((&fakeGW{models: 200}).handler())
	defer gw.Close()
	app, _ := testDesktopApp(t, gw)
	p := startRuntimePipe(t, app)
	for _, tc := range []struct{ id, line string }{
		{"broken", `{"id":"broken","action":`},
		{"unknown", `{"action":"state","typo":true,"id":"unknown"}`},
		{"trailing", `{"id":"trailing","action":"state"}{}`},
		{"wrong-type", `{"id":"wrong-type","action":["state"]}`},
	} {
		p.send(t, tc.line)
		if reply := p.receive(t, tc.id); reply.Error != "请求格式无效" || reply.State != nil {
			t.Fatalf("wrong validation reply: %+v", reply)
		}
	}
	if id := desktopRequestID([]byte(`{"id":"` + strings.Repeat("x", 65) + `","action":`)); id != "" {
		t.Fatal("recovered an unbounded ID")
	}
	p.send(t, `{"id":"valid","action":"state"}`)
	if reply := p.receive(t, "valid"); reply.Error != "" || reply.State == nil {
		t.Fatalf("invalid request blocked the next reply: %+v", reply)
	}
}

func TestDesktopReplyFrameCompactsWithoutMutatingState(t *testing.T) {
	logs := make([]UsageLogRow, 5000)
	for i := range logs {
		logs[i] = UsageLogRow{ID: i + 1, Model: strings.Repeat("large log ", 25)}
	}
	state := DesktopState{
		View:   View{Screen: "home", Notice: "连接检查通过。"},
		Usage:  &UsageSnapshot{Logs: logs, Requests: len(logs)},
		Report: strings.Repeat("<诊断>", 70000),
	}
	frame, ok := desktopReplyFrame(desktopReply{ID: "compact", State: &state})
	var reply desktopReply
	if !ok || len(frame) > desktopReplyLimit || frame[len(frame)-1] != '\n' || json.Unmarshal(frame, &reply) != nil {
		t.Fatalf("invalid compact frame (%d bytes)", len(frame))
	}
	if reply.ID != "compact" || reply.State.View.Notice != state.View.Notice || reply.State.Usage.Requests != len(logs) ||
		len(reply.State.Usage.Logs) != 24 || !strings.Contains(reply.State.Report, "已截断") || len(state.Usage.Logs) != len(logs) {
		t.Fatal("compaction lost state or changed the original snapshot")
	}
	state.View.Line = strings.Repeat("x", 512<<10)
	frame, ok = desktopReplyFrame(desktopReply{ID: "unfit", State: &state})
	if ok || len(frame) >= desktopReplyLimit || json.Unmarshal(frame, &reply) != nil || reply.ID != "unfit" || reply.Error == "" {
		t.Fatal("an unfit required frame did not receive a bounded error")
	}
}

func TestDesktopReplyFramePreservesPromptLibraries(t *testing.T) {
	prompts := map[string][]Prompt{
		"claude": {{ID: "claude", Content: strings.Repeat("<", 27<<10)}},
		"codex":  {{ID: "codex", Content: strings.Repeat("字", 30<<10)}},
	}
	state := DesktopState{
		Prompts: prompts,
		Usage:   &UsageSnapshot{Requests: 3, Logs: []UsageLogRow{{Model: strings.Repeat("x", desktopReplyLimit)}}},
		Report:  strings.Repeat("字", desktopReplyLimit),
	}
	frame, ok := desktopReplyFrame(desktopReply{ID: "full-library", State: &state})
	var reply desktopReply
	if !ok || len(frame) > desktopReplyLimit || json.Unmarshal(frame, &reply) != nil ||
		reply.Error != "" || reply.State == nil || !reflect.DeepEqual(reply.State.Prompts, prompts) || reply.State.Usage.Requests != 3 {
		t.Fatalf("compaction lost the prompt library or usage totals: %d bytes, %q", len(frame), reply.Error)
	}
	state.Prompts["codex"][0].Content = strings.Repeat("字", desktopReplyLimit)
	frame, ok = desktopReplyFrame(desktopReply{ID: "cannot-fit", State: &state})
	reply = desktopReply{}
	if ok || len(frame) > desktopReplyLimit || json.Unmarshal(frame, &reply) != nil ||
		reply.State != nil || reply.ID != "cannot-fit" || reply.Error == "" {
		t.Fatal("oversized prompt library was reported as a successful state")
	}
}

func TestDesktopPublishesBackgroundWorkDirectoryChanges(t *testing.T) {
	gw := httptest.NewServer((&fakeGW{models: 200}).handler())
	defer gw.Close()
	app, home := testDesktopApp(t, gw)
	first, second := t.TempDir(), t.TempDir()
	if _, _, err := setWorkDir(first); err != nil {
		t.Fatal(err)
	}
	var output bytes.Buffer
	p := desktopPublisher{app: app, output: &output, ctx: context.Background()}
	p.emitState("initial", "", false)
	checkUpdate := func(active string, recent []string) {
		t.Helper()
		output.Reset()
		if err := saveWorkDirStore(filepath.Join(home, ".jieshangai", "workspace-dirs.json"), workDirStore{
			WorkDir: active, RecentDirs: recent,
		}); err != nil {
			t.Fatal(err)
		}
		// Expire the in-memory copy so a publisher poll schedules a real
		// background refresh from disk.
		workDirMu.Lock()
		old := *workDirCache.Load()
		old.expires = time.Time{}
		workDirCache.Store(&old)
		workDirMu.Unlock()
		p.emitState("", "", true)
		workDirMu.Lock()
		workDirMu.Unlock()
		p.emitState("", "", true)
		var reply desktopReply
		if err := json.Unmarshal(output.Bytes(), &reply); err != nil || reply.State == nil ||
			reply.State.WorkDir != active || !reflect.DeepEqual(reply.State.RecentDirs, recent) {
			t.Fatalf("background directory update did not reach IPC: %v", err)
		}
	}
	checkUpdate(first, []string{first, second})  // recent dirs only
	checkUpdate(second, []string{first, second}) // active directory only
}

func TestDesktopPublisherKeepsCaptureAndWireOrder(t *testing.T) {
	gw := httptest.NewServer((&fakeGW{models: 200}).handler())
	defer gw.Close()
	app, _ := testDesktopApp(t, gw)
	var output bytes.Buffer
	publisher := desktopPublisher{app: app, output: &output, ctx: context.Background()}
	captured, release := make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	app.env.InstallDiagnostics = func(string) string {
		if calls.Add(1) == 1 {
			close(captured)
			<-release
		}
		return ""
	}
	app.setView(View{Screen: "home", Notice: "older"})
	olderDone, newerDone := make(chan struct{}), make(chan struct{})
	go func() { publisher.emitState("", "", true); close(olderDone) }()
	waitDesktopRead(t, captured)
	app.setView(View{Screen: "home", Notice: "newer"})
	go func() { publisher.emitState("action", "", false); close(newerDone) }()
	select {
	case <-newerDone:
		close(release)
		t.Fatal("a newer frame passed the older capture")
	case <-time.After(40 * time.Millisecond):
	}
	close(release)
	waitDesktopRead(t, olderDone)
	waitDesktopRead(t, newerDone)
	scanner := bufio.NewScanner(&output)
	for _, want := range []string{"older", "newer"} {
		var r desktopReply
		if !scanner.Scan() || json.Unmarshal(scanner.Bytes(), &r) != nil || r.State.View.Notice != want {
			t.Fatalf("wire order: frame %+v, want %q", r, want)
		}
	}
}

func TestDesktopIdleSkipsFullSnapshotsAndPublishesProgress(t *testing.T) {
	gw := httptest.NewServer((&fakeGW{models: 200}).handler())
	defer gw.Close()
	app, _ := testDesktopApp(t, gw)
	var reportReads atomic.Int32
	app.env.InstallDiagnostics = func(string) string { reportReads.Add(1); return "" }
	p := startRuntimePipe(t, app)
	p.send(t, `{"id":"hydrated","action":"refresh"}`)
	_ = p.receive(t, "hydrated")
	before := reportReads.Load()
	select {
	case r := <-p.replies:
		t.Fatalf("idle sent a redundant progress frame: %+v", r)
	case <-time.After(650 * time.Millisecond):
	}
	if after := reportReads.Load(); after != before {
		t.Fatalf("idle kept building full state: %d diagnostic reads", after-before)
	}
	ctx, op, err := app.beginInstall("claude")
	if err != nil {
		t.Fatal(err)
	}
	defer app.finishInstall(op, "cli", context.Canceled)
	app.taskProgress(op, "install progress")
	r := p.receive(t, "")
	if len(r.State.InstallTasks) != 1 || r.State.InstallTasks[0].Line != "install progress" || ctx.Err() != nil {
		t.Fatalf("install progress was not emitted: %+v", r)
	}
}

func TestDesktopStartupDoesNotBlockMutationsAndCancelsHTTPOnEOF(t *testing.T) {
	started, cancelled := make(chan struct{}), make(chan struct{})
	var release sync.Once
	stop := make(chan struct{})
	gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/status":
			close(started)
			select {
			case <-r.Context().Done():
				close(cancelled)
			case <-stop:
			}
		case "/api/install/tier":
			_, _ = io.WriteString(w, `{"success":true,"data":{"tier":"stable"}}`)
		case "/api/install/catalog":
			_, _ = io.WriteString(w, `{"success":true,"data":{"enabled":true,"tier":"stable","default_model":"gpt-test","models":[{"id":"gpt-test"}]}}`)
		case "/api/install/balance":
			_, _ = io.WriteString(w, `{"success":true,"data":{"tier":"stable","balance_cny":"12"}}`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer func() { release.Do(func() { close(stop) }); gw.Close() }()
	app, _ := testDesktopApp(t, gw)
	if err := app.env.Write("codex", gw.URL, fakeKey); err != nil {
		t.Fatal(err)
	}
	probing := make(chan struct{})
	app.env.InspectToolsContext = func(ctx context.Context) {
		close(probing)
		<-ctx.Done()
	}
	p := startRuntimePipe(t, app)
	waitDesktopRead(t, started)
	waitDesktopRead(t, probing)
	for _, action := range []string{"home", "switch-tier", "select-model", "prompts-list", "mcp-list", "cancel-install"} {
		data, _ := json.Marshal(DesktopRequest{ID: action, Action: action, Agent: "codex", Tier: "stable", Model: "gpt-test"})
		p.send(t, string(data))
		if r := p.receive(t, action); r.Error != "" || r.State == nil {
			t.Fatalf("%s while startup HTTP is stalled: %+v", action, r)
		}
	}
	_ = p.input.Close()
	waitDesktopRead(t, p.done)
	waitDesktopRead(t, cancelled)
}

func TestDesktopRefreshCoalescesRequests(t *testing.T) {
	gw := httptest.NewServer((&fakeGW{models: 200}).handler())
	defer gw.Close()
	app, _ := testDesktopApp(t, gw)
	startupStarted, startupCanceled := make(chan struct{}), make(chan struct{})
	manualStarted, release := make(chan struct{}), make(chan struct{})
	var inspect, invalidated atomic.Int32
	app.env.InspectToolsContext = func(ctx context.Context) {
		switch inspect.Add(1) {
		case 1:
			close(startupStarted)
			<-ctx.Done()
			close(startupCanceled)
		case 2:
			close(manualStarted)
			select {
			case <-release:
			case <-ctx.Done():
			}
		}
	}
	app.env.InvalidateTools = func(string) { invalidated.Add(1) }
	p := startRuntimePipe(t, app)
	waitDesktopRead(t, startupStarted)
	p.send(t, `{"id":"manual-1","action":"refresh"}`)
	waitDesktopRead(t, manualStarted)
	waitDesktopRead(t, startupCanceled)
	p.send(t, `{"id":"manual-2","action":"refresh"}`)
	p.send(t, `{"id":"barrier","action":"state"}`)
	_ = p.receive(t, "barrier")
	close(release)
	_ = p.receive(t, "manual-1")
	_ = p.receive(t, "manual-2")
	if inspect.Load() != 2 || invalidated.Load() != 2 {
		t.Fatalf("duplicate refresh: inspections=%d invalidations=%d", inspect.Load(), invalidated.Load())
	}
}

func TestLargeMCPDoesNotHideExtensionsOrUsage(t *testing.T) {
	var rows []MCPServer
	for _, name := range []string{"one", "two", "three", "four"} {
		args := make([]string, 64)
		for i := range args {
			args[i] = strings.Repeat("x", 2048)
		}
		rows = append(rows, MCPServer{ID: name, Name: name, Type: "stdio", Command: "node", Args: args, Enabled: true})
	}
	state := DesktopState{MCP: map[string][]MCPServer{"codex": rows}, Skills: map[string][]Skill{"claude": {{Dir: "one"}}}, Usage: &UsageSnapshot{Requests: 9}}
	frame, ok := desktopReplyFrame(desktopReply{ID: "large", State: &state})
	var reply desktopReply
	if !ok || len(frame) > desktopReplyLimit || json.Unmarshal(frame, &reply) != nil || reply.State == nil || len(reply.State.MCP["codex"]) != 4 || len(reply.State.Skills["claude"]) != 1 || reply.State.Usage == nil || reply.State.Usage.Requests != 9 {
		t.Fatal("large MCP list hid a panel or usage totals")
	}
	if len(rows[0].Args) != 64 || !bytes.Contains(frame, []byte("\"summaryOnly\":true")) || !reply.State.MCP["codex"][0].Enabled {
		t.Fatal("summary lost status, omitted the warning or mutated original arguments")
	}
}

func TestDesktopMCPDetailDoesNotReplaceSnapshotOrExposeCredentials(t *testing.T) {
	gw := httptest.NewServer((&fakeGW{models: 200}).handler())
	defer gw.Close()
	a, _ := testDesktopApp(t, gw)
	p := startRuntimePipe(t, a)
	defer cacheMCP("codex", nil)
	args := make([]string, 64)
	for i := range args {
		args[i] = strings.Repeat("<", 2048)
	}
	list, err := SaveMCP("codex", MCPServer{Name: "big", Type: "stdio", Command: "node", Args: args, Env: map[string]string{"PRIVATE": "only-on-disk"}})
	if err != nil {
		t.Fatal(err)
	}
	id := list[0].ID
	p.send(t, `{"id":"list","action":"mcp-list","agent":"codex"}`)
	reply := p.receive(t, "list")
	if reply.Error != "" || reply.State == nil || len(reply.State.MCP["codex"]) != 1 || !reply.State.MCP["codex"][0].SummaryOnly {
		t.Fatal("missing summary")
	}
	p.send(t, `{"id":"detail","action":"mcp-list","agent":"codex","promptId":"`+id+`"}`)
	reply = p.receive(t, "detail")
	if reply.Error != "" || reply.State != nil || reply.MCPDetail == nil || reply.MCPDetail.ID != id || reply.MCPDetail.SummaryOnly || !reflect.DeepEqual(reply.MCPDetail.Args, args) || !reflect.DeepEqual(reply.MCPDetail.Env, map[string]string{"PRIVATE": ""}) {
		t.Fatal("expected full arguments with only masked environment keys")
	}
	for _, agent := range []string{"claude", "../codex"} {
		p.send(t, `{"id":"other","action":"mcp-list","agent":"`+agent+`","promptId":"`+id+`"}`)
		if other := p.receive(t, "other"); other.Error == "" || other.MCPDetail != nil {
			t.Fatal("read across agents")
		}
	}
	p.send(t, `{"id":"state","action":"state"}`)
	reply = p.receive(t, "state")
	if reply.State == nil || len(reply.State.MCP["codex"]) != 1 || !reply.State.MCP["codex"][0].SummaryOnly {
		t.Fatal("detail replaced the shared snapshot")
	}
}

func TestDesktopOversizeExtensionHasExplicitStatus(t *testing.T) {
	state := DesktopState{MCP: map[string][]MCPServer{"claude": {{Name: "keep"}}}, Skills: map[string][]Skill{"codex": {{Dir: strings.Repeat("s", desktopReplyLimit)}}}}
	frame, ok := desktopReplyFrame(desktopReply{ID: "oversize", State: &state})
	var reply desktopReply
	if !ok || json.Unmarshal(frame, &reply) != nil || reply.State == nil || !reply.State.SkillsUnavailable || reply.State.MCPUnavailable || len(reply.State.MCP["claude"]) != 1 {
		t.Fatal("omitted panel appears empty or hid another panel")
	}
}
