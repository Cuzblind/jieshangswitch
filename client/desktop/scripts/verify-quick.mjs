// Daily, local feedback. No dependency installation, account access, signing
// credentials, real user profiles, remote workflows, or release commands.
import { execFileSync, spawnSync } from "node:child_process";
import { mkdirSync, mkdtempSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { dirname, join, resolve } from "node:path";
import { fileURLToPath } from "node:url";

const desktop = resolve(dirname(fileURLToPath(import.meta.url)), "..");
const repo = resolve(desktop, "../..");
const start = performance.now();
const seconds = at => ((performance.now() - at) / 1000).toFixed(1) + "s";
const go = JSON.parse(execFileSync("go", ["env", "-json", "GOCACHE", "GOMODCACHE", "GOPATH"], { encoding: "utf8" }));
const root = mkdtempSync(join(tmpdir(), "jieshangai-verify-"));
const env = { ...process.env, ...go, GOPROXY: "off", GOMAXPROCS: "2", GOWORK: "off", GOFLAGS: "-p=2",
  HOME: root, USERPROFILE: root, RELAY_HOME: root, APPDATA: join(root, "roaming"), LOCALAPPDATA: join(root, "local"),
  XDG_CONFIG_HOME: join(root, "config"), XDG_DATA_HOME: join(root, "data"), XDG_CACHE_HOME: join(root, "cache"),
  POWERSHELL_TELEMETRY_OPTOUT: "1", POWERSHELL_UPDATECHECK: "Off" };
for (const name of Object.keys(env)) {
  if (/^(AWS_|TAURI_SIGNING_|MIRROR_|GITHUB_TOKEN$|GH_TOKEN$|ANTHROPIC_|OPENAI_|CODEX_|CLAUDE_|JIESHANGAI_|RELAY_(?!HOME$))/i.test(name)) delete env[name];
}

function run(label, command, args, cwd = desktop, options = {}) {
  console.log("\n[verify] " + label);
  const at = performance.now();
  const result = spawnSync(command, args, { cwd, env, stdio: "inherit", ...options });
  if (result.error) throw result.error;
  if (result.status !== 0) {
    if (result.stdout) process.stderr.write(result.stdout);
    throw new Error(label + " failed (" + (result.signal ?? result.status) + ")");
  }
  console.log("[pass] " + label + " " + seconds(at));
  return result.stdout;
}

function checkGo(module, cases) {
  const home = join(root, module);
  mkdirSync(home);
  const output = run(module, "go", ["test", "-json", "-count=1", "-timeout=5m", "-run", "^Test(" + cases.join("|") + ")$", "."],
    join(repo, "client", module), { env: { ...env, HOME: home, USERPROFILE: home, RELAY_HOME: home },
      stdio: ["ignore", "pipe", "inherit"], encoding: "utf8", maxBuffer: 16 * 1024 * 1024 });
  // Go exits successfully when a renamed test no longer matches -run.
  const passed = new Set(output.trim().split(/\r?\n/).map(line => JSON.parse(line))
    .filter(event => event.Action === "pass").map(event => event.Test));
  const missing = cases.filter(name => !passed.has("Test" + name));
  if (missing.length) throw new Error(module + " missing or skipped tests: " + missing.join(", "));
  console.log("[verify] " + cases.length + " required " + module + " tests ran");
}

try {
  run("version", process.execPath, ["scripts/bump-client-version.mjs", "--check"], repo);
  run("source", process.execPath, ["scripts/verify-source.mjs"]);
  run("contract", process.execPath, ["scripts/verify-contract.mjs"]);
  run("types", process.execPath, ["node_modules/typescript/bin/tsc", "--noEmit"]);
  checkGo("core", ["AtomicWritePreservesModeAndCleansFailedTemporaryFile", "ConcurrentConfigWritesKeepBothBackups",
    "ClaudeCredentialWriteUsesPrivateMode", "RestoreRejectsUnsafeManifestBeforeMutation", "FallbackRestorePreservesNativeClaudeCredentials"]);
  checkGo("runtime", ["FailedDesktopProbeSharedButManualRecheckIsFresh", "ForcedCLIProbesShareOneVerification",
    "CLIUnknownDoesNotTriggerDownloads", "CLIProbeUnknownBlocksOnlyUnconfirmedComponents",
    "CLIReceiptCannotClearFailedLiveCheck", "CLIUnreadableReceiptIsNotAnUninstall", "CLICheckErrorStopsStaleCommandsAndRemoteLookup",
    "CLIUnconfirmedInstallKeepsPreviousPath",
    ...(process.platform === "win32"
      ? ["WindowsVersionProbeWithBatchLauncher", "PrivateOnboardingKeepsProfileAndWindowsAppsDACL", "CodexPreservesProfileAndFileDACL"]
      : ["CLIRecheckDoesNotForgetWorkingExecutable", "CLIFirstAccessDeniedIsNotMissing", "MCPBackupLeavesHomeAndConfigModesAlone"]),
    ...(process.platform === "darwin" ? ["DarwinInspectionDoesNotConfuseUnreadableAndMissingApps",
      "DarwinPlaceKeepsOriginalOnFailureAndOnConcurrentChanges", "DarwinUpdateKeepsCodexShortcutAndClassicApp",
      "DarwinOnlyAdoptsMatchingDesktopIdentity", "DarwinLinkedApplicationsAreLaunchOnly",
      "DarwinPreflightAndInvalidArchivePreserveExistingApp"] : []),
    "ClaudeImportVerifiesBeforeSuccess", "ClaudeImportRejectedPickerIsNotSuccess", "Beta26RegistrationFailureDoesNotBlockLaunchOrRewriteConfig",
    "WaitingProbeCanTakeOver", "ToolDownloadRangeRecovery",
    "GUIInspectionErrorIsNotAnUninstallOrACleanUpdateCheck", "AppxAliasDenialReadsOnlyThisFailure",
    "WindowsRegistrationRequiresAnExplicitRetry", "WindowsUpdateRejectsAllStaleSourcesAndPreservesExistingInstall",
    "UpdateSelectionDoesNotTouchOtherComponentOrConfiguration", "UserLaunchCodexNeverSyncs", "UserLaunchSyncedClaudeIsLocal",
    "GatewayGetRecoversFromAttemptTimeout", "GatewayChecksTrackOnlyLatestSafeEndpointResults", "GatewayMutationsNeverRetryOrReplay", "DesktopRemoteSkillsCatalogAndInstall"]);
  run("diagnosis and recovery", process.execPath, ["node_modules/vitest/vitest.mjs", "run",
    "--minWorkers=1", "--maxWorkers=2", "src/lib/diagnostics.test.ts", "src/lib/install-feedback.test.ts", "src/lib/tool-versions.test.ts",
    "src/HomeLayout.test.tsx", "src/App.test.tsx", "src/Redesign.test.tsx"]);
  run("saved connections after engine exit", process.execPath, ["scripts/smoke-engine.mjs"]);
  run("offline release tests", process.execPath, ["--test", "--test-concurrency=1",
    "scripts/release-scripts.test.mjs", "scripts/release-safety.test.mjs"], repo);
  console.log("\n[pass] Local checks " + seconds(start) + ". Full native validation is separate.");
} catch (error) {
  console.error("[fail] " + error.message);
  process.exitCode = 1;
} finally {
  rmSync(root, { recursive: true, force: true, maxRetries: 3 });
}
