import type { Agent, ComponentStatus, DesktopState, GatewayCheck } from "@/lib/desktop";
import { componentRecovery } from "./install-feedback";
import { versionWarnings, type ComponentKind } from "./tool-versions";

const assistants = ["claude", "codex"] as const;
const connectionStates = ["ok", "none", "nocli", "broken", "offline", "expired", "conflict", "disabled", "stopped", "checking", "withdrawn"] as const;
const failureCodes = ["permission", "registration", "channel", "probe", "policy", "disk", "filesystem", "signature", "integrity",
  "network", "incomplete", "dns", "tls", "busy", "dependency", "unsupported", "cpu", "runtime", "npm", "installation", "service"] as const;
const workspaceStates = ["ready", "restart", "disabled", "policy", "services", "system-repair", "virtualization", "unknown"] as const;
const installStages = ["probe", "launch", "registration", "elevation", "metadata", "version-skip", "download", "install", "verify", "npm", "msstore", "workspace"] as const;
const installSources = ["local", "official", "mirror", "offline", "override-mirror", "fallback-mirror", "rg-adguard", "appx", "msstore", "windows"] as const;
const accessStates = ["entries", "no-both", "no-admins", "no-system", "missing", "unknown", "skipped"] as const;
const appxExtensions = ["windows.firewallrules", "windows.service", "windows.appexecutionalias", "windows.appextension",
  "windows.protocol", "windows.filetypeassociation", "windows.startuptask", "windows.comserver", "windows.fileexplorercontextmenus",
  "windows.appurihandler", "windows.repositoryextension", "windows.fulltrustprocess"] as const;
const checks = ["还没检查", "能用了", "连接过期了", "连不上", "没装上", "没接好"] as const;
const failures = ["没拿到网页发来的连接", "没能写好设置", "没能自动装上助手", "接好后检查没通过"] as const;

function known<T extends string>(value: unknown, values: readonly T[]): T | undefined {
  return values.find((option) => option === value);
}

function version(value?: string) {
  return /^v?\d{1,6}(?:\.\d{1,6}){1,3}(?:-(?:alpha|beta|rc|pre|preview|test|dev)(?:\.?\d{1,6})?)?$/i.test(value ?? "")
    ? value : undefined;
}

function timestamp(value: unknown) {
  if (typeof value !== "string" || !/^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:\.\d{1,9})?(?:Z|[+-]\d{2}:\d{2})$/.test(value)) return;
  const time = Date.parse(value);
  if (Number.isFinite(time)) return new Date(time).toISOString();
}

const gatewayLabels = {
  "/v1/models": "模型列表", "/v1/messages": "Claude 测试对话", "/v1/responses": "Codex 测试对话",
  "/api/status": "网关状态", "/api/install/balance": "余额", "/api/install/usage": "用量", "/api/install/catalog": "可用模型",
} as const;
const gatewayOutcomes = ["DNS", "TLS", "代理", "超时", "连接中断", "响应异常"] as const;
type SafeCheck = Omit<GatewayCheck, "endpoint"> & { endpoint: keyof typeof gatewayLabels };

// A fixed-size projection of structured engine evidence. Never infer an
// outage or a customer's account state from the free-form support report.
function safeGatewayChecks(checks?: GatewayCheck[]) {
  const result: SafeCheck[] = [];
  if (!Array.isArray(checks)) return result;
  for (const check of checks) {
    const endpoint = known(check?.endpoint, Object.keys(gatewayLabels) as Array<keyof typeof gatewayLabels>);
    if (!endpoint || result.some(r => r.endpoint === endpoint)) continue;
    const { outcome, elapsedMs, attempts } = check;
    const at = timestamp(check.at);
    if (!at || !Number.isInteger(attempts) || attempts < 1 || attempts > 3 ||
      !Number.isInteger(elapsedMs) || elapsedMs < 0 || elapsedMs > 86_400_000) continue;
    if (typeof outcome !== "string" || (!known(outcome, gatewayOutcomes) && !/^HTTP [1-5][0-9]{2}$/.test(outcome))) continue;
    result.push({ endpoint, at, outcome, elapsedMs, attempts });
  }
  return result.sort((a, b) => b.at.localeCompare(a.at));
}

function explainGatewayOutcome(outcome: string) {
  if (outcome.startsWith("HTTP 2")) return;
  if (outcome.startsWith("HTTP 5")) return "网关或上游当时不可用，可稍后再试";
  switch (outcome) {
    case "HTTP 401": case "HTTP 403": return "请核对连接和使用权限";
    case "HTTP 429": return "请求过多，请稍后再试";
    case "DNS": return "未能解析域名，请检查网络";
    case "TLS": return "安全连接失败，请检查系统时间和证书";
    case "代理": return "未能通过代理连接，请检查代理设置";
    case "超时": return "等待超时，请检查网络或稍后再试";
    case "连接中断": case "响应异常": return "可以稍后再试";
    default: return "这次请求未完成，可复制诊断包核对原因";
  }
}

export function gatewayFailureRows(checks: SafeCheck[]) {
  return checks.flatMap(({ endpoint, at, outcome, elapsedMs, attempts }) => {
    const hint = explainGatewayOutcome(outcome);
    if (!hint) return [];
    const retries = attempts > 1 ? ` · 共 ${attempts} 次尝试` : "";
    return [{ endpoint, at, text: `${gatewayLabels[endpoint]} · ${outcome} · ${hint} · ${elapsedMs} ms${retries}` }];
  });
}

export function workDirKind(path?: string) {
  if (!path) return "unknown";
  return /[\\/](接上AI工作区|jieshangai-workspace)[\\/]?$/.test(path) ? "default" : "custom";
}

type ToolState = "checking" | "installed" | "missing" | "unsupported" | "unknown";

function toolHealth(
  installed?: boolean,
  inspected?: boolean,
  detectedVersion?: string,
  available = true,
): { state: ToolState; version?: string } {
  if (inspected === false) return { state: "checking" };
  if (installed) return { state: "installed", version: version(detectedVersion) };
  if (!available) return { state: "unsupported" };
  return { state: installed === false ? "missing" : "unknown" };
}

type InstallerEvent = {
  at: string;
  agent: Agent;
  component: "cli" | "gui";
  stage: (typeof installStages)[number];
  source?: (typeof installSources)[number];
  result: "ok" | "failed" | "unknown";
  appxCodes?: string[];
};

function parseJson(source: string): unknown {
  try {
    return JSON.parse(source);
  } catch {
    return undefined;
  }
}

// Project the HRESULTs explicitly. The original exception, event text,
// ActivityId, paths, account and command output never belong on the clipboard.
function installationFailure(record?: ComponentStatus) {
  if (record?.status !== "failed" || !record.failure) return;
  const { nativeCode, appxCodes, appxExtension } = record.failure;
  const isCode = (value: unknown): value is string => typeof value === "string" && /^0x[0-9a-f]{8}$/i.test(value);
  return {
    at: timestamp(record.updatedAt),
    code: known(record.failure.code, failureCodes),
    operation: known(record.operation, ["install", "update"] as const),
    target: version(record.targetVersion),
    stage: known(record.phase, installStages),
    source: known(record.source, installSources),
    nativeCode: isCode(nativeCode) ? nativeCode : undefined,
    appxCodes: Array.isArray(appxCodes) ? appxCodes.filter(isCode).slice(0, 6) : undefined,
    appxExtension: known(appxExtension, appxExtensions),
    appxAliasDenied: record.failure.appxAliasDenied === true || undefined,
    appxParentAccess: record.failure.appxAliasDenied === true ? known(record.failure.appxParentAccess, accessStates) : undefined,
    appxProfileAccess: record.failure.appxAliasDenied === true ? known(record.failure.appxProfileAccess, [...accessStates, "user-only"]) : undefined,
    appxAliasAccess: record.failure.appxAliasDenied === true ? known(record.failure.appxAliasAccess, accessStates) : undefined,
  };
}

// Reports can contain installer stdout, arbitrary errors and credentials in
// unfamiliar formats. Project known fields into a new object before display
// or export. Paths, output, error messages and account labels stay out.
function parseReport(report?: string) {
  if (!report) return;
  let lastCheck: (typeof checks)[number] | undefined;
  let failure: (typeof failures)[number] | undefined;
  const events: InstallerEvent[] = [];
  for (const line of report.split("\n")) {
    if (line.startsWith("上次检查：")) lastCheck = known(line.slice("上次检查：".length).trim(), checks);
    if (line.startsWith("出错原因：")) failure = known(line.slice("出错原因：".length).trim(), failures);
    const quotedLog = line.match(/^\s*"log":\s*(".*")\s*,?\s*$/)?.[1];
    if (!quotedLog) continue;
    const log = parseJson(quotedLog);
    if (typeof log !== "string") continue;
    for (const record of log.trim().split("\n").slice(-12)) {
      const event = parseJson(record);
      if (!event || typeof event !== "object") continue;
      const fields = event as Record<string, unknown>;
      const at = timestamp(fields.at);
      const agent = known(fields.agent, assistants);
      const component = known(fields.component, ["cli", "gui"] as const);
      const stage = known(fields.stage, installStages);
      if (!at || !agent || !component || !stage) continue;
      // Registration writes a bounded, codes-only log record. Never extract
      // substrings from general command output or from exception messages.
      const appxCodes = stage === "registration" && component === "gui" && fields.source === "appx" &&
        typeof fields.output === "string" && /^0x[0-9a-f]{8}(,0x[0-9a-f]{8}){0,5}$/i.test(fields.output)
        ? fields.output.split(",") : undefined;
      events.push({
        at, agent, component, stage,
        appxCodes,
        source: known(fields.source, installSources),
        result: fields.result === "ok" ? "ok" : fields.result ? "failed" : "unknown",
      });
    }
  }
  events.sort((a, b) => a.at.localeCompare(b.at));
  return { lastCheck, failure, installerEvents: events.slice(-12) };
}

export function buildDiagnosticSummary(state?: DesktopState) {
  const engine = state?.engineError ? "unavailable" : state?.engineReady ? "ready" : state?.engineReady === false ? "starting" : "unknown";
  const os = state?.os?.trim();
  const toolUpdates = state?.toolUpdates;
  return {
    client: {
      version: version(state?.version),
      os: /^(?:Windows(?: \d{1,2})?|macOS(?: \d{1,2}(?:\.\d{1,3}){0,2})?|Linux)$/i.test(os ?? "") ? os : undefined,
    },
    engine,
    assistants: assistants.map((agent) => {
      const status = state?.statuses.find((item) => item.agent === agent);
      const tool = state?.tools?.find((item) => item.agent === agent);
      const warnings = tool && versionWarnings(tool, state?.catalogs?.[agent]);
      const installing = state?.installTasks?.some(t => t.agent === agent && t.busy);
      const connection = known(status?.state, connectionStates) ?? ("unknown" as const);
      const configured = status?.configured ?? (connection === "ok" ? true : connection === "none" ? false : undefined);
      return {
        agent,
        connection,
        configured,
        cliProbeFailed: tool?.cliProbeFailed === true || undefined,
        cli: tool?.cliProbeFailed
          ? { state: "unknown" as const, version: version(tool.cliVersion) }
          : toolHealth(tool?.cliInstalled ?? status?.installed, tool?.inspected, tool?.cliVersion),
        gui: tool?.guiProbeFailed === true
          ? { state: "unknown" as const, version: version(tool.guiVersion) }
          : toolHealth(tool?.guiInstalled, tool?.guiInspected, tool?.guiVersion, tool?.guiAvailable),
        guiRegistrationIssue: tool?.guiRegistrationIssue === true || undefined,
        guiProbeFailed: tool?.guiProbeFailed === true || undefined,
        runtimeVersion: version(tool?.runtimeVersion),
        runtimeAt: timestamp(tool?.runtimeAt),
        guiVersionGap: !!warnings?.gui || undefined,
        cliVersionGap: !!warnings?.cli || undefined,
        installing: installing || undefined,
        guiFailure: componentRecovery(tool, "gui").failed ? installationFailure(tool?.guiInstall) : undefined,
        cliFailure: componentRecovery(tool, "cli").failed ? installationFailure(tool?.cliInstall) : undefined,
        workspace: known(tool?.workspace?.state, workspaceStates),
        updateAvailable: tool?.updateAvailable === true,
      };
    }),
    workspace: known(state?.workspace?.kind, ["personal", "team"] as const) ?? "unknown",
    workDir: workDirKind(state?.workDir),
    toolUpdates: {
      status: toolUpdates?.checking ? "checking" : toolUpdates?.error ? "failed" : toolUpdates?.checkedAt ? "checked" : "unknown",
      checkedAt: timestamp(toolUpdates?.checkedAt),
    },
    gatewayChecks: safeGatewayChecks(state?.gatewayChecks),
    report: parseReport(state?.report),
  } as const;
}

type Summary = ReturnType<typeof buildDiagnosticSummary>;
type AssistantHealth = Summary["assistants"][number];

function componentAdvice(a: AssistantHealth, kind: ComponentKind) {
  const gui = kind === "gui";
  const failure = gui ? a.guiFailure : a.cliFailure;
  if (!gui && (a.cliProbeFailed || failure?.code === "probe")) return "暂时查不到命令行版本，请重新检查，无需重复安装。";
  if (gui && (a.guiProbeFailed || failure?.code === "probe")) return "暂时查不到安装状态，请重新检查，无需重复安装。";
  if (gui && failure?.appxAliasDenied) return "Windows 拒绝创建启动别名，请复制问题报告，让客服核对目录权限。";
  if (gui && a.guiRegistrationIssue) return "Windows 注册异常。请在系统应用设置中选择“修复”，不要重置。";
  if (failure) {
    switch (failure.code) {
      case "permission": case "filesystem": return "无法写入安装目录，请检查目录权限或文件占用。";
      case "disk": return "可用空间不足，请释放磁盘空间后重试。";
      case "incomplete": return "安装包不完整，请检查网络或下载源后再试。";
      case "network": case "dns": return "下载源暂时连不上，请检查网络后重试下载。";
      case "tls": case "signature": case "integrity": return "验证未通过，已停止安装。请核对系统时间并使用官方安装包。";
      case "channel": return "安装来源不同，请从原渠道更新。";
      case "policy": return "系统策略限制了安装，请联系管理员。";
      case "busy": return "请先保存工作，退出正在使用的助手后再更新。";
      case "dependency": case "unsupported": case "cpu": case "runtime": return "请核对系统、处理器和运行组件是否满足要求。";
    }
    if (gui && (failure.code === "registration" || failure.nativeCode?.toLowerCase() === "0x80073cf6")) {
      return "Windows 未能完成注册，请复制问题报告，核对具体的系统错误。";
    }
    return "上次操作没有完成，请复制问题报告查看原因。";
  }
  if (gui && a.guiVersionGap) return "桌面运行版本低于默认模型要求，请换用兼容模型或更新桌面版后新建会话。";
  if (!gui && a.cliVersionGap) return "命令行版本低于当前模型要求，请换用兼容模型或更新命令行。";
}

// Derive the support copy and the on-screen verdict from the same allowlisted
// facts. Never display a historical log entry as a current installation error.
function diagnosticAdvice(summary: Summary) {
  const advice: string[] = [];
  if (summary.engine === "unavailable") advice.push("接上AI 的本地引擎暂不可用，请重新打开接上AI。");
  for (const a of summary.assistants) {
    const name = a.agent === "claude" ? "Claude" : "Codex";
    if (!a.installing) {
      for (const kind of ["gui", "cli"] as const) {
        const help = componentAdvice(a, kind);
        if (!help) continue;
        const keep = (kind === "gui" ? a.guiFailure : a.cliFailure)?.operation === "update" &&
          a[kind].state === "installed" && (kind !== "gui" || !a.guiRegistrationIssue) &&
          a.configured && ["ok", "offline", "checking", "nocli"].includes(a.connection);
        advice.push(`${name} ${kind === "gui" ? "桌面版" : "命令行"} · ${help}${keep ? "可以先尝试打开原版本。" : ""}`);
      }
    }
    if (a.connection === "offline") advice.push(`${name} 暂时连不上服务。${a.configured ? "本机配置仍在，" : ""}请检查网络或稍后再试，无需重装。`);
    if (a.connection === "expired") advice.push(`${name} 连接已过期，请重新连接账户。`);
    if (a.connection === "conflict" || a.connection === "broken") advice.push(`${name} 配置需要核对，请先在首页查看提示，保留已有设置。`);
    if (["withdrawn", "disabled", "stopped"].includes(a.connection)) advice.push(`${name} 账户或工作区当前不可用，请核对使用权限。`);
  }
  if (summary.toolUpdates.status === "failed" && !summary.assistants.some(a => a.guiProbeFailed || a.cliProbeFailed)) {
    advice.push("部分版本未能检查，请稍后重新检查更新。");
  }
  return advice;
}

export function buildDiagnosticJsonBundle(state?: DesktopState) {
  const summary = buildDiagnosticSummary(state);
  return { schemaVersion: 1, ...summary, advice: diagnosticAdvice(summary) };
}
