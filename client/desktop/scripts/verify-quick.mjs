// Daily, local feedback. No dependency installation, account access, signing
// credentials, real user profiles, remote workflows, or release commands.
import { execFileSync, spawn } from "node:child_process";
import { mkdtempSync, rmSync } from "node:fs";
import { availableParallelism, tmpdir } from "node:os";
import { dirname, join, resolve } from "node:path";
import { fileURLToPath } from "node:url";

const desktop = resolve(dirname(fileURLToPath(import.meta.url)), "..");
const repo = resolve(desktop, "../..");
const start = performance.now();
const seconds = at => ((performance.now() - at) / 1000).toFixed(1) + "s";
const go = JSON.parse(execFileSync("go", ["env", "-json", "GOCACHE", "GOMODCACHE", "GOPATH"], { encoding: "utf8" }));
const root = mkdtempSync(join(tmpdir(), "jieshangai-verify-"));
const env = { ...process.env, ...go, GOPROXY: "off", GOMAXPROCS: "2", GOWORK: "off", GOFLAGS: "-p=2",
  POWERSHELL_TELEMETRY_OPTOUT: "1", POWERSHELL_UPDATECHECK: "Off" };
for (const name of Object.keys(env)) {
  if (/^(AWS_|TAURI_SIGNING_|MIRROR_|GITHUB_TOKEN$|GH_TOKEN$|ANTHROPIC_|OPENAI_|CODEX_|CLAUDE_|JIESHANGAI_|RELAY_(?!HOME$))/i.test(name)) delete env[name];
}

// Independent jobs never share a simulated home, even when run together.
function isolatedEnv() {
  const home = mkdtempSync(join(root, "job-"));
  return {
    ...env, HOME: home, USERPROFILE: home, RELAY_HOME: home,
    APPDATA: join(home, "roaming"), LOCALAPPDATA: join(home, "local"),
    XDG_CONFIG_HOME: join(home, "config"), XDG_DATA_HOME: join(home, "data"), XDG_CACHE_HOME: join(home, "cache"),
  };
}

async function run(label, command, args, cwd = desktop, capture = false) {
  console.log("\n[verify] " + label);
  const at = performance.now();
  const output = await new Promise((resolve, reject) => {
    const child = spawn(command, args, { cwd, env: isolatedEnv(), stdio: ["ignore", capture ? "pipe" : "inherit", "inherit"] });
    const chunks = [];
    let size = 0;
    child.stdout?.on("data", chunk => {
      size += chunk.length;
      if (size > 16 * 1024 * 1024) child.kill();
      else chunks.push(chunk);
    });
    child.once("error", reject);
    child.once("close", (code, signal) => {
      const stdout = Buffer.concat(chunks).toString("utf8");
      if (code === 0 && size <= 16 * 1024 * 1024) return resolve(stdout);
      if (stdout) process.stderr.write(stdout);
      reject(new Error(label + " failed (" + (signal ?? code) + ")"));
    });
  });
  console.log("[pass] " + label + " " + seconds(at));
  return output;
}

// Two bounded lanes on larger machines. Join both, even on failure, before
// deleting the fixtures. Keep the single-job path on small CI runners.
async function together(first, second) {
  if (availableParallelism() < 4) {
    await first();
    await second();
    return;
  }
  const results = await Promise.allSettled([first(), second()]);
  const failed = results.filter(result => result.status === "rejected");
  if (failed.length) throw new Error(failed.map(result => result.reason.message).join("\n"));
}

async function checkGo(module, cases) {
  const output = await run(module, "go", ["test", "-json", "-count=1", "-timeout=5m", "-run", "^Test(" + cases.join("|") + ")$", "."],
    join(repo, "client", module), true);
  // Go exits successfully when a renamed test no longer matches -run.
  const passed = new Set(output.trim().split(/\r?\n/).map(line => JSON.parse(line))
    .filter(event => event.Action === "pass").map(event => event.Test));
  const missing = cases.filter(name => !passed.has("Test" + name));
  if (missing.length) throw new Error(module + " missing or skipped tests: " + missing.join(", "));
  console.log("[verify] " + cases.length + " required " + module + " tests ran");
}

try {
  await run("version", process.execPath, ["scripts/bump-client-version.mjs", "--check"], repo);
  await run("source", process.execPath, ["scripts/verify-source.mjs"]);
  await run("contract", process.execPath, ["scripts/verify-contract.mjs"]);
  await run("types", process.execPath, ["node_modules/typescript/bin/tsc", "--noEmit"]);
  await together(
    () => checkGo("core", [
      "AtomicWritePreservesModeAndCleansFailedTemporaryFile", "ConcurrentConfigWritesKeepBothBackups",
      "ClaudeCredentialWriteUsesPrivateMode", "RestoreRejectsUnsafeManifestBeforeMutation", "FallbackRestorePreservesNativeClaudeCredentials",
      "ClaudeResyncKeepsUserEditsRecoverable", "OnlyOwnedTerminalCredentialRemovedOnRestore",
    ]),
    () => checkGo("runtime", [
      "FailedDesktopProbeSharedButManualRecheckIsFresh", "ForcedCLIProbesShareOneVerification",
      "CLIUnknownDoesNotTriggerDownloads", "CLIProbeUnknownBlocksOnlyUnconfirmedComponents",
      "CLIReceiptCannotClearFailedLiveCheck", "CLIUnreadableReceiptIsNotAnUninstall", "CLICheckErrorStopsStaleCommandsAndRemoteLookup",
      "CLIUnconfirmedInstallKeepsPreviousPath",
      ...(process.platform === "win32"
        ? ["WindowsVersionProbeWithBatchLauncher", "CmdFallbackUsesOnlyVerifiedProgramAndCurrentCredential",
           "PrivateOnboardingKeepsProfileAndWindowsAppsDACL", "CodexPreservesProfileAndFileDACL"]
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
      "GatewayGetRecoversFromAttemptTimeout", "GatewayChecksTrackOnlyLatestSafeEndpointResults", "GatewayMutationsNeverRetryOrReplay",
      "DesktopRemoteSkillsCatalogAndInstall",
      "CatalogPermissionIsIndependentOfBalanceOrder", "DesktopFailedAuthorizationSwitchCannotReuseOldAccount",
      "DesktopMissingAuthDirectoryCannotReviveOldLogin",
      "UncertainClaimReturnsToWebAndNeverReplaysTicket", "RetryWriteNeverClaimsOrInstallsAgain",
      "ChatApprovalBindsOneSendToCurrentPayerAndModel", "StoreLocalFailureDoesNotBlockOtherAppOrSurviveRestart",
      "SkillRestorePreservesEditsAcrossAssistants", "SkillBothCopiesEditedPreservesBoth", "MCPBlankSecretsStayWithOriginalDestination",
      "SkillMetadataCannotReplaceUserDirectoriesOrFollowLinks",
      "DesktopMCPDetailDoesNotReplaceSnapshotOrExposeCredentials", "CodexManualMCPChangesSurviveOtherActionsAndRestore",
      "ChildProcessesDoNotInheritStaleLaunchCredentials", "ClaimWithoutLoginOnlyKeepsAuthorizationForOwnTicket",
      "ManualCheckReconcilesModelAndAccountPermission", "BalanceDenialsRespectNewerPermissionChecks",
      "ConcurrentMirrorIndexReadersShareOneRequest", "RemoteMSIXVersionRevalidatesStrongETagAndIdentity",
      "RemoteMSIXVersionSkipsStalePrimaryMirror", "RemoteMSIXRejectsChangedManifestRange", "RemoteMSIXDropsStaleValidator",
    ]),
  );
  await together(
    async () => {
      await run("diagnosis and recovery", process.execPath, ["node_modules/vitest/vitest.mjs", "run",
        "src/lib/diagnostics.test.ts", "src/lib/install-feedback.test.ts", "src/lib/tool-versions.test.ts",
        "src/HomeLayout.test.tsx", "src/App.test.tsx", "src/Redesign.test.tsx", "src/PromptsPage.test.tsx", "src/McpPanel.test.tsx"]);
      await run("saved connections after engine exit", process.execPath, ["scripts/smoke-engine.mjs"]);
    },
    () => run("offline release tests", process.execPath, ["--test", "--test-concurrency=1",
      "scripts/release-scripts.test.mjs", "scripts/release-safety.test.mjs"], repo),
  );
  console.log("\n[pass] Local checks " + seconds(start) + ". Full native validation is separate.");
} catch (error) {
  console.error("[fail] " + error.message);
  process.exitCode = 1;
} finally {
  rmSync(root, { recursive: true, force: true, maxRetries: 3 });
}
