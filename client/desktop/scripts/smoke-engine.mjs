import assert from "node:assert/strict";
import { execFileSync, spawn } from "node:child_process";
import { createServer } from "node:http";
import { chmodSync, copyFileSync, existsSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { dirname, join, resolve } from "node:path";
import { createInterface } from "node:readline";
import { setTimeout as delay } from "node:timers/promises";
import { fileURLToPath } from "node:url";

const desktopRoot = resolve(dirname(fileURLToPath(import.meta.url)), "..");
const runtimeDir = resolve(desktopRoot, "../runtime");
const isWin = process.platform === "win32";
const isMac = process.platform === "darwin";
const agents = ["claude", "codex"];
const fixtureVersion = "917.864.531";
const models = {
  native: "claude-sonnet-4-5",
  cn: "deepseek-r1",
  codex: "gpt-5",
  codexAlternative: "gpt-5-mini",
};
const sandbox = mkdtempSync(join(tmpdir(), "jieshangai-engine-smoke-"));
const windowsProbe = join(sandbox, "bin", "powershell.exe");
const blockedRequests = [];
const goEnv = {
  ...process.env, CGO_ENABLED: "0", GOENV: "off", GOFLAGS: "", GOOS: "", GOARCH: "",
  GOPROXY: "off", GOSUMDB: "off", GOTOOLCHAIN: "local", GOWORK: "off",
};

const TIERS = [
  { name: "economy", label: "省钱" },
  { name: "balanced", label: "均衡", recommended: true },
  { name: "stable", label: "稳定" },
];

const state = {
  tiersByKey: {
    "sk-smoke-claude": "balanced",
    "sk-smoke-codex": "balanced",
  },
  claims: 0,
  checks: 0,
  checkedKeys: [],
  chatCalls: { claude: 0, codex: 0 },
  tierSwitches: 0,
  dropTierReply: false,
  failNextCatalog: false,
  catalogOffline: false,
  offlineCatalogKeys: new Set(),
};

function readBody(req) {
  return new Promise((resolveBody, reject) => {
    const chunks = [];
    req.on("data", (c) => chunks.push(c));
    req.on("end", () => {
      const raw = Buffer.concat(chunks).toString("utf8");
      try {
        resolveBody(raw ? JSON.parse(raw) : {});
      } catch {
        resolveBody({});
      }
    });
    req.on("error", reject);
  });
}

function sendJson(res, status, body) {
  res.writeHead(status, { "Content-Type": "application/json" });
  res.end(JSON.stringify(body));
}

const server = createServer(async (req, res) => {
  if (!req.url?.startsWith("/")) {
    blockedRequests.push(req.url);
    return sendJson(res, 403, { error: "external traffic blocked in smoke test" });
  }
  const url = new URL(req.url, "http://127.0.0.1");
  const auth = (req.headers.authorization || "").replace(/^Bearer\s+/i, "").trim();

  if (req.method === "GET" && url.pathname === "/api/status") {
    return sendJson(res, 200, { success: true, data: {} });
  }
  if (url.pathname === "/client-dist/gui-mirrors.json") {
    blockedRequests.push(url.pathname);
    return sendJson(res, 403, { error: "GUI installation is outside the smoke fixture" });
  }
  if (req.method === "POST" && url.pathname === "/api/install/claim") {
    const body = await readBody(req);
    state.claims++;
    const isCodex = String(body.token || "").includes("codex");
    const secret = isCodex ? "sk-smoke-codex" : "sk-smoke-claude";
    const agent = isCodex ? "codex" : "claude";
    return sendJson(res, 200, {
      success: true,
      data: { key: secret, client_auth: "smoke-client-auth-token", agent },
    });
  }
  if (req.method === "POST" && url.pathname === "/api/install/progress") {
    return sendJson(res, 200, { success: true });
  }
  if (req.method === "GET" && url.pathname === "/v1/models") {
    if (!state.tiersByKey[auth]) {
      return sendJson(res, 401, { success: false, message: "unauthorized" });
    }
    state.checks++;
    state.checkedKeys.push(auth);
    return sendJson(res, 200, {
      object: "list",
      data: [
        { id: "claude-sonnet-4-5" },
        { id: "gpt-5" },
        { id: "deepseek-r1" },
      ],
    });
  }
  if (req.method === "GET" && url.pathname === "/api/install/balance") {
    const tier = state.tiersByKey[auth];
    if (!tier) {
      return sendJson(res, 401, { success: false, message: "unauthorized" });
    }
    return sendJson(res, 200, {
      success: true,
      data: {
        balance_cny: "35.00",
        balance_low: false,
        tier,
        tiers: TIERS,
        account_label: "sm***@example.com",
        workspace: { kind: "personal", label: "个人工作区" },
        today_cost_cny: "1.20",
        today_requests: 3,
        today_tokens: 4500,
      },
    });
  }
  if (req.method === "GET" && url.pathname === "/api/install/usage") {
    if (!state.tiersByKey[auth]) {
      return sendJson(res, 401, { success: false, message: "unauthorized" });
    }
    const range = url.searchParams.get("range") || "24h";
    return sendJson(res, 200, {
      success: true,
      data: {
        range,
        cost_cny: "6.40",
        requests: 9,
        tokens: 28000,
        prompt_tokens: 20000,
        completion_tokens: 8000,
        heatmap: [{ date: "2026-11-22", requests: 3, tokens: 4500, cost_cny: "1.20" }],
        logs: [
          {
            id: 1,
            created_at: Math.floor(Date.now() / 1000) - 60,
            model: "claude-sonnet-4-5",
            prompt_tokens: 800,
            completion_tokens: 400,
            cost_cny: "0.40",
            use_time_ms: 950,
          },
        ],
      },
    });
  }
  if (req.method === "PUT" && url.pathname === "/api/install/tier") {
    if (!state.tiersByKey[auth]) {
      return sendJson(res, 401, { success: false, message: "unauthorized" });
    }
    const body = await readBody(req);
    const nextGroup = String(body.group || "").trim();
    if (!TIERS.some((t) => t.name === nextGroup)) {
      return sendJson(res, 400, { success: false, message: "invalid tier" });
    }
    state.tiersByKey[auth] = nextGroup;
    state.tierSwitches++;
    if (state.dropTierReply) {
      state.dropTierReply = false;
      return res.destroy();
    }
    return sendJson(res, 200, {
      success: true,
      data: { tier: nextGroup, tiers: TIERS },
    });
  }
  if (req.method === "POST" && url.pathname === "/v1/messages") {
    state.chatCalls.claude++;
    const body = await readBody(req);
    if (auth !== "sk-smoke-claude" || req.headers["x-api-key"] !== auth ||
        body.model !== models.native || body.max_tokens !== 8 || body.messages?.length !== 1 ||
        body.messages[0].role !== "user" || body.messages[0].content !== "Reply OK") {
      return sendJson(res, 400, { error: "wrong Claude credential, model or payload" });
    }
    return sendJson(res, 200, {
      id: "msg_smoke",
      model: "claude-sonnet-4-5",
      content: [{ type: "text", text: "OK" }],
    });
  }
  if (req.method === "POST" && url.pathname === "/v1/responses") {
    state.chatCalls.codex++;
    const body = await readBody(req);
    if (auth !== "sk-smoke-codex" || body.model !== models.codex ||
        body.max_output_tokens !== 16 || body.input !== "Reply OK") {
      return sendJson(res, 400, { error: "wrong Codex credential, model or payload" });
    }
    return sendJson(res, 200, {
      id: "resp_smoke",
      model: "gpt-5",
      output_text: "OK",
    });
  }
  if (req.method === "GET" && url.pathname === "/api/install/catalog") {
    if (state.catalogOffline) {
      state.offlineCatalogKeys.add(auth);
      return sendJson(res, 503, { success: false });
    }
    if (state.failNextCatalog) {
      state.failNextCatalog = false;
      return sendJson(res, 503, { success: false });
    }
    const tier = state.tiersByKey[auth];
    if (!tier) {
      return sendJson(res, 401, { success: false, message: "unauthorized" });
    }
    const isCodex = auth === "sk-smoke-codex";
    const cnModel = { id: models.cn, display_name: "DeepSeek R1", vendor: "DeepSeek", is_cn_alternative: true };
    return sendJson(res, 200, {
      success: true,
      data: {
        enabled: true,
        version: 1,
        agent: isCodex ? "codex" : "claude_code",
        tier,
        default_model: isCodex ? models.codex : models.native,
        cn_alternatives: isCodex ? [] : [cnModel],
        models: isCodex ? [
          { id: models.codex, display_name: "GPT-5", vendor: "OpenAI" },
          { id: models.codexAlternative, display_name: "GPT-5 Mini", vendor: "OpenAI" },
        ] : [
          { id: models.native, display_name: "Claude Sonnet 4.5", vendor: "Anthropic" },
          { id: "claude-opus-4-5", display_name: "Claude Opus 4.5", vendor: "Anthropic" },
          cnModel,
        ],
      },
    });
  }
  return sendJson(res, 404, { success: false, message: `not found: ${url.pathname}` });
});

server.on("connect", (req, socket) => {
  blockedRequests.push(req.url);
  socket.end("HTTP/1.1 403 Forbidden\r\nConnection: close\r\n\r\n");
});

function fixture(file, content) {
  mkdirSync(dirname(file), { recursive: true });
  writeFileSync(file, content);
}

function executable(file, content) {
  fixture(file, content);
  chmodSync(file, 0o755);
}

function windowsStubs(binDir, childEnv) {
  const realRoot = process.env.SystemRoot ?? process.env.SYSTEMROOT;
  assert.ok(realRoot, "Windows smoke needs SystemRoot for the bundled configuration scripts");
  const stubSource = join(sandbox, "windows-stub.go");
  // Forward only the bundled connection/restore file invocations to the real
  // PowerShell. Appx and workspace probes see synthetic facts and installation
  // commands are refused. Using an EXE also keeps Go's Windows PATH lookup local.
  fixture(stubSource, `package main
import ("encoding/json"; "errors"; "fmt"; "net"; "os"; "os/exec"; "path/filepath"; "strings"; "syscall"; "time")
func main() {
  switch strings.ToLower(filepath.Base(os.Args[0])) {
  case "claude.exe", "codex.exe":
    fmt.Println("${fixtureVersion}")
    return
  case "tasklist.exe":
    return
  }
  args := os.Args[1:]
  switch {
  case len(args) == 2 && args[0] == "smoke-loopback":
    conn, err := net.DialTimeout("tcp4", net.JoinHostPort("127.0.0.1", args[1]), 5*time.Second)
    if err != nil {
      var errno syscall.Errno
      errors.As(err, &errno)
      fmt.Fprintf(os.Stderr, "[smoke] Windows sandbox loopback failed: %T errno=%d\\n", err, errno)
      os.Exit(1)
    }
    conn.Close()
    fmt.Println("[smoke] Windows sandbox TCP loopback OK")
    return
  case len(args) == 4 && args[2] == "-Command" && strings.Contains(args[3], "Get-AppxPackage -Name"):
    path := filepath.Join(os.Getenv("RELAY_HOME"), "windows-fixture", "ClaudeSmoke.exe")
    if strings.Contains(args[3], "OpenAI.Codex") {
      path = filepath.Join(os.Getenv("RELAY_HOME"), "windows-fixture", "CodexSmoke.exe")
    }
    _ = json.NewEncoder(os.Stdout).Encode(map[string]string{"path": path, "version": "${fixtureVersion}"})
    return
  case len(args) == 4 && args[2] == "-Command" && strings.Contains(args[3], "Get-CimInstance Win32_OptionalFeature"):
    fmt.Println(\`{"Feature":1,"VMCompute":true,"HNS":true,"Hypervisor":true}\`)
    return
  case len(args) == 6 && args[4] == "-File" && filepath.Dir(args[5]) == os.Getenv("TEMP") &&
      strings.HasPrefix(filepath.Base(args[5]), "jieshangai-") &&
      (os.Getenv("RELAY_SKIP_CLI") == "1" || os.Getenv("RELAY_CONFIRM") == "1"):
    root := os.Getenv("SystemRoot")
    _ = os.Setenv("PATH", os.Getenv("PATH")+";"+filepath.Join(root,"System32"))
    command := exec.Command(filepath.Join(root, "System32", "WindowsPowerShell", "v1.0", "powershell.exe"), args...)
    command.Stdout, command.Stderr = os.Stdout, os.Stderr
    if err := command.Run(); err != nil {
      fmt.Fprintln(os.Stderr, err)
      os.Exit(1)
    }
    return
  }
  fmt.Fprintln(os.Stderr, "unexpected Windows command in smoke sandbox")
  os.Exit(1)
}
`);
  execFileSync("go", ["build", "-o", windowsProbe, stubSource], { env: goEnv, stdio: "inherit" });
  for (const name of [...agents, "tasklist"]) copyFileSync(windowsProbe, join(binDir, `${name}.exe`));
  // Winsock loads providers under SystemRoot even for loopback. Redirect only
  // the engine's PowerShell lookup, never the process-wide Windows directory.
  childEnv.SystemRoot = realRoot;
  childEnv.windir = realRoot;
  childEnv.PATHEXT = ".EXE";
  execFileSync(windowsProbe, ["smoke-loopback", String(server.address().port)],
    { cwd: sandbox, env: childEnv, stdio: "inherit" });
}

function sandboxEnvironment(origin) {
  const binDir = join(sandbox, "bin");
  const tempDir = join(sandbox, "tmp");
  mkdirSync(binDir);
  mkdirSync(tempDir);
  const env = {
    PATH: binDir,
    HOME: sandbox,
    RELAY_HOME: sandbox,
    USERPROFILE: sandbox,
    XDG_CONFIG_HOME: join(sandbox, ".config"),
    APPDATA: join(sandbox, "AppData", "Roaming"),
    LOCALAPPDATA: join(sandbox, "AppData", "Local"),
    TEMP: tempDir,
    TMP: tempDir,
    TMPDIR: tempDir,
    SHELL: "/bin/bash",
    HTTP_PROXY: origin,
    HTTPS_PROXY: origin,
    ALL_PROXY: origin,
    NO_PROXY: "127.0.0.1,localhost",
  };
  if (isWin) {
    windowsStubs(binDir, env);
  } else {
    for (const agent of agents) {
      executable(join(binDir, agent), `#!/bin/sh\necho ${fixtureVersion}\n`);
    }
    executable(join(binDir, "pgrep"), "#!/bin/sh\nexit 1\n");
  }
  if (isMac) {
    for (const [app, id] of [["Claude.app", "com.anthropic.claudefordesktop"], ["ChatGPT.app", "com.openai.codex"]]) {
      fixture(join(sandbox, "Applications", app, "Contents", "Info.plist"),
        `<?xml version="1.0" encoding="UTF-8"?><plist version="1.0"><dict><key>CFBundleIdentifier</key><string>${id}</string><key>CFBundleShortVersionString</key><string>${fixtureVersion}</string></dict></plist>`);
    }
  }
  return env;
}

function requestFrame(id, payload) {
  return JSON.stringify({ id, ...payload }) + "\n";
}

async function withCleanup(run, cleanup) {
  let failed = false;
  try {
    await run();
  } catch (error) {
    failed = true;
    throw error;
  } finally {
    try {
      await cleanup();
    } catch (error) {
      if (!failed) throw error;
      console.error("[smoke] Additional cleanup failure:", error);
    }
  }
}

function startEngine(engineBin, env) {
  // macOS probes /usr/bin/security by absolute path. Block the host keychain
  // lookup and permit only loopback connections at the process boundary.
  const profile = '(version 1) (allow default) (deny process-exec (literal "/usr/bin/security")) ' +
    '(deny network-outbound) (allow network-outbound (remote ip "localhost:*"))';
  const program = isMac ? "/usr/bin/sandbox-exec" : engineBin;
  const args = isMac ? ["-p", profile, engineBin] : [];
  const child = spawn(program, args, { cwd: sandbox, stdio: ["pipe", "pipe", "pipe"], env, detached: !isWin });
  const pending = new Map();
  let seq = 0;
  let lastView = "";
  let stderr = "";
  let failure;
  let closed = false;
  const lines = createInterface({ input: child.stdout });
  lines.on("line", line => {
    if (!line.trim()) return;
    let msg;
    try {
      msg = JSON.parse(line);
    } catch {
      fail(new Error(`invalid engine JSON line: ${line}`));
      return;
    }
    if (msg.state?.view) lastView = JSON.stringify(msg.state.view);
    const waiting = pending.get(msg.id);
    if (!waiting) return;
    if (msg.error) waiting.reject(new Error(msg.error));
    else waiting.resolve(msg.mcpDetail ?? msg.state);
  });
  child.stderr.on("data", chunk => { stderr += chunk.toString("utf8"); });
  function fail(error) {
    failure ??= error;
    for (const waiting of pending.values()) waiting.reject(failure);
  }
  child.on("error", fail);
  child.stdin.on("error", fail);
  const exitPromise = new Promise(resolveExit => {
    child.once("close", (code, signal) => {
      closed = true;
      fail(new Error(`engine closed (${code ?? signal}): ${stderr}`));
      resolveExit();
    });
  });

  const waitForClose = async ms => {
    await Promise.race([exitPromise, delay(ms, null, { ref: false })]);
    return closed;
  };
  const signalUnixGroup = signal => {
    if (!child.pid) return;
    try {
      process.kill(-child.pid, signal);
    } catch (error) {
      if (error.code !== "ESRCH") throw error;
    }
  };
  const killWindowsTree = () => {
    if (!child.pid) return;
    try {
      execFileSync(join(env.SystemRoot, "System32", "taskkill.exe"), ["/PID", String(child.pid), "/T", "/F"],
        { stdio: "ignore", timeout: 5000, windowsHide: true });
    } catch {
      child.kill("SIGKILL");
    }
  };

  const requestTimeoutMs = isWin ? 180_000 : 45_000;
  return {
    request(payload) {
      if (failure) return Promise.reject(failure);
      const id = `req-${++seq}`;
      return new Promise((resolveRequest, rejectRequest) => {
        function finish(callback, value) {
          clearTimeout(timer);
          pending.delete(id);
          callback(value);
        }
        const timer = setTimeout(() => {
          finish(rejectRequest, new Error(`timeout waiting for ${payload.action} after ${requestTimeoutMs}ms (lastView: ${lastView}, stderr: ${stderr})`));
        }, requestTimeoutMs);
        pending.set(id, {
          resolve: value => finish(resolveRequest, value),
          reject: error => finish(rejectRequest, error),
        });
        child.stdin.write(requestFrame(id, payload));
      });
    },
    async stop() {
      child.stdin.end();
      if (!await waitForClose(3000)) {
        if (isWin) {
          killWindowsTree();
        } else {
          signalUnixGroup("SIGTERM");
          await waitForClose(1000);
        }
      }
      // Reap any Unix descendants even if the engine itself closed its pipes.
      if (!isWin) signalUnixGroup("SIGKILL");
      if (!await waitForClose(5000)) {
        child.stdin.destroy();
        child.stdout.destroy();
        child.stderr.destroy();
        child.unref();
        throw new Error(`engine process tree did not close after termination (PID ${child.pid})`);
      }
    },
  };
}

function assertInstallIsolation(desktop) {
  assert.equal(desktop.installTasks?.length ?? 0, 0, "smoke must never start an installer");
  for (const agent of agents) {
    const tool = desktop.tools?.find(entry => entry.agent === agent);
    assert.equal(tool?.cliVersion, fixtureVersion, `${agent} must resolve to the sandbox CLI`);
    if (isWin || isMac) {
      assert.equal(tool.guiInspected, true, `${agent} GUI sandbox fixture was not inspected`);
      assert.equal(tool.guiInstalled, true, `${agent} GUI sandbox fixture was not detected`);
      assert.equal(tool.guiVersion, fixtureVersion, `${agent} must resolve to the sandbox GUI`);
    }
  }
}

const readText = path => readFileSync(path, "utf8");
const readJSON = path => JSON.parse(readText(path));
const claudeSettingsPath = join(sandbox, ".claude", "settings.json");
const codexConfigPath = join(sandbox, ".codex", "config.toml");
const claudeJSONPath = join(sandbox, ".claude.json");
const codexCatalogPath = join(sandbox, ".jieshangai", "codex-catalog.json");
const origClaude = '{\n  "theme": "dark",\n  "env": {\n    "USER_CUSTOM": "keep"\n  }\n}\n';
const origCodex = '[profiles.work]\napproval_policy = "on-request"\n';

async function main() {
  await new Promise((resolveListen, rejectListen) => {
    server.once("error", rejectListen);
    server.listen(0, "127.0.0.1", resolveListen);
  });
  const { port } = server.address();
  const origin = `http://127.0.0.1:${port}`;
  console.log(`[smoke] mock gateway listening on ${origin}`);
  const engineBin = join(sandbox, isWin ? "jieshangai-engine.exe" : "jieshangai-engine");
  let ldflags = `-X=main.version=0.2.0-smoke -X=jieshangai/client/runtime.TestOrigin=${origin}`;
  if (isWin) ldflags += ` "-X=jieshangai/client/runtime.testPowerShell=${windowsProbe}"`;
  execFileSync("go", ["build", "-buildvcs=false", "-ldflags", ldflags, "-o", engineBin, "./cmd/jieshangai-engine"],
    { cwd: runtimeDir, stdio: "inherit", env: goEnv });
  console.log(`[smoke] built isolated engine binary: ${engineBin}`);

  fixture(claudeSettingsPath, origClaude);
  fixture(codexConfigPath, origCodex);
  const env = sandboxEnvironment(origin);
  let engine = startEngine(engineBin, env);
  const request = payload => engine.request(payload);
  const call = (action, agent, fields = {}) => request({ action, agent, ...fields });
  let ticketNumber = 0;
  async function connect(agent) {
    const { claims, checks } = state;
    const desktop = await call("connect-ticket", agent, { ticket: `smoke_${agent}_ticket_${++ticketNumber}` });
    assertInstallIsolation(desktop);
    const status = desktop.statuses.find(item => item.agent === agent);
    assert.equal(status?.state, "ok", `expected ${agent} connected, screen=${desktop.view?.screen} kind=${desktop.view?.kind} ` +
      `claims=${state.claims - claims} modelChecks=${state.checks - checks} blockedRequests=${blockedRequests.length}`);
    return desktop;
  }

  async function restore() {
    const confirm = await request({ action: "restore" });
    assert.equal(confirm.view?.screen, "confirm");
    assert.equal(confirm.view?.action, "restore-confirm");
    const restored = await request({ action: "restore-confirm", confirm: true });
    assert.match(restored.view?.notice ?? "", /恢复/);
    assert.deepEqual(readFileSync(claudeSettingsPath), Buffer.from(origClaude), "Claude settings must restore byte-identically");
    assert.deepEqual(readFileSync(codexConfigPath), Buffer.from(origCodex), "Codex config must restore byte-identically");
    assert.equal(existsSync(codexCatalogPath), false, "restore must remove the generated Codex catalog");
    assert.equal(existsSync(join(sandbox, ".jieshangai", "codex.env")), false, "restore must remove the Codex key file");
    for (const agent of agents) {
      assert.equal(restored.statuses.find(entry => entry.agent === agent)?.configured ?? false, false);
    }
    return restored;
  }

  await withCleanup(async () => {
    // Refresh runs and awaits tool inspection (home no longer blocks on startup hydration).
    // Fail before any connection if a native platform did not detect the sandbox fixtures.
    assertInstallIsolation(await request({ action: "refresh" }));
    const stClaude = await connect("claude");
    const claudeStatus = stClaude.statuses.find((s) => s.agent === "claude");
    assert.equal(claudeStatus?.state, "ok", `expected claude ok, got ${JSON.stringify(claudeStatus)}`);
    assert.equal(claudeStatus?.tier, "balanced");
    assert.equal(claudeStatus?.tiers?.length, 3);
    assert.equal(stClaude.balance?.text, "余额 ¥35.00");
    assert.equal(stClaude.accountLabel, "sm***@example.com");
    assert.equal(stClaude.workspace?.label, "个人工作区");
    assert.equal(stClaude.today?.requests, 3);

    const writtenClaude = JSON.parse(readFileSync(claudeSettingsPath, "utf8"));
    assert.equal(writtenClaude.theme, "dark", "must preserve user theme");
    assert.equal(writtenClaude.env.USER_CUSTOM, "keep", "must preserve user custom env");
    assert.equal(writtenClaude.env.ANTHROPIC_BASE_URL, origin);
    assert.equal(writtenClaude.env.ANTHROPIC_AUTH_TOKEN, "sk-smoke-claude");
    const claudeJson = JSON.parse(readFileSync(join(sandbox, ".claude.json"), "utf8"));
    assert.equal(claudeJson.hasCompletedOnboarding, true, "must mark Claude onboarding complete");
    console.log("[smoke] PASS 1/14: Claude Code connected, onboarding bypassed, balance & 3 tiers loaded");

    const stCodex = await connect("codex");
    const codexStatus = stCodex.statuses.find((s) => s.agent === "codex");
    assert.equal(codexStatus?.state, "ok", `expected codex ok, got ${JSON.stringify(codexStatus)}`);
    assert.equal(codexStatus?.tier, "balanced");
    const writtenCodex = readFileSync(codexConfigPath, "utf8");
    assert.ok(writtenCodex.includes("[profiles.work]"), "must preserve existing Codex profiles");
    assert.ok(writtenCodex.includes(`${origin}/v1`), "must write gateway base_url");
    assert.ok(writtenCodex.includes("model_catalog_json"), "must sync Codex catalog on connect");
    console.log("[smoke] PASS 2/14: Codex connected, catalog synced & existing [profiles.work] preserved");

    // Switch Claude tier inline -> economy; Codex must remain balanced
    const stSwitched = await request({ action: "switch-tier", agent: "claude", tier: "economy" });
    assert.equal(stSwitched.statuses.find((s) => s.agent === "claude")?.tier, "economy");
    assert.equal(stSwitched.statuses.find((s) => s.agent === "codex")?.tier, "balanced");
    assert.ok(stSwitched.view?.notice?.includes("省钱"), `expected switch notice, got ${stSwitched.view?.notice}`);
    assert.equal(state.tierSwitches, 1);
    state.dropTierReply = true;
    const unknown = await request({ action: "switch-tier", agent: "claude", tier: "balanced" });
    assert.equal(unknown.view.switchStatus, "check-tier");
    state.failNextCatalog = true;
    const partial = await request({ action: "check-tier", agent: "claude" });
    assert.equal(partial.statuses.find((s) => s.agent === "claude")?.tier, "balanced");
    assert.equal(partial.view.switchStatus, "sync-catalog");
    const synced = await request({ action: "sync-catalog", agent: "claude" });
    assert.equal(synced.view.switchStatus, "done");
    assert.equal(synced.catalogs.claude.tier, "balanced");
    assert.equal(state.tierSwitches, 2, "neither recovery action may repeat the tier PUT");
    console.log("[smoke] PASS 3/14: Tier change and lost reply recovered without repeating PUT");

    // Strict /v1/models check + real test-chat message probe
    const beforeChecks = state.checks;
    const stCheck = await request({ action: "check", agent: "claude" });
    assert.match(stCheck.view?.notice ?? "", /^模型目录连接检查通过/);
    assert.equal(state.checks, beforeChecks + 1);
    assert.equal(state.checkedKeys.at(-1), "sk-smoke-claude");
    const checked = await call("check", "codex");
    assert.equal(state.checks, beforeChecks + 2);
    assert.equal(state.checkedKeys.at(-1), "sk-smoke-codex");
    const approval = (snapshot, agent) => {
      const testProof = snapshot.statuses.find(s => s.agent === agent)?.testProof;
      assert.ok(testProof && !testProof.includes("sk-smoke"), "missing or unsafe approval");
      return { confirm: true, approval: testProof };
    };
    const claudeApproval = approval(checked, "claude");
    await assert.rejects(call("test-chat", "codex", claudeApproval), /未发送/);
    await assert.rejects(call("test-chat", "claude"), /未发送/);
    assert.deepEqual(state.chatCalls, { claude: 0, codex: 0 });
    const stChat = await call("test-chat", "claude", claudeApproval);
    assert.ok(stChat.view?.notice?.startsWith("命令行模型对话已通"), `expected Claude chat probe pass notice, got ${stChat.view?.notice}`);
    await assert.rejects(call("test-chat", "claude", claudeApproval), /未发送/);
    assert.deepEqual(state.chatCalls, { claude: 1, codex: 0 });
    const codexChat = await call("test-chat", "codex", approval(stChat, "codex"));
    assert.match(codexChat.view?.notice ?? "", /对话已通/);
    assert.deepEqual(state.chatCalls, { claude: 1, codex: 1 });
    for (const path of ["/v1/messages", "/v1/responses"]) {
      const check = codexChat.gatewayChecks?.find(sample => sample.endpoint === path);
      assert.equal(check?.outcome, "HTTP 200");
      assert.equal(check.attempts, 1);
    }
    assert.doesNotMatch(JSON.stringify(codexChat.gatewayChecks), /sk-smoke|smoke-client-auth|127\.0\.0\.1/);
    const stUsage = await request({ action: "usage-load", range: "7d" });
    assert.equal(stUsage.usage?.range, "7d");
    assert.equal(stUsage.usage?.requests, 9);
    assert.equal(stUsage.usage?.logs?.length, 1);
    const stCatalog = await request({ action: "catalog-load", agent: "claude" });
    assert.equal(stCatalog.catalogs?.claude?.models?.length, 3);
    console.log("[smoke] PASS 4/14: /v1/models check, real test-chat probe, usage-load & catalog-load passed");

    await restore();
    assert.equal(existsSync(claudeJSONPath), false, "connection-only restore must remove the onboarding file");
    console.log("[smoke] PASS 5/14: Full restore reverted both assistants and onboarding state");

    for (const agent of agents) await connect(agent);
    const native = await call("select-model", "claude", { mode: "native" });
    assert.equal(native.catalogs.claude.claude_mode, "native");
    assert.equal(native.catalogs.claude.active_model, models.native);
    assert.equal(readJSON(claudeSettingsPath).env.ANTHROPIC_MODEL, models.native);
    const cn = await call("select-model", "claude", { mode: "cn", model: models.cn });
    assert.equal(cn.catalogs.claude.claude_mode, "cn");
    assert.equal(cn.catalogs.claude.active_model, models.cn);
    for (const key of ["ANTHROPIC_MODEL", "ANTHROPIC_DEFAULT_SONNET_MODEL", "ANTHROPIC_DEFAULT_OPUS_MODEL", "ANTHROPIC_DEFAULT_HAIKU_MODEL"]) {
      assert.equal(readJSON(claudeSettingsPath).env[key], models.cn, `${key} must use the selected CN model`);
    }
    const codex = await call("select-model", "codex", { model: models.codexAlternative });
    assert.equal(codex.catalogs.codex.active_model, models.codexAlternative);
    assert.match(readText(codexConfigPath), /^model = "gpt-5-mini"/m);
    const catalog = readJSON(codexCatalogPath);
    assert.ok(catalog.models.some(model => model.slug === models.codexAlternative));
    const catalogBytes = readFileSync(codexCatalogPath);
    await engine.stop();
    const { checks, claims } = state;
    await new Promise((done, fail) => {
      const script = join(desktopRoot, "scripts", "smoke-standalone.mjs");
      const child = spawn(process.execPath, [script, origin], { cwd: sandbox, env, stdio: "inherit", timeout: 15000 });
      child.once("error", fail);
      child.once("close", code => code === 0 ? done() : fail(new Error("standalone configuration check failed")));
    });
    assert.equal(state.checks, checks + 2);
    assert.equal(state.claims, claims);
    console.log("[smoke] PASS 6/14: Fresh process read both saved configurations and reached the mock gateway with the engine stopped");
    state.catalogOffline = true;
    engine = startEngine(engineBin, env);
    const startup = await request({ action: "state" });
    for (const agent of agents) {
      const cached = startup.catalogs?.[agent];
      assert.equal(startup.statuses.find(status => status.agent === agent)?.configured, true);
      assert.equal(cached?.enabled, true, `${agent} must hydrate its authorized catalog at startup`);
      assert.equal(cached.tier, "balanced");
      const expected = agent === "claude"
        ? [models.native, "claude-opus-4-5", models.cn]
        : [models.codex, models.codexAlternative];
      assert.deepEqual(cached.models.map(model => model.id).sort(), expected.sort());
    }
    const offline = await request({ action: "refresh" });
    assertInstallIsolation(offline);
    const catalogResult = status => status.gatewayChecks?.find(s => s.endpoint === "/api/install/catalog")?.outcome;
    assert.equal(catalogResult(offline), "HTTP 503");
    assert.deepEqual([...state.offlineCatalogKeys].sort(), ["sk-smoke-claude", "sk-smoke-codex"]);
    state.catalogOffline = false;
    console.log("[smoke] PASS 7/14: Startup hydrated both authorized model catalogs while the catalog API returned HTTP 503");

    const persistedClaude = await call("catalog-load", "claude");
    assert.equal(catalogResult(persistedClaude), "HTTP 200");
    assert.equal(persistedClaude.catalogs.claude.claude_mode, "cn");
    assert.equal(persistedClaude.catalogs.claude.active_model, models.cn);
    const persistedCodex = await call("catalog-load", "codex");
    assert.equal(persistedCodex.catalogs.codex.default_model, models.codex);
    assert.equal(persistedCodex.catalogs.codex.active_model, models.codexAlternative);
    assert.deepEqual(readFileSync(codexCatalogPath), catalogBytes);
    console.log("[smoke] PASS 8/14: Claude native/CN modes and Codex model persisted across engine restart");

    const mcpInputs = [
      { name: "smoke_stdio", type: "stdio", command: "smoke-mcp", args: ["--test"], cwd: sandbox, env: { MCP_TOKEN: "stdio-secret" } },
      { name: "smoke_http", type: "http", url: `${origin}/test-mcp`, headers: { Authorization: "http-secret" } },
      { name: "smoke_sse", type: "sse", url: `${origin}/test-sse`, headers: { Authorization: "sse-secret" } },
    ];
    const projectedMcp = (agent, { name }) => agent === "claude"
      ? readJSON(claudeJSONPath).mcpServers?.[name]
      : readText(codexConfigPath).includes(`[mcp_servers.${name}]`);
    async function saveMcp(agent, mcp) {
      const saved = await call("mcp-save", agent, { mcp });
      const entry = saved.mcp[agent].find(item => item.name === mcp.name);
      assert.ok(entry?.id, `expected ID for ${agent}/${mcp.name}`);
      return entry.id;
    }
    function assertMcpProjection(agent, input) {
      const entry = projectedMcp(agent, input);
      if (agent === "claude") {
        assert.deepEqual(entry, input.type === "stdio"
          ? { type: input.type, command: input.command, args: input.args, cwd: input.cwd, env: input.env }
          : { type: input.type, url: input.url, headers: input.headers });
      } else {
        assert.equal(entry, true);
        const config = readText(codexConfigPath);
        const table = input.type === "stdio" ? "env" : "http_headers";
        const fields = input.env ?? input.headers;
        const header = `[mcp_servers.${input.name}.${table}]`;
        const keyValues = Object.entries(fields).map(([key, value]) => `${key} = "${value}"`).join("\n");
        assert.ok(config.includes(`${header}\n${keyValues}`), `expected ${header} values`);
        assert.ok(config.includes(input.type === "stdio" ? `command = "${input.command}"` : `url = "${input.url}"`));
      }
    }
    for (const agent of agents) {
      for (const input of mcpInputs) {
        const secretField = input.type === "stdio" ? "env" : "headers";
        const secretName = Object.keys(input[secretField])[0];
        const id = await saveMcp(agent, input);
        const listed = await call("mcp-list", agent);
        const entry = listed.mcp[agent].find(item => item.id === id);
        assert.equal(entry.enabled, false);
        assert.deepEqual(entry[secretField], { [secretName]: "" });
        assert.ok(!JSON.stringify(listed).includes(input[secretField][secretName]), "IPC state must mask MCP secrets");
        const enabled = await call("mcp-enable", agent, { promptId: id });
        assert.equal(enabled.mcp[agent].find(item => item.id === id)?.enabled, true);
        assertMcpProjection(agent, input);
        const masked = { [secretName]: "" };
        await saveMcp(agent, { ...input, id, [secretField]: masked });
        assertMcpProjection(agent, input);
        const edited = { ...input, ...(input.type === "stdio" ? { args: ["--edited"] } : { url: `${input.url}/edited` }),
          [secretField]: { [secretName]: "replacement-value" } };
        await assert.rejects(saveMcp(agent, { ...edited, id, [secretField]: masked }), /重新填写/);
        assertMcpProjection(agent, input);
        await saveMcp(agent, { ...edited, id });
        assertMcpProjection(agent, edited);
        const disabled = await call("mcp-disable", agent, { promptId: id });
        assert.equal(disabled.mcp[agent].find(item => item.id === id)?.enabled, false);
        assert.ok(!projectedMcp(agent, input), `${agent}/${input.name} must be unprojected`);
        await call("mcp-delete", agent, { promptId: id });
        const afterDelete = await call("mcp-list", agent);
        assert.ok(!afterDelete.mcp?.[agent]?.some(item => item.id === id));
      }
    }
    console.log("[smoke] PASS 9/14: stdio, HTTP and SSE MCP lifecycles passed for both assistants");

    const largeMcp = {
      name: "smoke_large", type: "stdio", command: "smoke-mcp", cwd: sandbox,
      args: Array.from({ length: 64 }, (_, i) => `arg${i}:${'a"\\value'.repeat(170)}`),
      env: Object.fromEntries(Array.from({ length: 32 }, (_, i) => [`MCP_TEST_${i}`, "fixture-value".repeat(100)])),
    };
    const mcpPayload = mcp => ({ action: "mcp-save", agent: "claude", mcp });
    const frameSize = mcp => Buffer.byteLength(requestFrame("req-000", mcpPayload(mcp))) - 1;
    const largeSize = frameSize(largeMcp);
    assert.ok(largeSize > 64 * 1024 && largeSize < 256 * 1024);
    const largeId = await saveMcp("claude", largeMcp);
    async function assertLargeMcp(desktop) {
      const row = desktop.mcp?.claude?.find(item => item.id === largeId);
      assert.equal(row?.summaryOnly, true);
      assert.equal(row.args, undefined);
      const saved = await call("mcp-list", "claude", { promptId: largeId });
      const { env: secrets, ...fields } = largeMcp;
      assert.deepEqual(saved, {
        ...fields, id: largeId, enabled: false,
        env: Object.fromEntries(Object.keys(secrets).map(key => [key, ""])),
      });
    }
    await assertLargeMcp(await call("mcp-list", "claude"));
    await call("mcp-enable", "claude", { promptId: largeId });
    assertMcpProjection("claude", largeMcp);
    await call("mcp-disable", "claude", { promptId: largeId });
    console.log(`[smoke] PASS 10/14: Saved and retrieved a ${largeSize}-byte MCP configuration over the engine pipe`);

    const oversizedMcp = { ...largeMcp, name: "smoke_oversized", args: Array(64).fill("\\".repeat(2048)) };
    assert.ok(frameSize(oversizedMcp) > 256 * 1024);
    const [, recovered] = await Promise.all([
      assert.rejects(request(mcpPayload(oversizedMcp)), /请求过大.*256 KiB/),
      call("mcp-list", "claude"),
    ]);
    await assertLargeMcp(recovered);
    assert.ok(!recovered.mcp.claude.some(item => item.name === oversizedMcp.name));
    await call("mcp-delete", "claude", { promptId: largeId });
    console.log("[smoke] PASS 11/14: Oversized request received its error and the immediately following request succeeded");

    const promptFiles = {
      claude: join(sandbox, ".claude", "CLAUDE.md"),
      codex: join(sandbox, ".codex", "AGENTS.md"),
    };
    for (const [agent, file] of Object.entries(promptFiles)) {
      const content = `# ${agent} prompt\nWrite a short reply.\n`;
      const saved = await call("prompt-save", agent, { name: "Smoke prompt", content });
      const { id, enabled } = saved.prompts[agent].find(item => item.name === "Smoke prompt");
      assert.equal(enabled, false);
      assert.equal(existsSync(file), false);
      const active = await call("prompt-enable", agent, { promptId: id });
      assert.equal(active.prompts[agent].find(item => item.id === id)?.enabled, true);
      assert.equal(readText(file), content);
      const edited = content + "Use Markdown.\n";
      await call("prompt-save", agent, { promptId: id, name: "Smoke prompt edited", content: edited });
      assert.equal(readText(file), edited);
      const deactivated = await call("prompt-enable", agent, { promptId: "" });
      assert.equal(deactivated.prompts[agent].find(item => item.id === id)?.enabled, false);
      assert.equal(readText(file), "");
      await call("prompt-delete", agent, { promptId: id });
      const listed = await call("prompts-list", agent);
      assert.ok(!listed.prompts?.[agent]?.some(item => item.id === id));
    }
    console.log("[smoke] PASS 12/14: Both prompt projections track save, enable, edit, deactivate and delete");

    const workDir = join(sandbox, "project");
    mkdirSync(workDir);
    const setDir = path => request({ action: "set-work-dir", workDir: path });
    const selected = await setDir(workDir);
    assert.equal(selected.workDir, workDir);
    assert.deepEqual(selected.recentDirs, [workDir]);
    await assert.rejects(setDir(join(sandbox, "missing")), /所选文件夹不存在或无法访问/);
    const afterInvalid = await request({ action: "state" });
    assert.equal(afterInvalid.workDir, workDir);
    assert.deepEqual(afterInvalid.recentDirs, [workDir]);
    const reset = await setDir("");
    assert.equal(reset.workDir, join(sandbox, "jieshangai-workspace"));
    assert.deepEqual(reset.recentDirs, [workDir]);

    const skillFile = agent => join(sandbox, `.${agent}`, "skills", "smoke-skill", "SKILL.md");
    const skillAction = (action, agent) => call(action, agent, { skillDir: "smoke-skill" });
    const skillState = (desktop, agent) => desktop.skills?.[agent]?.find(item => item.dir === "smoke-skill");
    const skillSource = "---\nname: Smoke Skill\ndescription: Sandbox test fixture\n---\n# Practice\n";
    fixture(skillFile("claude"), skillSource);
    assert.equal(skillState(await skillAction("skills-list", "claude"), "claude").managed, false);
    const imported = skillState(await skillAction("skill-import", "claude"), "claude");
    assert.equal(imported.managed, true);
    assert.equal(imported.origin, "claude");
    assert.equal(imported.enabled, true);
    const skillEnabled = skillState(await skillAction("skill-enable", "codex"), "codex");
    assert.equal(skillEnabled.enabled, true);
    assert.equal(readText(skillFile("codex")), skillSource);
    assert.equal(skillState(await skillAction("skill-disable", "codex"), "codex").enabled, false);
    assert.equal(existsSync(skillFile("codex")), false);
    await skillAction("skill-disable", "claude");
    assert.equal(existsSync(skillFile("claude")), false);
    const deleted = await skillAction("skill-delete", "claude");
    assert.equal(skillState(deleted, "claude"), undefined);
    assert.equal(existsSync(join(sandbox, ".jieshangai", "skills", "files", "smoke-skill")), false);
    console.log("[smoke] PASS 13/14: Work directory updates, rejection and reset plus local skill lifecycle passed");

    // Leave managed projections in place so restore must actually remove them.
    for (const agent of agents) {
      const input = mcpInputs[0];
      const id = await saveMcp(agent, input);
      await call("mcp-enable", agent, { promptId: id });
      assertMcpProjection(agent, input);
    }
    fixture(skillFile("claude"), skillSource);
    await skillAction("skill-import", "claude");
    await skillAction("skill-enable", "codex");
    assert.equal(readText(skillFile("codex")), skillSource);
    const adoptedMarker = join(dirname(skillFile("claude")), ".jieshangai-skill");
    assert.equal(existsSync(adoptedMarker), true);
    assert.equal(readJSON(claudeJSONPath).hasCompletedOnboarding, true);

    const restored = await restore();
    const claudeAfterRestore = existsSync(claudeJSONPath) ? readJSON(claudeJSONPath) : {};
    assert.equal(Object.hasOwn(claudeAfterRestore, "hasCompletedOnboarding"), false);
    assert.deepEqual(claudeAfterRestore.mcpServers ?? {}, {}, "restore must remove the Claude MCP projection");
    for (const agent of agents) {
      assert.ok(!restored.mcp?.[agent]?.some(item => item.enabled), `${agent} MCP projection must be disabled`);
    }
    assert.equal(existsSync(skillFile("codex")), false, "restore must remove the managed skill copy");
    assert.equal(existsSync(adoptedMarker), false, "restore must remove the adopted skill marker");
    assert.equal(readText(skillFile("claude")), skillSource, "restore must preserve the pre-existing skill");
    assert.equal(existsSync(join(sandbox, ".jieshangai", "desktop-gui-backup.json")), false);
    assert.deepEqual(blockedRequests, [], "engine must never attempt an external request or GUI install");
    console.log("[smoke] PASS 14/14: Full restore cleared active projections and preserved original config bytes");
  }, () => engine.stop());
}

await withCleanup(main, () => {
  server.close();
  server.closeAllConnections();
  rmSync(sandbox, { recursive: true, force: true, maxRetries: 10, retryDelay: 200 });
});
console.log("[smoke] ALL 14 REAL-ENGINE E2E CHECKS PASSED");
