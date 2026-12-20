import test from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { spawnSync } from "node:child_process";
import { portableAccessCheck, portableRegistration } from "./build-windows-repair.mjs";

const cmd = portableRegistration();
const commands = [...cmd.matchAll(/ -Command "([^"\r\n]+)"\r\n/g)].map(match => match[1]);
const runner = process.platform === "win32" ? "powershell.exe" : "pwsh";
const env = { ...process.env, POWERSHELL_TELEMETRY_OPTOUT: "1", POWERSHELL_UPDATECHECK: "Off" };
const args = ["-NoProfile", "-NonInteractive", "-Command"];
const skip = spawnSync(runner, [...args, "exit 0"], { env }).error?.code === "ENOENT" && "PowerShell not installed";

test("ships one offline helper, read-only by default, with one time-limited opt-in", () => {
  assert.ok(cmd.startsWith("@echo off\r\n"));
  assert.doesNotMatch(cmd, /(?<!\r)\n|@[A-Z]+@|https?:|invoke-expression|invoke-webrequest|remove-appx|reset-appx|-allusers|-force|-verb|stop-process|executionpolicy|encodedcommand|set-item|\breg(?:\.exe)?\s/i);
  assert.ok(cmd.split("\r\n").every(line => Buffer.byteLength(line) <= 7800));
  assert.equal(commands.length, 2);
  assert.equal(cmd.match(/Add-AppxPackage /gi)?.length, 1);
  assert.match(cmd, /:check\r\ncall :probe codex check Codex\r\ncall :probe claude check Claude\r\n:menu/);
  assert.match(cmd, /choice\.exe" \/C YN \/D N \/T 60 [^\r]+\r\nif not "%errorlevel%"=="1" exit \/b 0\r\ncall :probe %~1 repair %~2/);
  assert.equal(cmd.match(/call :probe .* repair /g)?.length, 1);
  const labels = new Set([...cmd.matchAll(/^:(\w+)\r?$/gm)].map(m => m[1]));
  for (const [, name] of cmd.matchAll(/(?:goto |call :)(\w+)/g)) assert.ok(labels.has(name), name);
});

function run(script, expected, extra = {}) {
  const r = spawnSync(runner, [...args, script], { env: { ...env, ...extra }, encoding: "utf8", timeout: 20_000 });
  assert.equal(r.status, expected, String(r.error ?? r.stderr) + r.stdout);
  assert.equal(r.stderr, "");
  assert.doesNotMatch(r.stdout, /PRIVATE|Users|AppxManifest|_x64__|!App|JAI /);
  return r.stdout.trim();
}

test("the inline command retains its checks, confirmation scope and safe output after packaging", { skip }, () => {
  const mocks = readFileSync(new URL("../../runtime/testdata/registration_fixture.ps1", import.meta.url), "utf8");
  const guard = "if ((Get-Command Add-AppxPackage).CommandType -ne 'Function' -or (Get-Command Start-Process).CommandType -ne 'Function') {throw 'mock missing'};";
  for (const [testCase, app, mode, code] of [
    ["normal", "codex", "repair", 10], ["open", "codex", "open", 11], ["need", "codex", "check", 12],
    ["repair", "codex", "repair", 13], ["direct", "claude", "repair", 13], ["multiple", "codex", "repair", 15],
    ["foreign", "claude", "repair", 16], ["swap", "codex", "repair", 18], ["running", "codex", "repair", 19],
    ["generic", "codex", "repair", 20], ["pending", "codex", "repair", 21], ["noList", "codex", "repair", 22],
    ["locked", "codex", "repair", 30], ["disk", "codex", "repair", 31], ["service", "codex", "repair", 32],
    ["admin", "codex", "repair", 33], ["fail", "codex", "repair", 34], ["dependency", "codex", "repair", 35],
  ]) {
    const out = run(mocks + "\n" + guard + "\n" + commands[0], code, {
      JAI_REG_TEST: testCase, JAI_REG_APP: app, JAI_REG_MODE: mode, JAI_REG_EXPECTED: "",
    });
    assert.ok(cmd.includes('if "%JAI_RESULT%"=="' + code + '"'));
    if (code === 34) assert.match(out, /HRESULT: 0x80073CF6,0x80070005/);
    if (code === 13) assert.equal(out, "Version: 26.1209.5187.0");
  }
});

test("optional history projects only recent codes of the user's specific app activities", { skip }, () => {
  const identity = "[System.Security.Principal.WindowsIdentity]::GetCurrent().User.Value";
  assert.ok(commands[1].includes(identity));
  const history = commands[1].replace(identity, "'CURRENT-USER'");
  const mock = `
function Get-WinEvent {
  param($FilterHashtable,$MaxEvents,$ErrorAction)
  if ($FilterHashtable.UserID -ne 'CURRENT-USER' -or $FilterHashtable.StartTime -lt (Get-Date).AddDays(-8) -or $MaxEvents -ne 600) {throw 'wrong scope'}
  function New-EventRow($id,$msg) { [pscustomobject]@{ActivityId=$id; Message=$msg;TimeCreated=(Get-Date)} }
  New-EventRow 'aa' '0x80070422 windows.service PRIVATE'
  New-EventRow 'aa' 'OpenAI.Codex_26.1209 0x80073CF6 0x80073CF6 PRIVATE'
  New-EventRow 'bb' 'Claude_19.99.1.200 windows.protocol 0x80070005'
  New-EventRow 'alias' 'OpenAI.Codex_26.1215.5372.0_x64__2p2nqsd0c76g0 0x80073CF6'
  New-EventRow 'alias' 'windows.appExecutionAlias 0x80070005 PRIVATE'
  New-EventRow 'cc' 'PRIVATE Other.Product 0x80070070'
  New-EventRow 'dd' 'OpenAI.Codex_26.1 0x80070071'
  New-EventRow 'dd' 'AnthropicPBC.Claude_26.1 0x80070072'
  New-EventRow '' 'OpenAI.Codex_26.1 0x80070073'
  New-EventRow ([guid]::Empty) 'OpenAI.Codex_26.1 0x80070074'
  New-EventRow 'ee' 'OpenAI.Codex.Other_1.0.0.0 0x80070075'
  New-EventRow 'ff' 'OpenAI.Codex_26.1 AnthropicPBC.Claude_26.1 0x80070076'
  New-EventRow 'gg' 'Other.Claude_26.1.1 0x80070077'
}
`;
  const text = run(mock + history, 0);
  const lines = text.split(/\r?\n/).map(line => line.replace(/^\d\d-\d\d \d\d:\d\d:\d\d /, ""));
  assert.deepEqual(lines, [
    "Codex 0x80070422 windows.service", "Codex 0x80073CF6", "Claude windows.protocol 0x80070005",
    "Codex 0x80073CF6", "Codex windows.appExecutionAlias 0x80070005",
  ]);
  assert.equal(run("function Get-WinEvent { throw 'PRIVATE' }; " + history, 1), "");
});

const accessCmd = portableAccessCheck();
const accessScripts = [...accessCmd.matchAll(/ -Command "([^"\r\n]+)"\r\n/g)].map(match => match[1]);

test("permission check is standalone and cannot write, register, elevate or send data", () => {
  assert.ok(accessCmd.startsWith("@echo off\r\n"));
  assert.doesNotMatch(accessCmd, /(?<!\r)\n|@[A-Z]+@|https?:|invoke-|start-process|add-appx|remove-appx|reset-appx|set-acl|setaccess|set-item|icacls|takeown|out-file|set-content|-recurse|-verb|executionpolicy|encodedcommand|JAI_REG_/i);
  assert.ok(accessCmd.split("\r\n").every(line => Buffer.byteLength(line) <= 7800));
  assert.equal(accessScripts.length, 2);
  assert.equal(accessScripts[1], commands[1]);
});

test("packaged permissions summary recognizes profile, registration folder and inconclusive results", { skip }, () => {
  const source = accessScripts[0]
    .replace("[Environment]::GetFolderPath([Environment+SpecialFolder]::UserProfile)", "'C:\\PRIVATE'")
    .replace("[Environment]::GetFolderPath([Environment+SpecialFolder]::LocalApplicationData)", "'C:\\PRIVATE\\Local'")
    .replace("[System.Security.Principal.WindowsIdentity]::GetCurrent().User.Value", "'PRIVATE'");
  assert.doesNotMatch(source, /GetFolderPath|WindowsIdentity/);
  const mocks = [
    "function Get-Item {param($LiteralPath,[switch]$Force,$ErrorAction) [pscustomobject]@{PSIsContainer=$true;Attributes=16}}",
    "function Get-Acl { param($LiteralPath,$ErrorAction)",
    "if ($env:CASE -eq 'denied') {throw 'PRIVATE'}",
    "$a=[pscustomobject]@{dir=$LiteralPath;AreAccessRulesProtected=$true}",
    "$a | Add-Member ScriptMethod GetAccessRules {",
    "if ($env:CASE -eq 'profile' -and $this.dir -eq 'C:\\PRIVATE') {",
    "  [pscustomobject]@{AccessControlType='Allow';IdentityReference=@{Value='PRIVATE'};IsInherited=$false;InheritanceFlags=3;PropagationFlags=0;FileSystemRights=2032127}",
    "  return",
    "}",
    "if ($env:CASE -eq 'acl' -and $this.dir.EndsWith('Microsoft')) {return}",
    "foreach ($v in 'S-1-5-18','S-1-5-32-544') { [pscustomobject]@{AccessControlType='Allow';IdentityReference=@{Value=$v}} }",
    "}; $a }",
  ].join("\n");
  for (const [name, code, text] of [["profile", 10, "user-only"], ["acl", 11, "no-both"], ["denied", 1, "unknown"], ["ok", 0, "entries"]]) {
    const result = run(mocks + "\n" + source, code, { CASE: name });
    assert.ok(result.includes(text));
    assert.doesNotMatch(result, /S-1-|PRIVATE|C:\\/);
  }
});
