import type { Agent, ComponentStatus, DesktopState } from "@/lib/desktop";

const assistants = ["claude", "codex"] as const;
const connectionStates = ["ok", "none", "nocli", "broken", "offline", "expired", "conflict", "disabled", "stopped"] as const;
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
      const connection = known(status?.state, connectionStates) ?? ("unknown" as const);
      const configured = status?.configured ?? (connection === "ok" ? true : connection === "none" ? false : undefined);
      return {
        agent,
        connection,
        configured,
        cli: toolHealth(tool?.cliInstalled ?? status?.installed, tool?.inspected, tool?.cliVersion),
        gui: tool?.guiProbeFailed === true
          ? { state: "unknown" as const, version: version(tool.guiVersion) }
          : toolHealth(tool?.guiInstalled, tool?.guiInspected, tool?.guiVersion, tool?.guiAvailable),
        guiRegistrationIssue: tool?.guiRegistrationIssue === true || undefined,
        guiProbeFailed: tool?.guiProbeFailed === true || undefined,
        guiFailure: installationFailure(tool?.guiInstall),
        cliFailure: installationFailure(tool?.cliInstall),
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
    report: parseReport(state?.report),
  } as const;
}

export function buildDiagnosticJsonBundle(state?: DesktopState) {
  return { schemaVersion: 1, ...buildDiagnosticSummary(state) };
}
