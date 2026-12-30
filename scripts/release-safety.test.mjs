import assert from "node:assert/strict";
import { execFileSync, spawnSync } from "node:child_process";
import { createHash, generateKeyPairSync, randomBytes, sign } from "node:crypto";
import { chmodSync, copyFileSync, existsSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { basename, delimiter, dirname, join } from "node:path";
import { test } from "node:test";
import { fileURLToPath } from "node:url";
import { compareVersions, verifyUpdater } from "./verify-client-dist.mjs";

const here = dirname(fileURLToPath(import.meta.url));
const version = "0.2.0-beta.27";
const sha = data => createHash("sha256").update(data).digest("hex");
const b64 = data => Buffer.from(data).toString("base64");
const unix = { skip: process.platform === "win32" && "Bash release job runs on Linux" };

function fixture(t) {
  const root = mkdtempSync(join(tmpdir(), "client-safety-"));
  t.after(() => rmSync(root, { recursive: true, force: true }));
  return root;
}

// Use a fresh throwaway key for each fixture. Nothing can sign a real release.
function signer() {
  const { publicKey, privateKey } = generateKeyPairSync("ed25519");
  const id = randomBytes(8);
  const bytes = Buffer.from(publicKey.export({ format: "jwk" }).x, "base64url");
  const key = b64("untrusted comment: fixture\n" + b64(Buffer.concat([Buffer.from("Ed"), id, bytes])) + "\n");
  function signature(data) {
    const sig = sign(null, createHash("blake2b512").update(data).digest(), privateKey);
    const packet = b64(Buffer.concat([Buffer.from("ED"), id, sig]));
    const comment = "timestamp:123\tfile:fixture\tversion:" + version;
    const auth = sign(null, Buffer.concat([sig, Buffer.from(comment)]), privateKey);
    return b64("untrusted comment: fixture\n" + packet + "\ntrusted comment: " + comment + "\n" + b64(auth) + "\n");
  }
  return { key, signature };
}

test("checks updater bytes, trusted comment, version and configured public key", async t => {
  const file = join(fixture(t), "app.exe");
  writeFileSync(file, "original");
  const { key, signature } = signer();
  const sig = signature("original");
  await verifyUpdater(file, sig, version, key);
  await assert.rejects(verifyUpdater(file, sig, version, signer().key), /key/);
  await assert.rejects(verifyUpdater(file, sig, "0.2.0-beta.28", key), /version/);
  await assert.rejects(verifyUpdater(file, b64(Buffer.from(sig, "base64").toString().replace("timestamp:123", "timestamp:124")), version, key), /comment/);
  writeFileSync(file, "changed");
  await assert.rejects(verifyUpdater(file, sig, version, key), /payload/);
});

test("orders numeric, stable and prerelease versions without lexical beta ordering", () => {
  const sequence = ["0.2.0-1", "0.2.0-beta", "0.2.0-beta.9", "0.2.0-beta.10", "0.2.0-rc.1", "0.2.0", "0.10.0", "1.0.0"];
  sequence.forEach((a, i) => sequence.forEach((b, j) => assert.equal(compareVersions(a, b), Math.sign(i - j))));
  for (const invalid of ["", "../x", "v1.2.3", "1.2.3-beta.03", "1.2.3\n"]) assert.throws(() => compareVersions(version, invalid));
});

// All URLs, credentials and storage are inert fixtures. The previous multipart
// path fails exactly as in production. Only conditional, single-object PUTs pass.
const mock = `#!/usr/bin/env node
const fs = require("node:fs"), path = require("node:path");
const args = process.argv.slice(2), env = process.env;
const value = flag => args[args.indexOf(flag)+1];
const file = key => path.join(env.HOME, "objects", key);
const record = event => fs.appendFileSync(path.join(env.HOME, "calls"),event+"\\n");
function fail(message) { console.error(message); process.exit(1); }
if (path.basename(process.argv[1]) === "curl") {
  const url = new URL(args.find(s => s.startsWith("https://")));
  const key = url.pathname.slice(1);
  record("GET "+key);
  if (url.hostname !== "jieshangai.com") fail("unexpected origin");
  if (/^(client-dist\\/)?downloads\\/jieshangai-(win|mac)-/.test(key)) {
    const name = path.basename(key).replace("jieshangai-", "jieshangai-"+env.VERSION+"-");
    const data = fs.readFileSync(file("client-dist/downloads/"+name));
    if (env.FAIL === "stale-alias" && key === "downloads/jieshangai-win-x64.exe") data[data.length-1] ^= 1;
    const range = args.includes("--range");
    fs.writeFileSync(value("-o"),range ? data.subarray(0,32) : data);
    process.stdout.write(range ? "206" : "200");
  } else fs.writeFileSync(value("-o"),env.FAIL === "cdn" ? "corrupt" : fs.readFileSync(file(key)));
} else {
  if (!args.includes("s3api")) fail("InvalidPart");
  if (env.AWS_MAX_ATTEMPTS !== "3" || env.AWS_REQUEST_CHECKSUM_CALCULATION !== "WHEN_REQUIRED") fail("missing retry settings");
  const op = value("s3api"), key = value("--key"), target = file(key);
  record(op+" "+key);
  if (env.FAIL === "denied") fail("(403)");
  if (op === "put-object") {
    if (env.FAIL === "upload" && key.endsWith("win-x64-offline.exe")) fail("upload interrupted");
    if (key.startsWith("client-dist/")) {
      if (key.endsWith("latest.json") && fs.existsSync(target)) {
        if (!args.includes("--if-match") || value("--if-match") !== '"previous"' || env.FAIL === "conflict") fail("(412)");
      } else if (!args.includes("--if-none-match") || value("--if-none-match") !== "*" || fs.existsSync(target)) fail("overwrite attempt");
    }
    fs.mkdirSync(path.dirname(target),{recursive:true});
    fs.copyFileSync(value("--body"),target);
    if(args.includes("--metadata"))fs.writeFileSync(target+".hash",value("--metadata").slice(7));
  } else if (!fs.existsSync(target)) fail("(404)");
  else if (op === "head-object") {
    console.log(JSON.stringify({Metadata:{sha256:env.FAIL === "metadata" ? "wrong" : fs.readFileSync(target+".hash","utf8")},ContentLength:fs.statSync(target).size}));
  } else if (op === "get-object") {
    fs.copyFileSync(target,args.at(-1));
    console.log(JSON.stringify({ETag:'"previous"'}));
  } else fail("unexpected operation");
}
`;
function sandbox(t) {
  const root = fixture(t);
  for (const name of ["aws", "curl"]) {
    writeFileSync(join(root, name), mock);
    chmodSync(join(root, name), 0o700);
  }
  const env = {
    PATH: root + delimiter + process.env.PATH, HOME: root, VERSION: version, GITHUB_STEP_SUMMARY: join(root, "summary"),
    AWS_ACCESS_KEY_ID: "fixture", AWS_SECRET_ACCESS_KEY: "fixture", MIRROR_S3_BUCKET: "fixture", MIRROR_S3_ENDPOINT: "https://fixture.invalid",
  };
  return { root, env };
}

function stagedRelease(t) {
  const { root, env } = sandbox(t);
  const { key, signature } = signer();
  const conf = join(root, "client/desktop/src-tauri");
  mkdirSync(conf, { recursive: true });
  writeFileSync(join(conf, "tauri.conf.json"), JSON.stringify({ plugins: { updater: { pubkey: key } } }));
  mkdirSync(join(root, "scripts"));
  for (const file of ["verify-client-dist.mjs", "bump-client-version.mjs", "upload-client-dist-r2.sh", "publish-client-dist.mjs"]) {
    copyFileSync(join(here, file), join(root, "scripts", file));
  }
  for (const platform of ["mac-arm64", "mac-x64", "win-arm64", "win-x64"]) {
    const mac = platform.startsWith("mac");
    const name = "jieshangai-" + version + "-" + platform;
    const sources = mac ? [".dmg", ".app.tar.gz"] : [".exe", "-update.exe"];
    for (const ext of sources) {
      const file = join(root, "artifacts", platform, name + ext);
      mkdirSync(dirname(file), { recursive: true });
      const data = name + ext + " payload with at least 32 bytes";
      writeFileSync(file, data);
      if (ext !== ".dmg") writeFileSync(file+".sig", signature(data));
      if (ext === ".exe" || ext === ".dmg") {
        writeFileSync(join(dirname(file), "SHA256SUMS.txt"), sha(data) + "  " + basename(file) + "\n");
      }
    }
  }
  const assemble = () => execFileSync(process.execPath, ["scripts/publish-client-dist.mjs", "--in", "artifacts",
    "--out", "client-dist", "--version", version, "--verify-signatures"], { cwd: root, env, stdio: "pipe" });
  assemble();
  const latest = join(root, "objects/client-dist/updates/stable/latest.json");
  mkdirSync(dirname(latest), { recursive: true });
  const run = (fail, ...args) => spawnSync("bash", ["scripts/upload-client-dist-r2.sh", ...args],
    { cwd: root, env: { ...env, FAIL: fail }, encoding: "utf8", timeout: 60_000 });
  return { root, run, latest, assemble };
}

test("the local preflight rejects corrupt files without any remote call or publication", unix, t => {
  const { root, run, assemble } = stagedRelease(t);
  const clean = run("", "--check-only");
  assert.equal(clean.status, 0, clean.stderr);
  const manifest = join(root, "client-dist/updates/stable/latest.json");
  const original = readFileSync(manifest, "utf8");
  for (const field of ["signature", "url"]) {
    const bad = JSON.parse(original);
    const windows = bad.platforms["windows-x86_64"];
    windows[field] = field === "url" ? windows.url.replace("jieshangai.com", "fixture.invalid") : "replaced";
    writeFileSync(manifest, JSON.stringify(bad));
    assert.notEqual(run("", "--check-only").status, 0, "accepted invalid " + field);
  }
  writeFileSync(manifest, original);
  writeFileSync(join(root, "client-dist/downloads/jieshangai-" + version + "-mac-x64.dmg"), "changed");
  assert.match(run("").stderr, /inventory mismatch/);
  writeFileSync(join(root, "artifacts/win-x64/jieshangai-" + version + "-win-x64.exe"), "changed");
  assert.throws(assemble, /payload signature/);
  assert.equal(existsSync(join(root, "calls")), false);
});

test("collector checks catch a damaged DMG and renamed Windows downloads cannot bypass the signed updater", unix, t => {
  const { root, run, assemble } = stagedRelease(t);
  const dmg = join(root, "artifacts/mac-arm64/jieshangai-" + version + "-mac-arm64.dmg");
  writeFileSync(dmg, "changed in transfer");
  assert.throws(assemble, /collector checksum/i);
  const name = "downloads/jieshangai-" + version + "-win-x64.exe";
  const sums = join(root, "client-dist/SHA256SUMS.txt");
  writeFileSync(join(root, "client-dist", name), "replaced");
  writeFileSync(sums, readFileSync(sums, "utf8").split("\n").map(line =>
    line.endsWith("  " + name) ? sha("replaced") + "  " + name : line).join("\n"));
  assert.match(run("", "--check-only").stderr, /signed Windows update/i);
  assert.equal(existsSync(join(root, "calls")), false);
});

test("preflight failure never activates a release, retries reuse good objects, all twelve aliases are checked", unix, t => {
  const { root, run, latest } = stagedRelease(t);
  const old = JSON.stringify({ version: "0.2.0-beta.26" });
  writeFileSync(latest, JSON.stringify({ version: "0.2.0-beta.28" }));
  assert.match(run("").stderr, /newer live/);
  writeFileSync(latest, old);
  for (const [fault, message] of [["denied", /403/], ["cdn", /FAILED|mismatch/i], ["upload", /upload interrupted/], ["conflict", /412/]]) {
    const failed = run(fault);
    assert.notEqual(failed.status, 0);
    assert.match(failed.stderr + failed.stdout, message);
    assert.equal(readFileSync(latest, "utf8"), old);
  }
  const result = run("");
  assert.equal(result.status, 0, result.stderr);
  assert.equal(JSON.parse(readFileSync(latest)).version, version);
  const calls = readFileSync(join(root, "calls"), "utf8").split("\n");
  assert.equal(calls.filter(s => s === "put-object client-dist/downloads/jieshangai-" + version + "-win-x64.exe").length, 1);
  const aliases = calls.filter(s => /^GET (client-dist\/)?downloads\/jieshangai-(win|mac)-/.test(s));
  assert.equal(new Set(aliases).size, 12);
  assert.equal(aliases.length, 24);
});

test("a same-size stale alias with matching prefix fails verification and reports live activation", unix, t => {
  const { root, run, latest } = stagedRelease(t);
  const result = run("stale-alias");
  assert.notEqual(result.status, 0, "a stale installer was accepted");
  assert.equal(JSON.parse(readFileSync(latest)).version, version);
  assert.match(result.stderr + result.stdout, /downloads\/jieshangai-win-x64\.exe.*mismatch/);
  assert.match(readFileSync(join(root, "summary"), "utf8"), /already activated.*verification failed/i);
});

test("mirror uploads use a bounded PUT, verify storage, and stop on state read errors", unix, t => {
  const { root, env } = sandbox(t);
  const file = join(root, "desktop.msix");
  writeFileSync(file, "content");
  const check = `
    import { readRemoteState, putMirrorPackage } from "./sync-gui-mirrors.mjs";
    const config = { prefix: "gui", bucket: "fixture", endpoint: "https://fixture.invalid" };
    readRemoteState(config, process.env.HOME);
    await putMirrorPackage(config, { localFile: process.argv[1], objectKey: "gui/codex/win-x64.msix",
      verified: { size: 7, sha256: "${sha("content")}" } });
  `;
  const run = fail => spawnSync(process.execPath, ["--input-type=module", "-e", check, file], { cwd: here, env: { ...env, FAIL: fail }, encoding: "utf8" });
  assert.notEqual(run("denied").status, 0);
  assert.doesNotMatch(readFileSync(join(root, "calls"), "utf8"), /put-object/);
  writeFileSync(file, "changed");
  assert.match(run("").stderr, /changed before upload/);
  assert.doesNotMatch(readFileSync(join(root, "calls"), "utf8"), /put-object/);
  writeFileSync(file, "content");
  assert.match(run("metadata").stderr, /metadata mismatch/);
  const result = run("");
  assert.equal(result.status, 0, result.stderr);
});

test("reuse is restricted to a successful, complete push of the exact same commit in the same repo", async () => {
  const { findBuild } = await import("./desktop-build-source.mjs");
  const repo = { full_name: "Cuzblind/jieshangswitch", id: 11 };
  const tag = "client-v" + version;
  const env = {
    GITHUB_REPOSITORY: repo.full_name, GITHUB_SHA: "a".repeat(40), GITHUB_REF: "refs/tags/" + tag,
    GITHUB_EVENT_NAME: "push", GITHUB_RUN_ID: "42", GITHUB_RUN_ATTEMPT: "1",
  };
  const run = {
    id: 41, path: ".github/workflows/desktop.yml", event: "push", status: "completed", conclusion: "success",
    run_attempt: 1, head_sha: env.GITHUB_SHA, head_branch: "main", repository: repo, head_repository: repo,
  };
  const artifacts = ["win-x64", "win-arm64", "mac-arm64", "mac-x64"].map((suffix, i) => ({
    name: "jieshangai-" + suffix, id: 100 + i, digest: "sha256:" + "1".repeat(64), expired: false,
    expires_at: new Date(Date.now() + 86400_000).toISOString(), size_in_bytes: 1024,
    workflow_run: { ...run, repository_id: 11, head_repository_id: 11 },
  }));
  const check = (context = {}, changes = {}, files = artifacts) => findBuild({ ...env, ...context }, version,
    async path => path.includes("/artifacts") ? { artifacts: files } : { workflow_runs: [{ ...run, ...changes }] });
  const expected = { id: 41, ids: [100, 101, 102, 103] };
  assert.deepEqual(await check(), expected);
  assert.deepEqual(await check({ GITHUB_REF: "refs/heads/main" }, { head_branch: tag },
    artifacts.map(a => ({ ...a, workflow_run: { ...a.workflow_run, head_branch: tag } }))), expected);
  for (const bad of [{ GITHUB_REF: "refs/heads/feature" }, { GITHUB_RUN_ATTEMPT: "2" },
    { GITHUB_EVENT_NAME: "pull_request" }, { GITHUB_EVENT_NAME: "workflow_dispatch" },
    { GITHUB_REPOSITORY: "fork/jieshangswitch" }, { GITHUB_RUN_ID: "41" }]) {
    assert.equal(await check(bad), undefined);
  }
  for (const bad of [{ run_attempt: 2 }, { head_branch: "stage" }, { head_sha: "0".repeat(40) }, { head_repository: {} },
    { conclusion: "failure" }, { status: "in_progress" }, { event: "pull_request" }, { path: "another.yml" }]) {
    assert.equal(await check({}, bad), undefined);
  }
  for (const bad of [{ digest: "" }, { expired: true }, { expires_at: "" }, { workflow_run: {} }, { size_in_bytes: 0 },
    { workflow_run: { ...artifacts[0].workflow_run, head_repository_id: 12 } }]) {
    assert.equal(await check({}, {}, [{ ...artifacts[0], ...bad }, ...artifacts.slice(1)]), undefined);
  }
  assert.equal(await check({}, {}, artifacts.slice(1)), undefined);
  assert.equal(await check({}, {}, [...artifacts, artifacts[0]]), undefined);
});

test("desktop workflow keeps native coverage and requires completed assembly before production", () => {
  const workflow = readFileSync(join(here, "../.github/workflows/desktop.yml"), "utf8");
  const group = /^  ARM_RUNTIME_GROUP: '([^']+)'/m.exec(workflow)?.[1];
  assert.ok(group);
  const filter = new RegExp(group);
  assert.ok(filter.test("TestDesktopLaunch"));
  assert.ok(!filter.test("TestWindowsVersionProbeWithBatchLauncher"));
  assert.match(workflow, /go test .* -run "\$ARM_RUNTIME_GROUP" \.\/\.\.\./);
  assert.match(workflow, /aarch64-pc-windows-msvc" \]\]; then\s+extra=\(-skip "\$ARM_RUNTIME_GROUP"\)/);
  assert.match(workflow, /go test .* "\$\{extra\[@\]\}" \.\/\.\.\./);
  assert.match(workflow, /needs\.desktop\.result == 'success' && needs\.windows-arm-runtime\.result == 'success'/);
  assert.match(workflow, /needs\.renderer\.outputs\.source != '' && needs\.renderer\.outputs\.ids != ''/);
  assert.match(workflow, /artifact-ids: \$\{\{ needs\.renderer\.outputs\.ids \}\}/);
  const publish = workflow.split("\n  publish:\n")[1];
  assert.match(publish, /needs\.package-release\.result == 'success'/);
  assert.match(publish, /inputs\.publish_to_server == true \|\| \(github\.event_name == 'push' && github\.ref_type == 'tag'\)/);
  assert.match(workflow, /scripts\/upload-client-dist-r2\.sh --check-only/);
});

test("production accepts a same-revision tag or approved manual build only after successful assembly", unix, t => {
  const { root, env } = sandbox(t);
  const workflow = readFileSync(join(here, "../.github/workflows/publish-desktop-r2.yml"), "utf8");
  const shell = workflow.split("        run: |\n")[1].split("\n      - uses:")[0];
  const repo = "owner/client";
  const sha = "d".repeat(40);
  const run = { repository: { full_name: repo }, head_repository: { full_name: repo },
    head_sha: sha, path: ".github/workflows/desktop.yml", head_branch: "client-v" + version, event: "push" };
  const gh = join(root, "gh");
  writeFileSync(gh, '#!/bin/sh\ncase "$2" in */jobs*) echo "$JOBS";; *) echo "$RUN";; esac\n');
  chmodSync(gh, 0o700);
  mkdirSync(join(root, "client/desktop"), { recursive: true });
  writeFileSync(join(root, "client/desktop/package.json"), JSON.stringify({ version }));
  function check(fields, result = "success", id = "123") {
    return spawnSync("bash", ["-c", shell], { cwd: root, encoding: "utf8", env: { ...env,
      GITHUB_OUTPUT: join(root, "output"), GITHUB_REPOSITORY: repo, SOURCE_RUN: id, GITHUB_SHA: sha, GITHUB_RUN_ID: "234",
      RUN: JSON.stringify({ ...run, ...fields }), JOBS: JSON.stringify({ jobs: [{ name: "package-release", conclusion: result }] }),
    } }).status;
  }
  assert.equal(check({}), 0);
  assert.equal(check({ event: "workflow_dispatch", head_branch: "main" }), 0);
  for (const bad of [{ head_sha: "e".repeat(40) }, { head_repository: {} }, { event: "pull_request" }, { path: "unknown.yml" },
    { head_branch: "main" }, { head_branch: "client-v0.2.0-beta.26" }]) assert.notEqual(check(bad), 0);
  assert.notEqual(check({}, "failure"), 0);
  assert.notEqual(check({}, "success", "123/bad"), 0);
});
