// node scripts/build-windows-repair.mjs path/to/Jieshang-Windows-Repair.cmd
// Single readable file. No dynamic script evaluation, downloads or elevation.
import { readFileSync, writeFileSync } from "node:fs";
import { resolve } from "node:path";
import { fileURLToPath } from "node:url";

const input = name => readFileSync(new URL("../../runtime/repair/" + name, import.meta.url), "utf8").replace(/\r\n/g, "\n");
const messages = {
  ok: "启动项正常，已保留原版本。可以直接尝试打开。",
  opened: "已请求 Windows 打开应用。如果没有出现窗口，请选 6 查看修复选项。",
  issue: "发现启动项异常。请保存任务并退出应用，再选择对应的“检查并修复”。",
  repaired: "已修复并核对原版本的启动项。现在可以尝试打开应用。",
  missing: "当前账户下未找到应用包，未做改动。请先在开始菜单中查找应用。",
  multiple: "同时检测到多个版本，未做改动。请选 6 查看对应版本的修复选项。",
  unverified: "无法核对安装来源，未做改动。请从原安装渠道检查。",
  system: "系统报告应用状态异常，请选 6 查看修复选项。请勿重置应用。",
  changed: "检查期间应用状态已改变，已停止修复。请选 7 重新检查。",
  busy: "应用或命令行仍在运行。请保存任务，完全退出后再检查。",
  failed: "Windows 未能完成注册。请选 8 查看相关错误码，暂时不要重复安装。",
  pending: "修复尚未通过验证。请稍后选 7 重新检查，无需重复安装。",
  unknown: "暂时无法核对，请稍后选 7 再检查。请勿卸载应用。",
};

// Interpret only the current, failed registration, never a historical log.
const failures = [
  ["80073d02|80070020|80070021", "应用文件正在使用。请先保存任务、完全退出应用，稍后选 7 检查。"],
  ["80070070|80073cf4", "磁盘空间不足。请先释放磁盘空间，稍后选 7 检查。"],
  ["80070422", "Windows 报告所需的服务已禁用。请联系管理员检查系统服务。"],
  ["80073d28", "这个包需要管理员权限。请联系管理员从官方渠道修复，本工具不会提升权限。"],
  ["80070005|80073d01|80073cff", "Windows 拒绝了注册请求。请联系管理员检查权限和应用安装策略。"],
  ["80073cf3", "Windows 报告应用依赖或版本冲突。请选 8 查看相关记录，先不要重复安装。"],
];

function command(script) {
  const line = script.split("\n").map(x => x.trim()).filter(x => x && !x.startsWith("#")).join(" ");
  if (/[^\x20-\x7E]|["%]/.test(line)) throw new Error("Unsafe inline command");
  return line;
}

export function portableRegistration() {
  const template = input("portable.cmd.in");
  const protocol = "Write-Output ('JAI '+$result+' '+$version+' '+$codes+' '+$receipt);";
  const source = input("registration.ps1").trimEnd();
  if (!source.endsWith(protocol)) throw new Error("Registration output changed");
  const registration = source.slice(0, -protocol.length) + [
    "if ($version -ne '-') {Write-Output ('  Version: '+$version)};",
    "if ($codes -ne '-') {Write-Output ('  HRESULT: '+$codes)};",
    ...failures.map(([pattern], i) => "if ($result -eq 'failed' -and $codes -match '0x(?:" + pattern + ")') {exit " + (30+i) + "};"),
    ...Object.keys(messages).map((name, i) => "if ($result -eq '" + name + "') {exit " + (10+i) + "};"),
    "exit 1",
  ].join(" ");
  const notices = Object.values(messages).map((msg,i) => 'if "%JAI_RESULT%"=="'+(10+i)+'" (echo   '+msg+' & exit /b 0)');
  failures.forEach(([,msg],i) => notices.push('if "%JAI_RESULT%"=="'+(30+i)+'" (echo   '+msg+' & exit /b 0)'));
  const result = template
    .replace("@REGISTRATION@", () => command(registration))
    .replace("@RECENT@", () => command(input("recent.ps1")))
    .replace("@MESSAGES@", () => [...notices, "echo   Windows 未能完成检查。请从开始菜单尝试打开应用。"].join("\n"));
  return batch(result);
}

// For older clients that cannot report appExecutionAlias failures. There is
// deliberately no repair, elevation, or re-registration action in this file.
export function portableAccessCheck() {
  const protocol = "Write-Output ('JAIACL '+$parent+' '+$aliases+' '+$profileAccess);";
  const source = input("alias_access.ps1").trimEnd();
  if (!source.endsWith(protocol)) throw new Error("Access output changed");
  const access = source.slice(0, -protocol.length) + [
    "Write-Output ('  Profile: '+$profileAccess+'  Microsoft: '+$parent+'  WindowsApps: '+$aliases);",
    "if ($profileAccess -eq 'user-only') {exit 10};",
    "if (@($profileAccess,$parent,$aliases) -match '^no-') {exit 11};",
    "if (@($profileAccess,$parent,$aliases) -ne 'entries') {exit 1};",
    "exit 0",
  ].join(" ");
  return batch(input("check_access.cmd.in")
    .replace("@ACCESS@", () => command(access))
    .replace("@RECENT@", () => command(input("recent.ps1"))));
}

function batch(result) {
  if (result.split("\n").some(line => Buffer.byteLength(line) > 7800)) throw new Error("Command too long for cmd.exe");
  return result.replace(/\n/g, "\r\n");
}

if (process.argv[1] && resolve(process.argv[1]) === fileURLToPath(import.meta.url)) {
  const check = process.argv[2] === "--check-access";
  const dest = process.argv[check ? 3 : 2];
  if (!dest || !dest.endsWith(".cmd")) throw new Error("Specify output .cmd file");
  writeFileSync(dest, check ? portableAccessCheck() : portableRegistration(), {flag: "wx"});
}
