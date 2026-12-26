#!/usr/bin/env node
/**
 * Assemble desktop client build artifacts into a Caddy/CDN-ready client-dist folder
 * and generate Tauri v2 updater manifest (`updates/stable/latest.json`) atomically.
 *
 * Recognizes BOTH raw Tauri bundle names (`*_x64-setup.exe`, `*.app.tar.gz`) AND
 * CI collector names from `client/desktop/scripts/collect-installer.mjs`
 * (`jieshangai-win-x64.exe`, `jieshangai-win-arm64.exe`, `jieshangai-mac-arm64.app.tar.gz`,
 * `jieshangai-mac-x64.app.tar.gz`, plus matching `.sig` files).
 * Unversioned names use a sibling latest.fragment.json or the raw macOS app's Info.plist.
 *
 * Fail-closed by default: refuses to overwrite `latest.json` if any required platform
 * (darwin-aarch64, darwin-x86_64, windows-x86_64, windows-aarch64) is missing unless
 * `--allow-partial` is explicitly passed.
 *
 * Usage:
 *   node scripts/publish-client-dist.mjs \
 *     --version 0.2.0-beta.11 \
 *     --origin https://jieshangai.com \
 *     --in ./artifacts \
 *     --out ./deploy/client-dist \
 *     [--notes "本次更新说明"] \
 *     [--allow-partial]
 */
import { execFileSync } from "node:child_process";
import { createHash } from "node:crypto";
import fs from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { normalizeVersion } from "./bump-client-version.mjs";
import { fileSha256, verifyUpdater } from "./verify-client-dist.mjs";

const SPECS = [
  { os: "mac", arch: "arm64", key: "darwin-aarch64", env: "CLIENT_DL_MAC" },
  { os: "mac", arch: "x64", key: "darwin-x86_64", env: "CLIENT_DL_MAC_OTHER" },
  { os: "win", arch: "x64", key: "windows-x86_64", env: "CLIENT_DL_WIN" },
  { os: "win", arch: "arm64", key: "windows-aarch64", env: "CLIENT_DL_WIN_OTHER" },
];

function parseArgs(argv) {
  const args = {};
  for (let i = 0; i < argv.length; i += 1) {
    const key = argv[i];
    if (!key.startsWith("--")) continue;
    const name = key.slice(2);
    const val = argv[i + 1];
    if (!val || val.startsWith("--")) {
      args[name] = true;
    } else {
      args[name] = val;
      i += 1;
    }
  }
  return args;
}

function walkFiles(dir) {
  const out = [];
  if (!fs.existsSync(dir)) return out;
  for (const entry of fs.readdirSync(dir, { withFileTypes: true })) {
    const full = path.join(dir, entry.name);
    if (entry.isDirectory()) out.push(...walkFiles(full));
    else if (entry.isFile()) out.push(full);
  }
  return out;
}

// The collector names its files, while Tauri may only name the parent target
// directory. Prefer the closest architecture label to each payload.
function artifactArch(file, inputDir) {
  const segments = path.relative(inputDir, file).split(path.sep).reverse();
  segments.push(path.basename(inputDir));
  for (const segment of segments) {
    const match = /(?:^|[^a-z0-9])(aarch64|arm64|x86_64|x64)(?=$|[^a-z0-9])/i.exec(segment);
    if (match) return /^(arm64|aarch64)$/i.test(match[1]) ? "arm64" : "x64";
  }
  // --in can also point directly inside a raw Cargo target's release/bundle.
  const triple = /(?:^|[/\\])(aarch64|x86_64)-(?:apple-darwin|pc-windows-msvc)(?:[/\\]|$)/i.exec(inputDir);
  return triple ? (triple[1].toLowerCase() === "aarch64" ? "arm64" : "x64") : null;
}

function copyFile(src, dst) {
  fs.mkdirSync(path.dirname(dst), { recursive: true });
  const tmp = `${dst}.tmp-${process.pid}`;
  fs.copyFileSync(src, tmp);
  fs.renameSync(tmp, dst);
}

function atomicWrite(dst, content) {
  fs.mkdirSync(path.dirname(dst), { recursive: true });
  const tmp = `${dst}.tmp-${process.pid}`;
  fs.writeFileSync(tmp, content);
  fs.renameSync(tmp, dst);
}

function uniqueArtifact(candidates, label) {
  if (candidates.length > 1) {
    throw new Error(`Duplicate ${label}: ${candidates.map(file => file.src).join(", ")}`);
  }
  return candidates[0];
}

function requirePayload(file) {
  const stat = fs.statSync(file);
  if (!stat.isFile() || stat.size === 0) throw new Error(`Empty or invalid payload: ${file}`);
}

function macBundleVersion(file) {
  try {
    const tar = args => execFileSync("tar", args, { encoding: "utf8", stdio: "pipe", timeout: 30_000 });
    const entries = tar(["-tzf", file]).split(/\r?\n/);
    const plists = entries.filter(entry => /^(?:\.\/)?[^/]+\.app\/Contents\/Info\.plist$/.test(entry));
    if (plists.length !== 1) throw new Error("expected one top-level app Info.plist");
    const plist = tar(["-xOzf", file, "--", plists[0]]).replace(/<!--[\s\S]*?-->/g, "");
    const versions = [...plist.matchAll(/<key>\s*CFBundleShortVersionString\s*<\/key>\s*<string>\s*([^<]+?)\s*<\/string>/g)];
    if (versions.length !== 1) throw new Error("expected one CFBundleShortVersionString");
    return versions[0][1];
  } catch (error) {
    throw new Error(`Cannot read macOS bundle version in ${file}: ${error.message}`, { cause: error });
  }
}

function validateVersion(file, spec, version, signature) {
  const name = path.basename(file);
  const stem = name.replace(/(?:\.app\.tar\.gz|\.nsis\.zip|\.msi\.zip|\.dmg|\.exe)$/i, "");
  // Raw Tauri names use underscores around the version. Published names use
  // the platform suffix. The collector drops the version and supplies a fragment.
  const versionStem = stem.replace(/(?:_(?:aarch64|arm64|x86_64|x64)(?:-setup)?|-(?:darwin|windows|mac|win)-(?:aarch64|arm64|x86_64|x64)(?:-offline|-update)?)$/i, "");
  const namedVersion = /(?:^|[_ -])v?(\d+\.\d+\.\d+(?:-[0-9A-Za-z.-]+)?)$/.exec(versionStem)?.[1];
  if (namedVersion && namedVersion !== version) {
    throw new Error(`Version mismatch in ${file}: found ${namedVersion}, expected ${version}`);
  }

  const fragmentPath = path.join(path.dirname(file), "latest.fragment.json");
  if (!fs.existsSync(fragmentPath)) {
    if (namedVersion) return;
    if (spec.os !== "mac" || !name.toLowerCase().endsWith(".app.tar.gz")) {
      throw new Error(`Missing version in filename or metadata: ${file}`);
    }
    const bundleVersion = macBundleVersion(file);
    if (bundleVersion !== version) {
      throw new Error(`Version mismatch in ${file} Info.plist: found ${bundleVersion}, expected ${version}`);
    }
    return;
  }

  let fragment;
  try {
    fragment = JSON.parse(fs.readFileSync(fragmentPath, "utf8"));
  } catch (error) {
    throw new Error(`Invalid metadata in ${fragmentPath}: ${error.message}`);
  }
  if (fragment?.version !== version) {
    throw new Error(`Version mismatch in ${fragmentPath}: found ${fragment?.version}, expected ${version}`);
  }
  const platform = fragment.platforms?.[spec.key];
  if (!platform) throw new Error(`Missing ${spec.key} metadata in ${fragmentPath}`);
  if (signature !== undefined) {
    const url = URL.parse(platform.url);
    if (!url || path.posix.basename(url.pathname) !== name) {
      throw new Error(`Payload filename mismatch for ${spec.key} in ${fragmentPath}: expected ${name}`);
    }
    if (platform.signature !== signature) {
      throw new Error(`Signature mismatch for ${spec.key} in ${fragmentPath}`);
    }
  }
}

export function selectArtifacts(inDir, version, { allowPartial = false } = {}) {
  const files = walkFiles(inDir).map(src => ({
    src,
    arch: artifactArch(src, inDir),
    name: path.basename(src).toLowerCase(),
  }));
  const installers = [];
  const updaters = [];
  const offlineInstallers = {};
  const missing = [];
  for (const spec of SPECS) {
    const candidates = files.filter(file => file.arch === spec.arch);
    const installerExt = spec.os === "mac" ? ".dmg" : ".exe";
    const isLight = file => file.name.endsWith("-update.exe");
    const installer = uniqueArtifact(
      candidates.filter(file => file.name.endsWith(installerExt) && !isLight(file)),
      `${spec.key} installer`,
    );
    const light = spec.os === "win" ? uniqueArtifact(
      candidates.filter(isLight), `${spec.key} lightweight updater`,
    ) : undefined;
    if (installer) {
      requirePayload(installer.src);
      validateVersion(installer.src, spec, version);
      const fileName = `jieshangai-${version}-${spec.os}-${spec.arch}${installerExt}`;
      if (light) {
        installers.push({ spec, src: installer.src, fileName: fileName.replace(/\.exe$/, "-offline.exe"), offline: true });
        offlineInstallers[spec.arch] = true;
      }
      installers.push({ spec, src: (light ?? installer).src, fileName });
    } else {
      missing.push(`missing installer: ${spec.env}`);
    }

    const extensions = spec.os === "mac" ? [".app.tar.gz"] : [".exe", ".nsis.zip", ".msi.zip"];
    // Windows CI produces a signed full installer and a signed lightweight
    // updater. Once the explicit updater exists, the full EXE has its own role.
    const bundles = candidates.filter(file => extensions.some(ext => file.name.endsWith(ext)));
    const separateUpdater = light || (bundles.length > 1 && installer && !fs.existsSync(`${installer.src}.sig`));
    const bundle = uniqueArtifact(bundles.filter(file => !separateUpdater || file !== installer), `${spec.key} updater`);
    if (!bundle) {
      missing.push(`missing updater: ${spec.key} (missing payload)`);
      continue;
    }
    const sigSrc = `${bundle.src}.sig`;
    const sigStat = fs.statSync(sigSrc, { throwIfNoEntry: false });
    if (!sigStat) {
      missing.push(`missing updater: ${spec.key} (missing signature ${sigSrc})`);
      continue;
    }
    if (!sigStat.isFile()) throw new Error(`Invalid signature file: ${sigSrc}`);
    requirePayload(bundle.src);
    const signatureBytes = fs.readFileSync(sigSrc);
    const signature = signatureBytes.toString("utf8").trim();
    if (!signature) throw new Error(`Empty signature: ${sigSrc}`);
    validateVersion(bundle.src, spec, version, signature);
    const extension = extensions.find(ext => bundle.name.endsWith(ext));
    updaters.push({ spec, src: bundle.src, signature, signatureBytes, fileName: `jieshangai-${version}-${spec.key}${extension}` });
  }

  if (updaters.length === 0 || (!allowPartial && missing.length > 0)) {
    throw new Error(`Incomplete release artifacts:\n${missing.map(item => `  - ${item}`).join("\n")}`);
  }
  return { installers, updaters, offlineInstallers };
}

export function buildManifest({ version, notes, origin, updaters, offlineInstallers, publishedAt }) {
  const platforms = Object.fromEntries(updaters.map(({ spec, signature, fileName }) => [
    spec.key, { signature, url: `${origin}/client-dist/updates/stable/${fileName}` },
  ]));
  return { version, notes, pub_date: publishedAt, platforms, offlineInstallers };
}

export async function buildChecksums(outDir, publishedFiles) {
  const lines = [];
  for (const file of [...publishedFiles].sort()) {
    const hash = createHash("sha256");
    for await (const chunk of fs.createReadStream(path.join(outDir, file))) hash.update(chunk);
    lines.push(`${hash.digest("hex")}  ${file}`);
  }
  return `${lines.join("\n")}\n`;
}

async function main() {
  const args = parseArgs(process.argv.slice(2));
  const version = normalizeVersion(args.version ?? "");
  const origin = String(args.origin || "https://jieshangai.com").trim().replace(/\/+$/, "");
  const inDir = path.resolve(String(args.in || "./artifacts"));
  const outDir = path.resolve(String(args.out || "./deploy/client-dist"));
  const notes = String(args.notes || `接上AI v${version} 稳定性与体验优化`).trim();
  if (!fs.existsSync(inDir)) throw new Error(`Input directory does not exist: ${inDir}`);

  const { installers, updaters, offlineInstallers } = selectArtifacts(inDir, version, {
    allowPartial: Boolean(args["allow-partial"]),
  });
  if (args["verify-signatures"]) {
    // The Windows offline EXE is signed separately and its signature is not
    // part of latest.json. Verify it while the original artifact is present.
    const signed = new Set([...updaters, ...installers.filter(i => i.spec.os === "win")].map(i => i.src));
    for (const file of signed) await verifyUpdater(file, fs.readFileSync(file + ".sig", "utf8"), version);
    // The macOS updater signature covers the app archive, not the DMG.
    // Verify the collector's digest before producing a new inventory.
    for (const { src } of installers.filter(i => i.spec.os === "mac")) {
      const expected = (await fileSha256(src)) + "  " + path.basename(src) + "\n";
      const sums = path.join(path.dirname(src), "SHA256SUMS.txt");
      if (!fs.existsSync(sums) || fs.readFileSync(sums, "utf8") !== expected) {
        throw new Error("Installer does not match collector checksum: " + src);
      }
    }
  }
  const envLines = [];
  const publishedFiles = [];
  for (const { spec, src, fileName, offline } of installers) {
    const relative = `downloads/${fileName}`;
    copyFile(src, path.join(outDir, relative));
    publishedFiles.push(relative);
    if (!offline) envLines.push(`${spec.env}=${origin}/client-dist/${relative}`);
    console.log(`[ok] installer ${spec.env} -> ${fileName}`);
  }

  for (const { spec, src, signatureBytes, fileName } of updaters) {
    const relative = `updates/stable/${fileName}`;
    copyFile(src, path.join(outDir, relative));
    atomicWrite(path.join(outDir, `${relative}.sig`), signatureBytes);
    publishedFiles.push(relative, `${relative}.sig`);
    console.log(`[ok] updater ${spec.key} -> ${fileName}`);
  }
  atomicWrite(path.join(outDir, "SHA256SUMS.txt"), await buildChecksums(outDir, publishedFiles));

  const manifest = buildManifest({
    version, notes, origin, updaters, offlineInstallers, publishedAt: new Date().toISOString(),
  });
  const manifestPath = path.join(outDir, "updates", "stable", "latest.json");
  atomicWrite(manifestPath, `${JSON.stringify(manifest, null, 2)}\n`);
  console.log(`[done] Atomically wrote ${manifestPath} (${updaters.length} platform(s))`);

  for (const line of envLines) console.log(line);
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
  main().catch(error => {
    console.error(`Error: ${error.message}`);
    process.exitCode = 1;
  });
}
