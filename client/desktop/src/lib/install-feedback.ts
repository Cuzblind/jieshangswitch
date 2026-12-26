import { formatToolUpdateTarget, isNewerVersion, type DesktopState } from "./desktop";
import type { ComponentKind, Tool } from "./tool-versions";

type Task = NonNullable<DesktopState["installTasks"]>[number];

// A confirmed desktop is sufficient for first use. A missing CLI alone
// must not send someone back through installation or block setup.
export function needsSetupRecheck(tool?: Tool) {
  return !!tool?.cliProbeFailed && !tool.cliInstalled && !tool.guiInstalled;
}

export function needsDesktopReview(tool?: Tool) {
  const failure = tool?.guiInstall?.failure;
  return !!tool?.guiProbeFailed || !!tool?.guiRegistrationIssue || failure?.nativeCode?.toUpperCase() === "0X80073CF6" ||
    failure?.code === "channel" || failure?.code === "probe" || failure?.code === "permission" ||
    failure?.code === "policy" || failure?.code === "filesystem";
}

// A bulk update should not silently repeat a failed Windows registration.
// Affected desktops retain their own explicit retry, and CLI updates stay
// independent even when the same assistant has both components available.
export function batchUpdates(tools: Tool[] = []) {
  const items: { agent: Tool["agent"]; mode?: "cli"; target: string }[] = [];
  let deferred = false;
  for (const tool of tools) {
    if (!tool.updateAvailable) continue;
    if (needsDesktopReview(tool)) {
      deferred = true;
      if (tool.cliInstalled && !tool.cliProbeFailed && !tool.cliExternal && tool.cliVersion && isNewerVersion(tool.latestCli, tool.cliVersion)) {
        items.push({ agent: tool.agent, mode: "cli", target: `命令行 ${tool.latestCli}` });
      }
    } else {
      items.push({ agent: tool.agent, target: formatToolUpdateTarget(tool) });
    }
  }
  return { items, label: deferred ? "更新其他组件" : "全部更新" };
}

// The home card and the diagnostic report must retire the same old failures.
// A failed lookup is not evidence that a previous problem has been resolved.
export function componentRecovery(tool: Tool | undefined, part: ComponentKind, liveError = false) {
  const gui = part === "gui";
  const record = gui ? tool?.guiInstall : tool?.cliInstall;
  const installed = gui ? tool?.guiInstalled : tool?.cliInstalled;
  const version = gui ? tool?.guiVersion : tool?.cliVersion;
  const latest = gui ? tool?.latestGui : tool?.latestCli;
  const external = gui ? tool?.guiExternal : tool?.cliExternal;
  const updatable = installed && !external && version && isNewerVersion(latest, version);
  const failed = record?.failure && record.status === "failed";
  const resolved = installed && record?.failure?.code !== "probe" && !(gui ? tool?.guiRegistrationIssue || tool?.guiProbeFailed : tool?.cliProbeFailed) &&
    (record?.operation === "install" || (!record?.operation && !updatable) ||
      (version && record?.targetVersion && !isNewerVersion(record.targetVersion, version)));
  return { part, record, installed, updatable, failed: failed && (!resolved || liveError) };
}

// Tasks are process-local. After a restart, use the component record instead.
// beta.26 kept just the error, so only offer an update when the *same*
// installed component actually has a newer managed release.
export function installFeedback(tool?: Tool, task?: Task) {
  const part = task?.component === "update-cli" || task?.component === "cli" ? "cli"
    : task?.component === "update-gui" || task?.component === "gui" ? "gui" : undefined;
  const refreshed = part === "cli" ? tool?.cliInstall : part === "gui" ? tool?.guiInstall : undefined;
  // An external repair retires this task only. The other component may
  // still need a retry, even when the last task has already finished.
  if (task?.error && refreshed?.phase === "rechecked" && !refreshed.failure) task = undefined;
  const scoped = task?.error || task?.cancelled ? task.component : undefined;
  const kind = scoped ? part : undefined;
  const parts: ComponentKind[] = kind ? [kind] : ["gui", "cli"];
  const components = parts.map(part => componentRecovery(tool, part, !!task?.error));
  // A live task already describes its own failure. Never attach an unrelated
  // historical error code or retry a component which succeeded in a batch.
  const failed = components.filter(c => c.failed);
  const current = failed.find(c => !c.installed) ?? failed[0];
  const failure = current?.record?.failure;
  const retryUpdate = scoped?.startsWith("update") ?? false;
  const update = current ? !!current.installed && (current.record?.operation === "update" || !!current.updatable || retryUpdate) : retryUpdate;
  const retryMode = update ? current?.part ?? kind : undefined;
  const rechecked = task?.error && !current && components.some(c => c.record?.phase === "rechecked");
  const registration = failure?.nativeCode?.toUpperCase() === "0X80073CF6";
  const aliasDenied = current?.part === "gui" && failure?.appxAliasDenied === true;
  const genericRegistration = registration && (failure?.code === "installation" ||
    (failure?.code === "registration" && !failure.appxExtension));
  // An older package can be entirely healthy even if the replacement failed.
  // Keep specific service, permission and dependency errors actionable.
  const message = aliasDenied
    ? "安装包已下载。Windows 拒绝创建命令行别名，请复制问题报告给客服核对目录权限。"
    : genericRegistration
    ? update && current?.installed && !tool?.guiRegistrationIssue && !tool?.guiProbeFailed
      ? "Windows 未能注册新版本。可以先尝试打开已安装的版本，无需重装。"
      : "Windows 未能注册桌面版。请先重启电脑，若仍失败，请复制问题报告。"
    : failure?.message || task?.error || "";
  return {
    task: rechecked ? undefined : task,
    rawError: task?.busy || task?.cancelled || rechecked ? "" : message,
    errorCode: aliasDenied ? "0x80070005" : failure?.nativeCode || failure?.code || "",
    retryMode, retryUpdate: update,
    registration, aliasDenied, failedPart: current?.part,
    // Never turn an inconclusive query or an unhealthy but present package
    // into another suite installation.
    checkFirst: failure?.code === "probe" || ((current?.part ?? kind) === "cli" && !!tool?.cliProbeFailed) || (current?.part !== "cli" && kind !== "cli" && !!(tool?.guiRegistrationIssue || tool?.guiProbeFailed)) || !!(current && (
      (current.installed && !current.updatable) ||
      (current.part === "gui" ? tool?.guiInspected === false : tool?.inspected === false)
    )),
    originalChannel: failure?.code === "channel",
  };
}
