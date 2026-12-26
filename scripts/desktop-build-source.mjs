#!/usr/bin/env node
// The second push (main + release tag in either order) can consume the
// first one's immutable installers. PRs, dispatches and retries build fresh.
import { appendFileSync, existsSync, readFileSync, realpathSync } from "node:fs";
import { fileURLToPath } from "node:url";

const names = ["jieshangai-win-x64", "jieshangai-win-arm64", "jieshangai-mac-arm64", "jieshangai-mac-x64"];

export function matchingBuild(run, { repo, sha, source, runId }) {
  return Number.isSafeInteger(run?.id) && run.id > 0 && String(run.id) !== String(runId) &&
    run.repository?.full_name === repo && run.head_repository?.full_name === repo &&
    run.event === "push" && run.path === ".github/workflows/desktop.yml" &&
    run.head_sha === sha && run.head_branch === source && run.run_attempt === 1 &&
    run.status === "completed" && run.conclusion === "success";
}

export function completeArtifacts(artifacts, run, now = Date.now()) {
  if (!Array.isArray(artifacts)) return;
  const ids = [];
  for (const name of names) {
    const matches = artifacts.filter(a => a.name === name);
    if (matches.length !== 1) return;
    const [a] = matches;
    const w = a.workflow_run;
    if (a.expired !== false || !(Date.parse(a.expires_at) > now + 30 * 60_000) || !(a.size_in_bytes > 0) ||
        !Number.isSafeInteger(a.id) || a.id < 1 || !/^sha256:[a-f0-9]{64}$/.test(a.digest) ||
        w?.id !== run.id || w.head_sha !== run.head_sha || w.head_branch !== run.head_branch ||
        !w.repository_id || w.repository_id !== w.head_repository_id || w.repository_id !== run.repository.id) return;
    ids.push(a.id);
  }
  return new Set(ids).size === names.length ? ids : undefined;
}

export async function findBuild(env, version, get) {
  const repo = env.GITHUB_REPOSITORY, sha = env.GITHUB_SHA;
  if (repo !== "Cuzblind/jieshangswitch" || env.GITHUB_EVENT_NAME !== "push" ||
      env.GITHUB_RUN_ATTEMPT !== "1" || !/^[0-9a-f]{40}$/.test(sha)) return;
  const tag = "client-v" + version;
  const source = env.GITHUB_REF === "refs/heads/main" ? tag : env.GITHUB_REF === "refs/tags/" + tag ? "main" : "";
  if (!source) return;
  const runs = await get("workflows/desktop.yml/runs?event=push&status=success&head_sha=" + sha);
  for (const run of runs.workflow_runs ?? []) {
    if (!matchingBuild(run, { repo, sha, source, runId: env.GITHUB_RUN_ID })) continue;
    const { artifacts } = await get("runs/" + run.id + "/artifacts");
    const ids = completeArtifacts(artifacts, run);
    if (ids) return { id: run.id, ids };
  }
}

if (import.meta.main ?? (process.argv[1] && existsSync(process.argv[1]) && realpathSync(process.argv[1]) === fileURLToPath(import.meta.url))) {
  const env = process.env;
  const version = JSON.parse(readFileSync("client/desktop/package.json", "utf8")).version;
  const get = async path => {
    const response = await fetch("https://api.github.com/repos/Cuzblind/jieshangswitch/actions/" + path, {
      headers: { Authorization: "Bearer " + env.GITHUB_TOKEN, Accept: "application/vnd.github+json" },
      redirect: "error", signal: AbortSignal.timeout(10_000),
    });
    if (!response.ok) throw new Error("Cannot check build metadata");
    return response.json();
  };
  const build = await findBuild(env, version, get).catch(() => {
    console.warn("::warning::Build history unavailable. Running all native builds.");
  });
  if (build) {
    appendFileSync(env.GITHUB_OUTPUT, "source=" + build.id + "\nids=" + build.ids.join(",") + "\n");
    appendFileSync(env.GITHUB_STEP_SUMMARY, "Using four installers from [the successful build of this exact commit](https://github.com/Cuzblind/jieshangswitch/actions/runs/" + build.id + ").\n");
  }
}
