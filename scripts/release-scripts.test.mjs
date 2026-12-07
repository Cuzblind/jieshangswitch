import assert from "node:assert/strict";
import { execFileSync, spawnSync } from "node:child_process";
import { createHash } from "node:crypto";
import { mkdtempSync, mkdirSync, readFileSync, readdirSync, rmSync, symlinkSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { dirname, join } from "node:path";
import { test } from "node:test";
import { fileURLToPath } from "node:url";
import { checkVersions, normalizeVersion, prepareVersionBump } from "./bump-client-version.mjs";
import { buildManifest, selectArtifacts } from "./publish-client-dist.mjs";
import { assertAllowedURL, buildMirrorManifest, downloadAndVerify, fetchWithRedirects } from "./sync-gui-mirrors.mjs";

const version = "0.2.0-beta.20";
const origin = "https://jieshangai.com";
const publishedAt = "2026-12-07T00:00:00.000Z";
const scriptPath = name => fileURLToPath(new URL(`./${name}.mjs`, import.meta.url));
const publishScript = scriptPath("publish-client-dist");
const sha256 = data => createHash("sha256").update(data).digest("hex");

function tempRoot(t) {
  const root = mkdtempSync(join(tmpdir(), "desktop-release-test-"));
  t.after(() => rmSync(root, { recursive: true, force: true }));
  return root;
}

function fixture(root, relative, content) {
  const file = join(root, relative);
  mkdirSync(dirname(file), { recursive: true });
  writeFileSync(file, content);
  return file;
}

function collected(root, os, arch, platform, { light = false, metadataVersion = version } = {}) {
  const name = `jieshangai-${os}-${arch}`;
  const installer = `${name}${os === "win" ? ".exe" : ".dmg"}`;
  const payload = os === "mac" ? `${name}.app.tar.gz` : light ? `${name}-update.exe` : installer;
  const signature = `tauri-signature-${platform}`;
  fixture(root, join(platform, installer), "full installer bytes");
  if (light) fixture(root, join(platform, `${installer}.sig`), `full-signature-${platform}\n`);
  fixture(root, join(platform, payload), `updater bytes for ${platform}`);
  fixture(root, join(platform, `${payload}.sig`), `${signature}\n`);
  fixture(root, join(platform, "latest.fragment.json"), JSON.stringify({
    version: metadataVersion,
    platforms: { [platform]: { url: `${origin}/${metadataVersion}/${payload}`, signature } },
  }));
  return { payload, signature };
}

test("rejects duplicate installers even if one candidate is empty", t => {
  const root = tempRoot(t);
  collected(root, "mac", "arm64", "darwin-aarch64");
  fixture(root, "duplicate/jieshangai-mac-arm64.dmg", "");
  assert.throws(() => selectArtifacts(root, version, { allowPartial: true }),
    /Duplicate darwin-aarch64 installer: .*\.dmg, .*\.dmg/);
});

test("rejects duplicate updater and lightweight payloads for the same target", t => {
  const root = tempRoot(t);
  collected(root, "mac", "arm64", "darwin-aarch64");
  fixture(root, "duplicate/jieshangai-mac-arm64.app.tar.gz", "extra payload");
  assert.throws(() => selectArtifacts(root, version, { allowPartial: true }), /Duplicate darwin-aarch64 updater/);
  const winRoot = join(root, "windows");
  collected(winRoot, "win", "x64", "windows-x86_64", { light: true });
  fixture(winRoot, "duplicate/jieshangai-win-x64-update.exe", "extra payload");
  assert.throws(() => selectArtifacts(winRoot, version, { allowPartial: true }), /Duplicate windows-x86_64 lightweight updater/);
});

test("requires exact filename and collector metadata versions", t => {
  const root = tempRoot(t);
  collected(root, "mac", "arm64", "darwin-aarch64", { metadataVersion: `${version}0` });
  assert.throws(() => selectArtifacts(root, version, { allowPartial: true }),
    /Version mismatch in .*latest\.fragment\.json: found 0\.2\.0-beta\.200, expected 0\.2\.0-beta\.20/);

  const raw = join(root, "raw");
  fixture(raw, `aarch64-apple-darwin/JieshangAI_${version}_aarch64.dmg`, "installer");
  const stale = `aarch64-apple-darwin/JieshangAI_${version}0.app.tar.gz`;
  fixture(raw, stale, "updater");
  fixture(raw, `${stale}.sig`, "signature");
  assert.throws(() => selectArtifacts(raw, version, { allowPartial: true }),
    /Version mismatch in .*\.app\.tar\.gz: found 0\.2\.0-beta\.200, expected 0\.2\.0-beta\.20/);

  const versionless = join(root, "versionless");
  fixture(versionless, "jieshangai-win-x64.exe", "installer");
  assert.throws(() => selectArtifacts(versionless, version, { allowPartial: true }), /Missing version in filename or metadata/);
});

test("accepts a versioned raw installer and updater without collector metadata", t => {
  const root = tempRoot(t);
  fixture(root, `JieshangAI_${version}_x64-setup.exe`, "signed installer");
  fixture(root, `JieshangAI_${version}_x64-setup.exe.sig`, "raw signature");
  const release = selectArtifacts(root, version, { allowPartial: true });
  assert.equal(release.updaters.length, 1);
  assert.equal(release.updaters[0].spec.key, "windows-x86_64");
  assert.equal(release.updaters[0].signature, "raw signature");
  assert.throws(() => selectArtifacts(root, version), /Incomplete release artifacts/);
});

test("reads the version of an unversioned raw macOS updater from its app Info.plist", t => {
  const root = tempRoot(t);
  const raw = join(root, "raw");
  const app = "接上AI.app";
  const payload = join("aarch64-apple-darwin", `${app}.tar.gz`);
  const appDir = join(root, "staging");
  const archive = join(raw, payload);
  fixture(raw, `aarch64-apple-darwin/接上AI_${version}_aarch64.dmg`, "installer");
  fixture(raw, `${payload}.sig`, "raw signature");
  function pack(plist) {
    fixture(appDir, `${app}/Contents/Info.plist`, `<?xml version="1.0" encoding="UTF-8"?><plist version="1.0"><dict>${plist}</dict></plist>`);
    execFileSync("tar", ["-czf", archive, "-C", appDir, app]);
  }
  pack(`<key>CFBundleVersion</key><string>1</string>
        <key>CFBundleShortVersionString</key>\n<string>${version}</string>`);
  const { updaters } = selectArtifacts(raw, version, { allowPartial: true });
  assert.equal(updaters.length, 1);
  assert.equal(updaters[0].src, archive);
  assert.equal(updaters[0].spec.key, "darwin-aarch64");

  pack(`<key>CFBundleShortVersionString</key><string>${version}0</string>`);
  assert.throws(() => selectArtifacts(raw, version, { allowPartial: true }),
    /Version mismatch in .*Info\.plist: found 0\.2\.0-beta\.200, expected 0\.2\.0-beta\.20/);
  pack("<key>CFBundleVersion</key><string>1</string>");
  assert.throws(() => selectArtifacts(raw, version, { allowPartial: true }), /expected one CFBundleShortVersionString/);
});

test("partial publish skips an unsigned updater when another platform is signed", t => {
  const root = tempRoot(t);
  const input = join(root, "input");
  const output = join(root, "output");
  const mac = collected(input, "mac", "arm64", "darwin-aarch64");
  const win = collected(input, "win", "x64", "windows-x86_64", { light: true });
  rmSync(join(input, "darwin-aarch64", `${mac.payload}.sig`));

  assert.throws(() => selectArtifacts(input, version), /missing updater: darwin-aarch64 \(missing signature/);
  execFileSync(process.execPath, [publishScript, "--version", version, "--in", input, "--out", output, "--allow-partial"]);
  const updates = join(output, "updates/stable");
  const manifest = JSON.parse(readFileSync(join(updates, "latest.json"), "utf8"));
  assert.deepEqual(Object.keys(manifest.platforms), ["windows-x86_64"]);
  assert.equal(manifest.platforms["windows-x86_64"].signature, win.signature);
  assert.ok(readdirSync(updates).every(file => !file.includes("darwin")));
  rmSync(join(input, "windows-x86_64", `${win.payload}.sig`));
  assert.throws(() => selectArtifacts(input, version, { allowPartial: true }), /Incomplete release artifacts/);
});

test("rejects missing or blank signatures, mismatched metadata and zero-byte payloads", t => {
  const root = tempRoot(t);
  const platform = "darwin-aarch64";
  const { payload, signature } = collected(root, "mac", "arm64", platform);
  const payloadPath = join(platform, payload);
  const sig = `${payloadPath}.sig`;
  const select = () => selectArtifacts(root, version, { allowPartial: true });

  rmSync(join(root, sig));
  assert.throws(select, /missing signature/);
  fixture(root, sig, " \n\t");
  assert.throws(select, /Empty signature/);
  fixture(root, sig, "different signature");
  assert.throws(select, /Signature mismatch/);

  fixture(root, sig, signature);
  fixture(root, join(platform, "latest.fragment.json"), JSON.stringify({
    version,
    platforms: { [platform]: { signature, url: `${origin}/wrong.app.tar.gz` } },
  }));
  assert.throws(select, /Payload filename mismatch/);
  fixture(root, payloadPath, "");
  assert.throws(select, /Empty or invalid payload/);
});

test("generates all four manifest entries, lightweight downloads and SHA-256 inventory", t => {
  const root = tempRoot(t);
  const input = join(root, "artifacts");
  const output = join(root, "out");
  const macArm = collected(input, "mac", "arm64", "darwin-aarch64");
  const macX64 = collected(input, "mac", "x64", "darwin-x86_64");
  const signatureFixtures = new Map([
    ["darwin-aarch64", { bytes: Buffer.from(macArm.signature), payload: macArm.payload }],
    ["darwin-x86_64", { bytes: Buffer.from(` ${macX64.signature}\r\n`), payload: macX64.payload }],
  ]);
  for (const [platform, { bytes, payload }] of signatureFixtures) {
    fixture(input, join(platform, `${payload}.sig`), bytes);
  }
  collected(input, "win", "x64", "windows-x86_64", { light: true });
  collected(input, "win", "arm64", "windows-aarch64");

  const staged = selectArtifacts(input, version);
  const expected = buildManifest({ ...staged, version, origin, notes: "Smoke release", publishedAt });
  assert.deepEqual(expected, {
    version,
    notes: "Smoke release",
    pub_date: publishedAt,
    platforms: {
      "darwin-aarch64": { signature: "tauri-signature-darwin-aarch64", url: `${origin}/client-dist/updates/stable/jieshangai-${version}-darwin-aarch64.app.tar.gz` },
      "darwin-x86_64": { signature: "tauri-signature-darwin-x86_64", url: `${origin}/client-dist/updates/stable/jieshangai-${version}-darwin-x86_64.app.tar.gz` },
      "windows-x86_64": { signature: "tauri-signature-windows-x86_64", url: `${origin}/client-dist/updates/stable/jieshangai-${version}-windows-x86_64.exe` },
      "windows-aarch64": { signature: "tauri-signature-windows-aarch64", url: `${origin}/client-dist/updates/stable/jieshangai-${version}-windows-aarch64.exe` },
    },
    offlineInstallers: { x64: true },
  });
  execFileSync(process.execPath, [publishScript, "--version", version, "--in", input, "--out", output, "--notes", "Smoke release"]);
  const actual = JSON.parse(readFileSync(join(output, "updates/stable/latest.json"), "utf8"));
  assert.ok(Number.isFinite(Date.parse(actual.pub_date)));
  assert.deepEqual({ ...actual, pub_date: publishedAt }, expected);
  assert.equal(readFileSync(join(output, `downloads/jieshangai-${version}-win-x64.exe`), "utf8"), "updater bytes for windows-x86_64");
  assert.equal(readFileSync(join(output, `downloads/jieshangai-${version}-win-x64-offline.exe`), "utf8"), "full installer bytes");
  for (const [platform, { bytes }] of signatureFixtures) {
    assert.deepEqual(readFileSync(join(output, `updates/stable/jieshangai-${version}-${platform}.app.tar.gz.sig`)), bytes);
  }
  const hashes = readFileSync(join(output, "SHA256SUMS.txt"), "utf8").trimEnd().split("\n");
  assert.equal(hashes.length, 13);
  for (const line of hashes) {
    const [digest, file] = line.split("  ");
    assert.equal(digest, sha256(readFileSync(join(output, file))));
  }
});

test("failed release validation leaves the existing latest.json and output files alone", t => {
  const root = tempRoot(t);
  const input = join(root, "in");
  const output = join(root, "out");
  collected(input, "mac", "arm64", "darwin-aarch64");
  const manifest = fixture(output, "updates/stable/latest.json", '{"version":"previous"}\n');
  const result = spawnSync(process.execPath, [publishScript, "--version", version, "--in", input, "--out", output], { encoding: "utf8" });
  assert.equal(result.status, 1);
  assert.match(result.stderr, /Incomplete release artifacts/);
  assert.equal(readFileSync(manifest, "utf8"), '{"version":"previous"}\n');
  assert.deepEqual(readdirSync(output), ["updates"]);
  assert.deepEqual(readdirSync(dirname(manifest)), ["latest.json"]);
});

test("HTTPS upstream allowlist uses exact hostnames and rejects URL credentials", () => {
  assert.equal(assertAllowedURL("https://downloads.claude.ai/release.zip?token=abc").hostname, "downloads.claude.ai");
  for (const url of [
    "http://downloads.claude.ai/package", "https://downloads.claude.ai.evil.example/package",
    "https://user:pass@downloads.claude.ai/package", "https://persistent.oaistatic.com:8443/package",
    "https://downloads.claude.ai/package#fragment", "file:///tmp/package",
  ]) assert.throws(() => assertAllowedURL(url), /Disallowed upstream URL|Invalid HTTPS mirror URL/);
});

test("validates each redirect before the next request, including download redirects", async t => {
  const root = tempRoot(t);
  const first = "https://claude.ai/start";
  const second = "https://claude.ai/next";
  const third = "https://downloads.claude.ai/final";
  const seen = [];
  const fetchImpl = async (url, options) => {
    assert.equal(options.redirect, "manual");
    seen.push(url);
    if (url === first) return Response.redirect(second);
    if (url === second) return Response.redirect(third);
    return new Response("ok");
  };
  const { response, finalUrl } = await fetchWithRedirects(first, { fetchImpl });
  assert.equal(await response.text(), "ok");
  assert.equal(finalUrl, third);
  assert.deepEqual(seen, [first, second, third]);
  const relative = await fetchWithRedirects(first, {
    fetchImpl: async url => url === first ? new Response(null, { status: 302, headers: { location: "/next" } }) : new Response("ok"),
  });
  assert.equal(relative.finalUrl, second);

  for (const destination of ["http://downloads.claude.ai/downgrade", "https://other.example/redirect"]) {
    const attempts = [];
    await assert.rejects(downloadAndVerify({ agent: "claude", key: "mac", ext: "zip" },
      { finalUrl: first, size: 8 }, join(root, "blocked.zip"), async url => {
        attempts.push(url);
        return Response.redirect(destination);
      }), /Disallowed upstream URL|Invalid HTTPS mirror URL/);
    assert.deepEqual(attempts, [first]);
  }
  await assert.rejects(fetchWithRedirects(first, {
    fetchImpl: async () => new Response(null, { status: 302 }),
  }), /Missing redirect Location/);
  await assert.rejects(fetchWithRedirects(first, {
    fetchImpl: async () => Response.redirect(first),
  }), /Too many redirects/);
});

test("--verify-live follows up to four HTTPS CDN hops and rejects unsafe destinations", t => {
  const root = tempRoot(t);
  const live = "https://mirror.example/gui-mirrors.json";
  const first = "https://mirror.example/install.zip";
  const cdn = "https://edge.cdn.example";
  const manifest = JSON.stringify({ claude: { mac: first }, codex: {} });
  const manifestPath = fixture(root, "gui-mirrors.json", manifest);
  const preload = fixture(root, "fetch-fixture.mjs", `
    import assert from "node:assert/strict";
    const live = ${JSON.stringify(live)};
    const first = ${JSON.stringify(first)};
    const cdn = ${JSON.stringify(cdn)};
    const redirectTo = location => new Response(null, { status: 302, headers: { location } });
    globalThis.fetch = async (url, { redirect, headers }) => {
      assert.equal(redirect, "manual");
      if (url === live) return new Response(${JSON.stringify(manifest)});
      assert.equal(headers.Range, "bytes=0-0");
      if (url === first) return redirectTo(process.env.SMOKE_MIRROR_DESTINATION);
      if (url === cdn + "/one") return redirectTo("/two");
      if (url === cdn + "/two") return redirectTo("/three");
      if (url === cdn + "/three") return redirectTo("/four");
      if (url === cdn + "/four") {
        if (process.env.SMOKE_MIRROR_LOOP === "true") return redirectTo("/five");
        return new Response("P", { status: 206 });
      }
      throw new Error("Unexpected URL was requested: " + url);
    };
  `);
  const verify = (destination, loop = false) => spawnSync(process.execPath,
    ["--import", preload, scriptPath("sync-gui-mirrors"), "--verify-live", live, "--manifest", manifestPath],
    {
      env: { ...process.env, SMOKE_MIRROR_DESTINATION: destination, SMOKE_MIRROR_LOOP: String(loop) },
      encoding: "utf8",
    });
  const allowed = verify(`${cdn}/one`);
  assert.equal(allowed.status, 0, allowed.stderr);
  assert.match(allowed.stdout, /线上清单已核对/);
  const loop = verify(`${cdn}/one`, true);
  assert.equal(loop.status, 1);
  assert.match(loop.stderr, /Too many redirects/);
  for (const destination of [
    "http://edge.cdn.example/one", "https://user:pass@edge.cdn.example/one", "//@edge.cdn.example/one",
    "https://edge.cdn.example:443/one", "https://127.0.0.1/package",
  ]) {
    const result = verify(destination);
    assert.equal(result.status, 1);
    assert.match(result.stderr, /Invalid HTTPS mirror URL|Disallowed published package URL/);
  }
});

test("verifies mirror size and digest while streaming the exact downloaded bytes", async t => {
  const root = tempRoot(t);
  const bytes = Buffer.from("PK\x03\x04example bundle");
  const target = { agent: "claude", key: "mac", ext: "zip", sha256: sha256(bytes).toUpperCase() };
  const probe = { finalUrl: "https://downloads.claude.ai/example.zip", size: bytes.length };
  const run = (name, data, overrides = {}, probeOverrides = {}, headers) =>
    downloadAndVerify({ ...target, ...overrides }, { ...probe, ...probeOverrides },
      join(root, `${name}.zip`), async () => new Response(data, { headers }));
  assert.deepEqual(await run("valid", bytes), { size: bytes.length, sha256: sha256(bytes) });
  assert.deepEqual(readFileSync(join(root, "valid.zip")), bytes);
  assert.deepEqual(await run("no-vendor-digest", bytes, { sha256: "" }), { size: bytes.length, sha256: sha256(bytes) });
  await assert.rejects(run("wrong", bytes, { sha256: "f".repeat(64) }), /SHA-256 mismatch/);
  await assert.rejects(run("malformed-digest", bytes, { sha256: "xyz" }), /Invalid expected SHA-256/);
  await assert.rejects(run("oversize-stream", Buffer.concat([bytes, Buffer.of(0)])), /Package exceeds/);
  await assert.rejects(run("undersize", bytes.subarray(0, -1)), /Invalid downloaded size/);
  await assert.rejects(run("empty", Buffer.alloc(0), {}, { size: undefined }), /Invalid downloaded size/);
  await assert.rejects(run("changed", bytes, {}, {}, { "content-length": "4" }), /Package size changed/);
  await assert.rejects(run("over-limit", bytes, {}, { size: 3 * 1024 ** 3 }), /Invalid package size/);
  await assert.rejects(run("no-evidence", bytes, { sha256: "" }, { size: undefined }), /No upstream checksum or package size/);
  await assert.rejects(run("changed-etag", bytes, { sha256: "" }, { etag: '"initial"' }, { etag: '"current"' }), /Package ETag changed/);
});

test("mirror manifest puts Windows in fallback by default and can promote it", () => {
  const entries = [
    { target: { agent: "claude", key: "mac" }, publicUrl: `${origin}/claude.zip` },
    { target: { agent: "codex", key: "win-x64" }, publicUrl: `${origin}/codex.msix` },
  ];
  assert.deepEqual(buildMirrorManifest(entries, false), {
    claude: { mac: `${origin}/claude.zip` },
    codex: {},
    fallback: { claude: {}, codex: { "win-x64": `${origin}/codex.msix` } },
  });
  assert.deepEqual(buildMirrorManifest(entries, true), {
    claude: { mac: `${origin}/claude.zip` }, codex: { "win-x64": `${origin}/codex.msix` },
  });
});

test("version bump prepares and verifies all five sources while preserving unrelated versions", () => {
  const desktop = "client/desktop";
  const files = new Map([
    [`${desktop}/package.json`, `{"version":"${version}","devDependencies":{"vite":"1.2.3"}}\n`],
    [`${desktop}/src-tauri/tauri.conf.json`, `{"version":"${version}","productName":"接上AI"}\n`],
    [`${desktop}/src-tauri/Cargo.toml`, `[package]\nname = "jieshangai"\nversion = "${version}"\n\n[dependencies.tauri]\nversion = "1.2.3"\n`],
    [`${desktop}/src-tauri/Cargo.lock`, `[[package]]\r\nname = "dep"\r\nversion = "1.2.3"\r\n[[package]]\r\nname = "jieshangai"\r\nversion = "${version}"\r\n`],
    ["client/runtime/cmd/jieshangai-engine/main.go", `package main\n\nvar version = "${version}"\n`],
  ]);
  const read = name => files.get(name);
  assert.equal(checkVersions(read), version);
  const next = "1.0.0-rc.1";
  const changes = prepareVersionBump(read, `v${next}`);
  assert.equal(changes.length, 5);
  for (const change of changes) {
    assert.equal(change.previousVersion, version);
    assert.equal(change.nextText, change.text.replace(version, next));
  }
  for (const { rel, nextText } of changes.slice(1)) files.set(rel, nextText);
  assert.throws(() => checkVersions(read), /version mismatch.*\n.*package\.json: 0\.2\.0-beta\.20/);
  files.set(changes[0].rel, changes[0].nextText);
  assert.equal(checkVersions(read), next);
  assert.ok(prepareVersionBump(read, next).every(change => change.text === change.nextText));
  for (const invalid of ["1.2", "01.2.3", "1.2.3-beta..1", "1.2.3-beta.01", "../1.2.3"]) {
    assert.throws(() => normalizeVersion(invalid), /Invalid client version/);
  }
});

test("all release CLIs execute when invoked through a symlink", t => {
  const root = tempRoot(t);
  for (const [script, args, expectedStatus, output] of [
    ["publish-client-dist", ["--version", "invalid"], 1, /Invalid client version/],
    ["sync-gui-mirrors", ["--verify-live"], 1, /Missing value for --verify-live/],
    ["bump-client-version", ["--check"], 0, /All 5 client version files match/],
  ]) {
    const link = join(root, `${script}-linked.mjs`);
    symlinkSync(scriptPath(script), link, "file");
    const result = spawnSync(process.execPath, [link, ...args], { encoding: "utf8" });
    assert.equal(result.status, expectedStatus, result.stderr);
    assert.match(result.stdout + result.stderr, output);
  }
});
