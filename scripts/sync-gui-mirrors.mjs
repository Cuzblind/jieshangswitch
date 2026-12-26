#!/usr/bin/env node
/**
 * Sync official Claude Desktop & Codex Desktop installers into an operator-owned
 * S3-compatible bucket (Cloudflare R2, Aliyun OSS, Tencent COS) and generate
 * /client-dist/gui-mirrors.json.
 *
 * Security:
 * - Only downloads from official vendor hosts (downloads.claude.ai, claude.ai, persistent.oaistatic.com).
 * - Verifies SHA-256 (when provided by Homebrew Cask), transfer size, ZIP magic bytes, and Windows MSIX
 *   AppxManifest.xml Identity (Name + Publisher + ProcessorArchitecture) before uploading.
 * - Clients still unconditionally enforce macOS codesign/TeamID/spctl and Windows MSIX signatures.
 *
 * Required env (unless --dry-run):
 *   MIRROR_S3_BUCKET       Target bucket name (e.g. jieshangai-mirror)
 *   MIRROR_S3_ENDPOINT     S3-compatible endpoint (e.g. https://<account>.r2.cloudflarestorage.com)
 *   MIRROR_PUBLIC_BASE_URL Public HTTPS base URL (e.g. https://dl.jieshangai.com)
 *   AWS_ACCESS_KEY_ID / AWS_SECRET_ACCESS_KEY (for aws s3 CLI)
 *
 * Optional env:
 *   MIRROR_WIN_PRIMARY=true   Put Windows MSIX in top-level primary mirrors (best for domestic COS/OSS).
 *                             Default false puts Windows MSIX in "fallback" so Windows uses Microsoft's
 *                             China CDN first (zero egress cost) and falls back to R2 seamlessly.
 *   MIRROR_OUT_JSON=./gui-mirrors.json
 */

import crypto from "node:crypto";
import { execFileSync } from "node:child_process";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import { Transform } from "node:stream";
import { pipeline } from "node:stream/promises";
import { fileURLToPath } from "node:url";

const ALLOWED_UPSTREAM_HOSTS = new Set([
  "formulae.brew.sh",
  "mirrors.tuna.tsinghua.edu.cn",
  "downloads.claude.ai",
  "claude.ai",
  "api.anthropic.com",
  "persistent.oaistatic.com",
]);

const USER_AGENT = "JieshangAI-MirrorSync/1.0";
const MAX_PACKAGE_BYTES = 2 * 1024 ** 3;
const SHA256_RE = /^[a-f0-9]{64}$/i;
const REDIRECT_CODES = new Set([301, 302, 303, 307, 308]);
// Go's CheckRedirect rejects len(via) >= 5, counting the initial request.
const MIRROR_MAX_REDIRECTS = 4;

const MSIX_RULES = {
  claude: {
    names: new Set(["AnthropicPBC.Claude", "Claude"]),
    publishers: new Set([
      "cn=0ed83b57-1fa9-465c-98f8-41f190d0df7f",
      'cn="anthropic, pbc", o="anthropic, pbc", l=san francisco, s=california, c=us, serialnumber=4860621, oid.2.5.4.15=private organization, oid.1.3.6.1.4.1.311.60.2.1.2=delaware, oid.1.3.6.1.4.1.311.60.2.1.3=us',
    ]),
  },
  codex: {
    names: new Set(["OpenAI.Codex"]),
    publishers: new Set(["cn=50bdfd77-8903-4850-9ffe-6e8522f64d5b"]),
  },
};

function assertHttpsURL(raw, base) {
  const url = URL.parse(raw, base);
  // URL normalizes away an empty userinfo and an explicit default port.
  const authority = /^(?:https:)?\/\/([^/?#]*)/i.exec(raw)?.[1] ?? "";
  if (!url || url.protocol !== "https:" || url.username || url.password || url.port || url.hash ||
      authority.includes("@") || /:\d+$/.test(authority)) {
    throw new Error(`Invalid HTTPS mirror URL: ${raw}`);
  }
  return url;
}

export function assertAllowedURL(raw, base) {
  const url = assertHttpsURL(raw, base);
  if (!ALLOWED_UPSTREAM_HOSTS.has(url.hostname)) {
    throw new Error(`Disallowed upstream URL: ${raw}`);
  }
  return url;
}

function assertPublishedPackageURL(raw, base) {
  const url = assertHttpsURL(raw, base);
  const { hostname } = url;
  if (hostname === "localhost" || hostname.startsWith("127.") || hostname === "[::1]") {
    throw new Error(`Disallowed published package URL: ${raw}`);
  }
  return url;
}

export async function fetchWithRedirects(raw, { headers, allowURL = assertAllowedURL, fetchImpl = fetch, maxRedirects = 5 } = {}) {
  let url = allowURL(raw);
  for (let hop = 0; ; hop++) {
    const response = await fetchImpl(url.href, {
      redirect: "manual",
      headers: { "User-Agent": USER_AGENT, "Accept-Encoding": "identity", ...headers },
    });
    if (!REDIRECT_CODES.has(response.status)) return { response, finalUrl: url.href };
    const location = response.headers.get("location");
    await response.body?.cancel();
    if (!location) throw new Error(`Missing redirect Location from ${url.href}`);
    if (hop === maxRedirects) throw new Error(`Too many redirects from ${raw}`);
    // Validate the resolved destination before issuing any request to it.
    url = allowURL(location, url);
  }
}

async function fetchJSON(url) {
  const { response } = await fetchWithRedirects(url);
  if (!response.ok) {
    await response.body?.cancel();
    throw new Error(`GET ${url} failed: HTTP ${response.status}`);
  }
  return response.json();
}

async function resolveTargets() {
  const [claudeCask, chatgptCask] = await Promise.all([
    fetchJSON("https://formulae.brew.sh/api/cask/claude.json"),
    fetchJSON("https://formulae.brew.sh/api/cask/chatgpt.json"),
  ]);

  const intelVariant =
    chatgptCask.variations?.tahoe ||
    chatgptCask.variations?.sequoia ||
    chatgptCask.variations?.sonoma ||
    chatgptCask.variations?.ventura;

  const targets = [
    {
      agent: "claude",
      key: "mac",
      ext: claudeCask.url.includes(".zip") ? "zip" : "dmg",
      url: claudeCask.url,
      sha256: claudeCask.sha256 && claudeCask.sha256 !== "no_check" ? claudeCask.sha256 : "",
      version: String(claudeCask.version || "").split(",")[0],
    },
    {
      agent: "claude",
      key: "win-x64",
      ext: "msix",
      arch: "x64",
      url: "https://claude.ai/api/desktop/win32/x64/msix/latest/redirect",
    },
    {
      agent: "claude",
      key: "win-arm64",
      ext: "msix",
      arch: "arm64",
      url: "https://claude.ai/api/desktop/win32/arm64/msix/latest/redirect",
    },
    {
      agent: "codex",
      key: "mac-arm64",
      ext: chatgptCask.url.includes(".zip") ? "zip" : "dmg",
      url: chatgptCask.url,
      sha256: chatgptCask.sha256 && chatgptCask.sha256 !== "no_check" ? chatgptCask.sha256 : "",
      version: String(chatgptCask.version || "").split(",")[0],
    },
    {
      agent: "codex",
      key: "win-x64",
      ext: "msix",
      arch: "x64",
      url: "https://persistent.oaistatic.com/codex-app-prod/ChatGPT-x64.msix",
    },
    {
      agent: "codex",
      key: "win-arm64",
      ext: "msix",
      arch: "arm64",
      url: "https://persistent.oaistatic.com/codex-app-prod/ChatGPT-arm64.msix",
    },
  ];

  if (intelVariant?.url && !intelVariant.url.includes("arm64")) {
    targets.push({
      agent: "codex",
      key: "mac-intel",
      ext: intelVariant.url.includes(".zip") ? "zip" : "dmg",
      url: intelVariant.url,
      sha256: intelVariant.sha256 && intelVariant.sha256 !== "no_check" ? intelVariant.sha256 : "",
      version: String(intelVariant.version || chatgptCask.version || "").split(",")[0],
    });
  }

  for (const t of targets) assertAllowedURL(t.url);
  return targets;
}

function packageSize(raw, label) {
  if (raw == null) return undefined;
  const size = Number(raw);
  if (!/^\d+$/.test(String(raw)) || !Number.isSafeInteger(size) || size <= 0 || size > MAX_PACKAGE_BYTES) {
    throw new Error(`Invalid package size for ${label}: ${raw} (expected 1–${MAX_PACKAGE_BYTES} bytes)`);
  }
  return size;
}

function expectedDigest(target) {
  if (target.sha256 && !SHA256_RE.test(target.sha256)) {
    throw new Error(`Invalid expected SHA-256 for ${target.agent}/${target.key}`);
  }
  return target.sha256?.toLowerCase();
}

async function probeUpstream(target) {
  const { response, finalUrl } = await fetchWithRedirects(target.url, { headers: { Range: "bytes=0-0" } });
  await response.body?.cancel();
  if (response.status !== 200 && response.status !== 206) {
    throw new Error(`Probe ${finalUrl} failed: HTTP ${response.status}`);
  }
  const length = response.status === 206
    ? /^bytes 0-0\/(\d+|\*)$/.exec(response.headers.get("content-range") || "")
    : null;
  if (response.status === 206 && !length) throw new Error(`Invalid Content-Range from ${finalUrl}`);
  const rawSize = length ? (length[1] === "*" ? null : length[1]) : response.headers.get("content-length");
  const size = packageSize(rawSize, finalUrl);
  const sha256 = expectedDigest(target);
  if (!sha256 && size === undefined) throw new Error(`No upstream checksum or package size for ${finalUrl}`);
  const tag = response.headers.get("etag");
  const etag = tag && !tag.startsWith("W/") ? tag : undefined;
  // Size alone cannot prove that two releases at a mutable URL are identical.
  const fingerprint = sha256 || (etag ? `${finalUrl}|${etag}|${size}` : null);
  return { finalUrl, size, etag, fingerprint };
}

function s3(config, operation, key, args = []) {
  const argv = ["s3api", operation, "--bucket", config.bucket, "--key", key, "--output", "json"];
  if (config.endpoint) argv.push("--endpoint-url", config.endpoint);
  return execFileSync("aws", [...argv, ...args], {
    encoding: "utf8", stdio: "pipe",
    env: { ...process.env, AWS_PAGER: "", AWS_RETRY_MODE: "standard", AWS_MAX_ATTEMPTS: "3",
      AWS_REQUEST_CHECKSUM_CALCULATION: "WHEN_REQUIRED", AWS_RESPONSE_CHECKSUM_VALIDATION: "WHEN_REQUIRED" },
  });
}

function missingObject(error) {
  return /\((404|NoSuchKey)\)/.test(String(error.stderr));
}

export function readRemoteState(config, workDir) {
  if (config.dryRun) return {};
  const localFile = path.join(workDir, "previous-state.json");
  try {
    s3(config, "get-object", config.prefix + "/sync-state.json", [localFile]);
  } catch (error) {
    // A new bucket has no state. Auth and connectivity errors must not cause
    // a full download of every desktop installer.
    if (missingObject(error)) return {};
    throw error;
  }
  const data = JSON.parse(fs.readFileSync(localFile, "utf8"));
  if (!data || typeof data !== "object" || Array.isArray(data)) throw new Error("Invalid mirror state");
  return data;
}

function storedPackage(config, key, expected, requireDigest) {
  try {
    const head = JSON.parse(s3(config, "head-object", key));
    // Older objects have a verified size but no hash metadata yet.
    const digest = head.Metadata?.sha256;
    return head.ContentLength === expected.size && ((!requireDigest && !digest) || digest === expected.sha256);
  } catch (error) {
    if (missingObject(error)) return false;
    throw error;
  }
}

export async function putMirrorPackage(config, { localFile, objectKey, verified }) {
  // downloadAndVerify bounds installer sizes to 2 GiB, within a single PUT.
  // Avoid multipart completion failures and recheck storage before advertising.
  packageSize(verified.size, objectKey);
  const hash = crypto.createHash("sha256");
  for await (const chunk of fs.createReadStream(localFile)) hash.update(chunk);
  if (hash.digest("hex") !== verified.sha256 || fs.statSync(localFile).size !== verified.size) {
    throw new Error("Installer changed before upload: " + objectKey);
  }
  s3(config, "put-object", objectKey, ["--body", localFile, "--metadata", "sha256=" + verified.sha256,
    "--content-type", "application/octet-stream", "--cache-control", "public, max-age=3600"]);
  if (!storedPackage(config, objectKey, verified, true)) throw new Error("Uploaded installer metadata mismatch: " + objectKey);
}

export async function downloadAndVerify(target, probe, destPath, fetchImpl = fetch) {
  const label = `${target.agent}/${target.key}`;
  const expectedHash = expectedDigest(target);
  const expectedSize = packageSize(probe.size, label);
  if (!expectedHash && expectedSize === undefined) throw new Error(`No upstream checksum or package size for ${label}`);

  const { response, finalUrl } = await fetchWithRedirects(probe.finalUrl, { fetchImpl });
  if (response.status !== 200 || !response.body) {
    await response.body?.cancel();
    throw new Error(`Download ${finalUrl} failed: HTTP ${response.status}`);
  }
  const hash = crypto.createHash("sha256");
  let size = 0;
  try {
    if (!expectedHash && probe.etag && response.headers.get("etag") !== probe.etag) {
      throw new Error(`Package ETag changed for ${label} between probe and download`);
    }
    const contentLength = packageSize(response.headers.get("content-length"), label);
    if (contentLength !== undefined && expectedSize !== undefined && contentLength !== expectedSize) {
      throw new Error(`Package size changed for ${label}: got ${contentLength}, expected ${expectedSize}`);
    }
    const bound = expectedSize ?? contentLength ?? MAX_PACKAGE_BYTES;
    await pipeline(response.body, new Transform({
      transform(chunk, _encoding, callback) {
        size += chunk.length;
        if (size > bound) {
          callback(new Error(`Package exceeds ${bound} bytes for ${label}`));
          return;
        }
        hash.update(chunk);
        callback(null, chunk);
      },
    }), fs.createWriteStream(destPath, { flags: "wx" }));
    const sha256 = hash.digest("hex");
    if (size === 0 || (expectedSize ?? contentLength ?? size) !== size) {
      throw new Error(`Invalid downloaded size for ${label}: ${size} bytes`);
    }
    if (expectedHash && sha256 !== expectedHash) {
      throw new Error(`SHA-256 mismatch for ${label}: got ${sha256}, want ${expectedHash}`);
    }
    verifyPackageFormat(target, destPath);
    return { sha256, size };
  } finally {
    if (!response.body.locked) await response.body.cancel().catch(() => {});
  }
}

function verifyPackageFormat(target, destPath) {
  if (target.ext === "zip" || target.ext === "msix") {
    const fd = fs.openSync(destPath, "r");
    const magic = Buffer.alloc(4);
    let count;
    try {
      count = fs.readSync(fd, magic, 0, 4, 0);
    } finally {
      fs.closeSync(fd);
    }
    if (count < 4 || !["504b0304", "504b0506", "504b0708"].includes(magic.toString("hex"))) {
      throw new Error(`Invalid ZIP/MSIX header for ${target.agent}/${target.key}`);
    }
  }

  if (target.ext === "msix") {
    const xml = execFileSync("unzip", ["-p", destPath, "AppxManifest.xml"], { encoding: "utf8", maxBuffer: 4 << 20 });
    const tagMatch = xml.match(/<Identity\b([^>]+)\/?>/i);
    if (!tagMatch) throw new Error(`Missing AppxManifest.xml Identity for ${target.agent}/${target.key}`);
    const attrs = {};
    for (const m of tagMatch[1].matchAll(/(\w+)\s*=\s*"([^"]*)"/g)) {
      attrs[m[1]] = m[2].replace(/&quot;/g, '"').replace(/&amp;/g, "&");
    }
    const rule = MSIX_RULES[target.agent];
    if (
      !rule.names.has(attrs.Name) ||
      !rule.publishers.has((attrs.Publisher || "").trim().toLowerCase()) ||
      attrs.ProcessorArchitecture !== target.arch
    ) {
      throw new Error(
        `MSIX identity check failed for ${target.agent}/${target.key}: ${JSON.stringify(attrs)}`,
      );
    }
  }
}

function canonicalize(value) {
  if (Array.isArray(value)) return value.map(canonicalize);
  if (value && typeof value === "object") {
    return Object.fromEntries(Object.keys(value).sort().map(key => [key, canonicalize(value[key])]));
  }
  return value;
}

function collectManifestUrls(manifest) {
  const urls = [];
  const walk = (node) => {
    if (!node || typeof node !== "object") return;
    for (const val of Object.values(node)) {
      if (typeof val === "string") urls.push(val);
      else if (val && typeof val === "object") walk(val);
    }
  };
  walk(manifest);
  return urls;
}

async function verifyLiveManifest(liveUrl, localPath, skipUrlProbe) {
  assertHttpsURL(liveUrl);
  const localRaw = fs.readFileSync(localPath, "utf8");
  const expected = canonicalize(JSON.parse(localRaw));
  const expectedStr = JSON.stringify(expected);

  let lastMismatch = "";
  let liveObj = null;
  for (let attempt = 1; attempt <= 3; attempt++) {
    // Probe the installed client's exact URL. Cloudflare exact routes also match the query string.
    const res = await fetch(liveUrl, {
      redirect: "manual",
      headers: {
        "User-Agent": USER_AGENT,
        "Cache-Control": "no-cache",
      },
    });
    if (res.status !== 200) {
      await res.body?.cancel();
      lastMismatch = `GET ${liveUrl} failed: HTTP ${res.status}`;
    } else {
      const text = await res.text();
      liveObj = canonicalize(JSON.parse(text));
      const actualStr = JSON.stringify(liveObj);
      if (actualStr === expectedStr) {
        lastMismatch = "";
        break;
      }
      lastMismatch = `Live gui-mirrors.json mismatch:\nexpected=${expectedStr}\nactual=${actualStr}`;
    }
    if (attempt < 3) {
      await new Promise((r) => setTimeout(r, 2000));
    }
  }
  if (lastMismatch) {
    throw new Error(lastMismatch);
  }

  const urls = collectManifestUrls(liveObj);
  if (urls.length === 0) {
    throw new Error("Live gui-mirrors.json contains no mirror URLs");
  }
  for (const url of urls) {
    assertPublishedPackageURL(url);
    if (!skipUrlProbe) {
      const { response } = await fetchWithRedirects(url, {
        headers: { Range: "bytes=0-0" },
        allowURL: assertPublishedPackageURL,
        maxRedirects: MIRROR_MAX_REDIRECTS,
      });
      await response.body?.cancel();
      if (!response.ok) throw new Error(`Published package unreachable (${response.status}): ${url}`);
    }
  }
  console.log(`[stage] 线上清单已核对（${urls.length} 个安装包地址与本次发布一致）`);
}

export function buildMirrorManifest(entries, winPrimary) {
  const manifest = { claude: {}, codex: {} };
  for (const { target, publicUrl } of entries) {
    const section = !winPrimary && target.key.startsWith("win-")
      ? (manifest.fallback ??= { claude: {}, codex: {} })
      : manifest;
    assertHttpsURL(publicUrl);
    section[target.agent][target.key] = publicUrl;
  }
  return manifest;
}

async function main(argv, env) {
  function flagValue(name) {
    const index = argv.indexOf(name);
    if (index < 0) return "";
    const value = argv[index + 1]?.trim();
    if (!value || value.startsWith("--")) throw new Error(`Missing value for ${name}`);
    return value;
  }
  const config = {
    dryRun: argv.includes("--dry-run"),
    bucket: (env.MIRROR_S3_BUCKET || "").trim(),
    endpoint: (env.MIRROR_S3_ENDPOINT || "").trim(),
    prefix: (env.MIRROR_S3_PREFIX || "gui").replace(/^\/+|\/+$/g, ""),
  };
  const publicBase = (env.MIRROR_PUBLIC_BASE_URL || "").trim().replace(/\/+$/, "");
  const outJson = flagValue("--manifest") || env.MIRROR_OUT_JSON || path.resolve("gui-mirrors.json");
  const liveUrl = flagValue("--verify-live");
  if (liveUrl) {
    await verifyLiveManifest(liveUrl, outJson, argv.includes("--skip-url-probe"));
    return;
  }
  if (!config.dryRun && (!config.bucket || !publicBase)) {
    throw new Error("Set MIRROR_S3_BUCKET and MIRROR_PUBLIC_BASE_URL (or pass --dry-run)");
  }

  const base = assertHttpsURL(publicBase || "https://dl.jieshangai.com");
  if (base.search) throw new Error("MIRROR_PUBLIC_BASE_URL must not have a query string");
  const targets = await resolveTargets();
  const workDir = fs.mkdtempSync(path.join(os.tmpdir(), "gui-mirror-sync-"));
  try {
    const prevState = readRemoteState(config, workDir);
    const nextState = { ...prevState };
    const probed = [];
    for (const target of targets) {
      const probe = await probeUpstream(target);
      const objectKey = `${config.prefix}/${target.agent}/${target.key}.${target.ext}`;
      probed.push({ target, probe, objectKey, publicUrl: `${base.href.replace(/\/+$/, "")}/${objectKey}` });
    }
    console.log(`[stage] 上游探测完成（共 ${probed.length} 个目标）`);

    const ready = [];
    let skipped = 0;
    for (const { target, probe, objectKey } of probed) {
      const stateKey = `${target.agent}/${target.key}`;
      const previous = prevState[stateKey];
      if (probe.fingerprint && previous?.fingerprint === probe.fingerprint && previous.objectKey === objectKey
        && SHA256_RE.test(previous.sha256) && (probe.size === undefined || previous.size === probe.size)
        && storedPackage(config, objectKey, previous, false)) {
        console.log(`[skip] ${stateKey} unchanged (${previous.size} bytes)`);
        skipped++;
        continue;
      }

      if (config.dryRun) {
        console.log(`[dry-run] would sync ${stateKey} -> ${objectKey} from ${probe.finalUrl} (${probe.size ?? "unknown"} bytes)`);
        continue;
      }

      const localFile = path.join(workDir, `${target.agent}-${target.key}.${target.ext}`);
      console.log(`[sync] downloading ${stateKey} from ${probe.finalUrl} (${probe.size ?? "unknown"} bytes)...`);
      const verified = await downloadAndVerify(target, probe, localFile);
      ready.push({ localFile, objectKey, verified });
      nextState[stateKey] = {
        fingerprint: probe.fingerprint,
        objectKey,
        ...verified,
        version: target.version || "",
        syncedAt: new Date().toISOString(),
      };
    }

    for (const item of ready) {
      console.log("[sync] uploading " + item.objectKey + "...");
      await putMirrorPackage(config, item);
    }
    const manifest = buildMirrorManifest(probed, env.MIRROR_WIN_PRIMARY === "true");
    fs.writeFileSync(outJson, JSON.stringify(manifest, null, 2) + "\n", "utf8");
    console.log(`[done] wrote ${outJson} (uploaded=${ready.length}, skipped=${skipped})`);

    if (!config.dryRun) {
      const stateFile = path.join(workDir, "sync-state.json");
      fs.writeFileSync(stateFile, JSON.stringify(nextState, null, 2) + "\n", "utf8");
      for (const [localFile, key] of [[stateFile, "sync-state.json"], [outJson, "gui-mirrors.json"]]) {
        s3(config, "put-object", config.prefix + "/" + key, [
          "--body", localFile, "--content-type", "application/json", "--cache-control", "no-store",
        ]);
      }
      console.log(`[stage] 安装包已校验并上传（新增/更新 ${ready.length} 个，沿用未变更 ${skipped} 个）`);
    }
  } finally {
    fs.rmSync(workDir, { recursive: true, force: true });
  }
}

function isMain() {
  try {
    return import.meta.main ?? (process.argv[1] &&
      fs.realpathSync(path.resolve(process.argv[1])) === fs.realpathSync(fileURLToPath(import.meta.url)));
  } catch {
    return false;
  }
}

if (isMain()) {
  main(process.argv.slice(2), process.env).catch(error => {
    console.error(error);
    process.exitCode = 1;
  });
}
