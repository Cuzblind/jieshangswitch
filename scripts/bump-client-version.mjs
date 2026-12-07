#!/usr/bin/env node
/**
 * Bump or verify the 接上AI desktop client version across all 5 source files.
 *
 * Usage:
 *   node scripts/bump-client-version.mjs --check
 *   node scripts/bump-client-version.mjs 0.2.0-beta.12
 */
import fs from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";

const repoRoot = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "..");
const SEMVER_RE = /^(?:0|[1-9]\d*)\.(?:0|[1-9]\d*)\.(?:0|[1-9]\d*)(?:-([0-9A-Za-z-]+(?:\.[0-9A-Za-z-]+)*))?$/;

export function normalizeVersion(raw) {
  const version = String(raw).trim().replace(/^v/, "");
  const match = SEMVER_RE.exec(version);
  if (!match || match[1]?.split(".").some(part => /^0\d+$/.test(part))) {
    throw new Error(`Invalid client version "${raw}" (expected e.g. 0.2.0-beta.12 or 1.0.0)`);
  }
  return version;
}

const FILES = [
  {
    rel: "client/desktop/package.json",
    read(text) {
      return JSON.parse(text).version;
    },
    write(text, version) {
      const next = text.replace(
        /("version"\s*:\s*")([^"]+)(")/,
        `$1${version}$3`,
      );
      if (next === text && JSON.parse(text).version !== version) {
        throw new Error("Could not locate version field in package.json");
      }
      return next;
    },
  },
  {
    rel: "client/desktop/src-tauri/tauri.conf.json",
    read(text) {
      return JSON.parse(text).version;
    },
    write(text, version) {
      const next = text.replace(
        /("version"\s*:\s*")([^"]+)(")/,
        `$1${version}$3`,
      );
      if (next === text && JSON.parse(text).version !== version) {
        throw new Error("Could not locate version field in tauri.conf.json");
      }
      return next;
    },
  },
  {
    rel: "client/desktop/src-tauri/Cargo.toml",
    read(text) {
      const m = /^\[package\](?:(?!^\[)[\s\S])*?^version\s*=\s*"([^"]+)"/m.exec(text);
      return m ? m[1] : "";
    },
    write(text, version) {
      const re = /(^\[package\](?:(?!^\[)[\s\S])*?^version\s*=\s*")([^"]+)(")/m;
      if (!re.test(text)) {
        throw new Error("Could not locate [package] version in Cargo.toml");
      }
      return text.replace(re, `$1${version}$3`);
    },
  },
  {
    rel: "client/desktop/src-tauri/Cargo.lock",
    read(text) {
      const m = /\[\[package\]\]\r?\nname = "jieshangai"\r?\nversion = "([^"]+)"/.exec(text);
      return m ? m[1] : "";
    },
    write(text, version) {
      const re = /(\[\[package\]\]\r?\nname = "jieshangai"\r?\nversion = ")([^"]+)(")/;
      if (!re.test(text)) {
        throw new Error('Could not locate [[package]] name = "jieshangai" in Cargo.lock');
      }
      return text.replace(re, `$1${version}$3`);
    },
  },
  {
    rel: "client/runtime/cmd/jieshangai-engine/main.go",
    read(text) {
      const m = /^var version = "([^"]+)"/m.exec(text);
      return m ? m[1] : "";
    },
    write(text, version) {
      const re = /(^var version = ")([^"]+)(")/m;
      if (!re.test(text)) {
        throw new Error("Could not locate var version in main.go");
      }
      return text.replace(re, `$1${version}$3`);
    },
  },
];

function versionRecords(readText) {
  return FILES.map((entry) => {
    const text = readText(entry.rel);
    return { ...entry, text, version: entry.read(text) };
  });
}

export function checkVersions(readText) {
  const records = versionRecords(readText);
  const version = records[0].version;
  let valid = false;
  try {
    valid = normalizeVersion(version) === version;
  } catch {
    // Report the value and location of every invalid or mismatched source.
  }
  if (!valid || records.some(record => record.version !== version)) {
    const details = records.map(record => `  - ${record.rel}: ${record.version || "<missing>"}`);
    throw new Error(`Client desktop version mismatch across files:\n${details.join("\n")}`);
  }
  return version;
}

export function prepareVersionBump(readText, requestedVersion) {
  const version = normalizeVersion(requestedVersion);
  return versionRecords(readText).map(record => {
    const nextText = record.write(record.text, version);
    if (record.read(nextText) !== version) {
      throw new Error(`Could not set version in ${record.rel}`);
    }
    return { rel: record.rel, previousVersion: record.version, text: record.text, nextText, version };
  });
}

function main() {
  const arg = (process.argv[2] || "").trim();
  if (!arg || arg === "-h" || arg === "--help") {
    console.log("Usage:");
    console.log("  node scripts/bump-client-version.mjs --check");
    console.log("  node scripts/bump-client-version.mjs <version>   (e.g. 0.2.0-beta.12)");
    process.exitCode = arg ? 0 : 1;
    return;
  }

  const readText = rel => fs.readFileSync(path.join(repoRoot, rel), "utf8");
  if (arg === "--check") {
    console.log(`[ok] All ${FILES.length} client version files match: ${checkVersions(readText)}`);
    return;
  }

  const prepared = prepareVersionBump(readText, arg);

  for (const { rel, text, nextText, previousVersion, version } of prepared) {
    if (nextText !== text) {
      fs.writeFileSync(path.join(repoRoot, rel), nextText, "utf8");
      console.log(`[updated] ${rel}: ${previousVersion} -> ${version}`);
    } else {
      console.log(`[unchanged] ${rel}: ${version}`);
    }
  }

  const nextVersion = checkVersions(readText);
  console.log(`\n[done] Client version synced to ${nextVersion}.`);
  console.log(`Next: commit & push, then run GitHub Action "接上AI Desktop" or push tag:`);
  console.log(`  git tag client-v${nextVersion} && git push origin client-v${nextVersion}`);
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
  try {
    main();
  } catch (error) {
    console.error(`Error: ${error.message}`);
    process.exitCode = 1;
  }
}
