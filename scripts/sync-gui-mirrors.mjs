#!/usr/bin/env node
/**
 * Sync official Claude Desktop & Codex Desktop installers into an operator-owned
 * S3-compatible bucket (Cloudflare R2, Aliyun OSS, Tencent COS) and generate
 * /client-dist/gui-mirrors.json.
 *
 * Security:
 * - Only downloads from official vendor hosts (downloads.claude.ai, claude.ai, persistent.oaistatic.com).
 * - Verifies SHA-256 (when provided by Homebrew Cask), ZIP magic bytes, or Windows MSIX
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
import { pipeline } from "node:stream/promises";

const DRY_RUN = process.argv.includes("--dry-run");
const VERIFY_LIVE_IDX = process.argv.indexOf("--verify-live");
const VERIFY_LIVE_URL = VERIFY_LIVE_IDX >= 0 ? (process.argv[VERIFY_LIVE_IDX + 1] || "").trim() : "";
const MANIFEST_ARG_IDX = process.argv.indexOf("--manifest");
const MANIFEST_ARG = MANIFEST_ARG_IDX >= 0 ? (process.argv[MANIFEST_ARG_IDX + 1] || "").trim() : "";
const SKIP_URL_PROBE = process.argv.includes("--skip-url-probe");
const BUCKET = (process.env.MIRROR_S3_BUCKET || "").trim();
const ENDPOINT = (process.env.MIRROR_S3_ENDPOINT || "").trim();
const PUBLIC_BASE = (process.env.MIRROR_PUBLIC_BASE_URL || "").trim().replace(/\/+$/, "");
const WIN_PRIMARY = process.env.MIRROR_WIN_PRIMARY === "true";
const OUT_JSON = MANIFEST_ARG || process.env.MIRROR_OUT_JSON || path.resolve("gui-mirrors.json");
const S3_PREFIX = (process.env.MIRROR_S3_PREFIX || "gui").replace(/^\/+|\/+$/g, "");

const ALLOWED_UPSTREAM_HOSTS = new Set([
  "formulae.brew.sh",
  "mirrors.tuna.tsinghua.edu.cn",
  "downloads.claude.ai",
  "claude.ai",
  "persistent.oaistatic.com",
]);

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

function assertAllowedURL(raw) {
  const u = new URL(raw);
  if (u.protocol !== "https:" || !ALLOWED_UPSTREAM_HOSTS.has(u.hostname.toLowerCase())) {
    throw new Error(`Disallowed upstream URL: ${raw}`);
  }
}

async function fetchJSON(url) {
  assertAllowedURL(url);
  const res = await fetch(url, { headers: { "User-Agent": "JieshangAI-MirrorSync/1.0" } });
  if (!res.ok) throw new Error(`GET ${url} failed: HTTP ${res.status}`);
  return res.json();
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

async function probeUpstream(target) {
  // Follow redirects manually using Range 0-0 so redirect-only endpoints (claude.ai returns 405 on HEAD)
  // give us final URL, ETag, and Content-Range length cleanly.
  let cur = target.url;
  for (let hop = 0; hop < 5; hop++) {
    assertAllowedURL(cur);
    const res = await fetch(cur, {
      method: "GET",
      redirect: "manual",
      headers: { "User-Agent": "JieshangAI-MirrorSync/1.0", Range: "bytes=0-0" },
    });
    if (res.status >= 300 && res.status < 400 && res.headers.get("location")) {
      cur = new URL(res.headers.get("location"), cur).toString();
      await res.body?.cancel();
      continue;
    }
    if (!res.ok && res.status !== 206) {
      await res.body?.cancel();
      throw new Error(`Probe ${cur} failed: HTTP ${res.status}`);
    }
    const etag = res.headers.get("etag") || "";
    const contentRange = res.headers.get("content-range") || "";
    const size = contentRange.includes("/") ? contentRange.split("/")[1] : res.headers.get("content-length") || "";
    await res.body?.cancel();
    return {
      finalUrl: cur,
      etag,
      size,
      fingerprint: target.sha256 || `${cur}|${etag}|${size}`,
    };
  }
  throw new Error(`Too many redirects probing ${target.url}`);
}

function awsArgs(args) {
  const out = ["s3", ...args];
  if (ENDPOINT) out.push("--endpoint-url", ENDPOINT);
  return out;
}

function readRemoteState() {
  if (DRY_RUN) return {};
  try {
    const tmp = path.join(os.tmpdir(), `gui-sync-state-${Date.now()}.json`);
    execFileSync("aws", awsArgs(["cp", `s3://${BUCKET}/${S3_PREFIX}/sync-state.json`, tmp]), { stdio: "pipe" });
    const data = JSON.parse(fs.readFileSync(tmp, "utf8"));
    fs.rmSync(tmp, { force: true });
    return data && typeof data === "object" ? data : {};
  } catch {
    return {};
  }
}

async function downloadAndVerify(target, finalUrl, destPath) {
  assertAllowedURL(finalUrl);
  const res = await fetch(finalUrl, { headers: { "User-Agent": "JieshangAI-MirrorSync/1.0" } });
  if (!res.ok || !res.body) throw new Error(`Download ${finalUrl} failed: HTTP ${res.status}`);
  await pipeline(res.body, fs.createWriteStream(destPath));

  if (target.sha256) {
    const hash = crypto.createHash("sha256");
    await pipeline(fs.createReadStream(destPath), hash);
    const actual = hash.digest("hex");
    if (actual.toLowerCase() !== target.sha256.toLowerCase()) {
      throw new Error(`SHA-256 mismatch for ${target.agent}/${target.key}: got ${actual}, want ${target.sha256}`);
    }
  }

  if (target.ext === "zip" || target.ext === "msix") {
    const fd = fs.openSync(destPath, "r");
    const magic = Buffer.alloc(4);
    fs.readSync(fd, magic, 0, 4, 0);
    fs.closeSync(fd);
    if (!(magic[0] === 0x50 && magic[1] === 0x4b && (magic[2] === 3 || magic[2] === 5 || magic[2] === 7))) {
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
    const out = {};
    for (const key of Object.keys(value).sort()) {
      out[key] = canonicalize(value[key]);
    }
    return out;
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

async function verifyLiveManifest(liveUrl, localPath) {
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
        "User-Agent": "JieshangAI-MirrorSync/1.0",
        "Cache-Control": "no-cache",
      },
    });
    if (res.status !== 200) {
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
  if (!SKIP_URL_PROBE) {
    for (const url of urls) {
      const res = await fetch(url, {
        method: "GET",
        headers: { "User-Agent": "JieshangAI-MirrorSync/1.0", Range: "bytes=0-0" },
      });
      await res.body?.cancel();
      if (!res.ok && res.status !== 206) {
        throw new Error(`Published package unreachable (${res.status}): ${url}`);
      }
    }
  }
  console.log(`[stage] 线上清单已核对（${urls.length} 个安装包地址与本次发布一致）`);
}

async function main() {
  if (VERIFY_LIVE_URL) {
    await verifyLiveManifest(VERIFY_LIVE_URL, OUT_JSON);
    return;
  }
  if (!DRY_RUN && (!BUCKET || !PUBLIC_BASE)) {
    throw new Error("Set MIRROR_S3_BUCKET and MIRROR_PUBLIC_BASE_URL (or pass --dry-run)");
  }

  const targets = await resolveTargets();
  const prevState = readRemoteState();
  const nextState = { ...prevState };
  const manifest = { claude: {}, codex: {}, fallback: { claude: {}, codex: {} } };
  const workDir = fs.mkdtempSync(path.join(os.tmpdir(), "gui-mirror-sync-"));
  let uploaded = 0;
  let skipped = 0;

  try {
    const probed = [];
    for (const target of targets) {
      const probe = await probeUpstream(target);
      probed.push({ target, probe });
    }
    console.log(`[stage] 上游探测完成（共 ${probed.length} 个目标）`);

    for (const { target, probe } of probed) {
      const stateKey = `${target.agent}/${target.key}`;
      const objectKey = `${S3_PREFIX}/${target.agent}/${target.key}.${target.ext}`;
      const publicUrl = `${PUBLIC_BASE || "https://dl.jieshangai.com"}/${objectKey}`;

      const isWin = target.key.startsWith("win-");
      if (isWin && !WIN_PRIMARY) {
        manifest.fallback[target.agent][target.key] = publicUrl;
      } else {
        manifest[target.agent][target.key] = publicUrl;
      }

      if (prevState[stateKey]?.fingerprint === probe.fingerprint && prevState[stateKey]?.objectKey === objectKey) {
        console.log(`[skip] ${stateKey} unchanged (${probe.size} bytes)`);
        skipped++;
        continue;
      }

      if (DRY_RUN) {
        console.log(`[dry-run] would sync ${stateKey} -> ${objectKey} from ${probe.finalUrl} (${probe.size} bytes)`);
        continue;
      }

      const localFile = path.join(workDir, `${target.agent}-${target.key}.${target.ext}`);
      console.log(`[sync] downloading ${stateKey} from ${probe.finalUrl} (${probe.size} bytes)...`);
      await downloadAndVerify(target, probe.finalUrl, localFile);

      console.log(`[sync] uploading s3://${BUCKET}/${objectKey}...`);
      execFileSync(
        "aws",
        awsArgs([
          "cp",
          localFile,
          `s3://${BUCKET}/${objectKey}`,
          "--cache-control",
          "public, max-age=3600",
        ]),
        { stdio: "inherit" },
      );
      fs.rmSync(localFile, { force: true });
      nextState[stateKey] = {
        fingerprint: probe.fingerprint,
        objectKey,
        size: probe.size,
        version: target.version || "",
        syncedAt: new Date().toISOString(),
      };
      uploaded++;
    }

    // Clean empty fallback object if Windows is promoted to primary.
    if (Object.keys(manifest.fallback.claude).length === 0 && Object.keys(manifest.fallback.codex).length === 0) {
      delete manifest.fallback;
    }

    fs.writeFileSync(OUT_JSON, JSON.stringify(manifest, null, 2) + "\n", "utf8");
    console.log(`[done] wrote ${OUT_JSON} (uploaded=${uploaded}, skipped=${skipped})`);

    if (!DRY_RUN) {
      const stateFile = path.join(workDir, "sync-state.json");
      fs.writeFileSync(stateFile, JSON.stringify(nextState, null, 2) + "\n", "utf8");
      execFileSync(
        "aws",
        awsArgs(["cp", stateFile, `s3://${BUCKET}/${S3_PREFIX}/sync-state.json`, "--cache-control", "no-store"]),
        { stdio: "inherit" },
      );
      execFileSync(
        "aws",
        awsArgs(["cp", OUT_JSON, `s3://${BUCKET}/${S3_PREFIX}/gui-mirrors.json`, "--cache-control", "no-store"]),
        { stdio: "inherit" },
      );
      console.log(`[stage] 安装包已校验并上传（新增/更新 ${uploaded} 个，沿用未变更 ${skipped} 个）`);
    }
  } finally {
    fs.rmSync(workDir, { recursive: true, force: true });
  }
}

main().catch((err) => {
  console.error(err);
  process.exit(1);
});
