#!/usr/bin/env node
// Offline checks shared by the CI assembly and the final upload. No credentials
// or bucket access are needed. Trust the checkout's updater key, never the ZIP.
import { createHash, createPublicKey, verify } from "node:crypto";
import { createReadStream, existsSync, lstatSync, readFileSync, realpathSync } from "node:fs";
import { isDeepStrictEqual } from "node:util";
import { fileURLToPath } from "node:url";
import { normalizeVersion } from "./bump-client-version.mjs";

export function compareVersions(a, b) {
  const parts = version => {
    if (normalizeVersion(version) !== version) throw new Error("Non-canonical client version");
    const [core, ...rest] = version.split("-");
    return [core.split("."), rest.length ? rest.join("-").split(".") : null];
  };
  const [left, pre] = parts(a);
  const [right, other] = parts(b);
  function compare(x, y) {
    if (x === y) return 0;
    const numX = /^\d+$/.test(x), numY = /^\d+$/.test(y);
    if (numX !== numY) return numX ? -1 : 1;
    return (numX ? BigInt(x) < BigInt(y) : x < y) ? -1 : 1;
  }
  for (let i = 0; i < 3; i++) {
    const diff = compare(left[i], right[i]);
    if (diff) return diff;
  }
  if (!pre || !other) return Number(!pre) - Number(!other);
  for (let i = 0; i < Math.min(pre.length, other.length); i++) {
    const diff = compare(pre[i], other[i]);
    if (diff) return diff;
  }
  return Math.sign(pre.length - other.length);
}

function decode(value) {
  const bytes = Buffer.from(value, "base64");
  if (bytes.toString("base64") !== value) throw new Error("Invalid base64 in updater signature or key");
  return bytes;
}

function lines(value) {
  return decode(value.trim()).toString("utf8").trimEnd().split(/\r?\n/);
}

export function updaterKey() {
  const config = JSON.parse(readFileSync(new URL("../client/desktop/src-tauri/tauri.conf.json", import.meta.url), "utf8"));
  return config.plugins.updater.pubkey;
}

export async function fileSha256(file) {
  const hash = createHash("sha256");
  for await (const chunk of createReadStream(file)) hash.update(chunk);
  return hash.digest("hex");
}

// Tauri's ED (prehashed minisign) format authenticates the payload and the
// trusted comment separately. The version is part of the signed comment.
export async function verifyUpdater(file, signature, version, pubkey = updaterKey()) {
  const key = decode(lines(pubkey)[1]);
  const fields = lines(signature);
  const packet = decode(fields[1]);
  const prefix = "trusted comment: ";
  if (key.length !== 42 || key.toString("latin1", 0, 2) !== "Ed" || fields.length !== 4 ||
      packet.length !== 74 || packet.toString("latin1", 0, 2) !== "ED" ||
      !packet.subarray(2, 10).equals(key.subarray(2, 10)) || !fields[2].startsWith(prefix)) {
    throw new Error("Wrong updater key or signature format");
  }
  const publicKey = createPublicKey({ format: "jwk", key: { kty: "OKP", crv: "Ed25519", x: key.subarray(10).toString("base64url") } });
  const sig = packet.subarray(10);
  const comment = fields[2].slice(prefix.length);
  const versions = comment.split("\t").filter(item => item.startsWith("version:"));
  if (versions.length !== 1 || versions[0] !== "version:" + version ||
      !verify(null, Buffer.concat([sig, Buffer.from(comment)]), publicKey, decode(fields[3]))) {
    throw new Error("Invalid signed updater version or comment");
  }
  const digest = createHash("blake2b512");
  for await (const chunk of createReadStream(file)) digest.update(chunk);
  if (!verify(null, digest.digest(), publicKey, sig)) throw new Error("Invalid updater payload signature for " + file);
}

// Inventory paths are supplied by the allowlisted manifest reader in the
// wrapper, never by SHA256SUMS.txt. Do not follow names in a downloaded list.
export async function verifyInventory(version, files) {
  if (normalizeVersion(version) !== version) throw new Error("Non-canonical client version");
  if (new Set(files).size !== files.length || files.filter(name => name.endsWith(".sig")).length !== 4) {
    throw new Error("Expected four signed updates and distinct assets");
  }
  const hashes = new Map();
  for (const file of [...files].sort()) {
    if (!/^(downloads|updates\/stable)\/jieshangai-[a-zA-Z0-9._-]+$/.test(file)) throw new Error("Invalid asset name");
    const stat = lstatSync(file);
    if (!stat.isFile() || !stat.size || stat.size > 4 * 1024 ** 3) throw new Error("Invalid asset or size for single upload: " + file);
    hashes.set(file, await fileSha256(file));
  }
  const records = [...hashes].map(([file, hash]) => hash + "  " + file);
  if (records.join("\n") + "\n" !== readFileSync("SHA256SUMS.txt", "utf8")) throw new Error("Release checksum inventory mismatch");
  // With NSIS the standard download IS the signed updater. The independently
  // signed full installer is distributed under the separate -offline name.
  for (const [arch, platform] of [["x64", "x86_64"], ["arm64", "aarch64"]]) {
    const signed = hashes.get("updates/stable/jieshangai-" + version + "-windows-" + platform + ".exe");
    if (signed && signed !== hashes.get("downloads/jieshangai-" + version + "-win-" + arch + ".exe")) {
      throw new Error("Download does not match signed Windows update for " + arch);
    }
  }
  for (const file of files.filter(f => f.endsWith(".sig"))) {
    await verifyUpdater(file.slice(0, -4), readFileSync(file, "utf8"), version);
  }
}

if (import.meta.main ?? (process.argv[1] && existsSync(process.argv[1]) && realpathSync(process.argv[1]) === fileURLToPath(import.meta.url))) {
  const [arg, ...args] = process.argv.slice(2);
  if (arg === "--previous") {
    const [version, previous] = args;
    const before = JSON.parse(readFileSync(previous, "utf8"));
    const order = compareVersions(version, before.version);
    if (order < 0) throw new Error("Refusing to replace a newer live client release");
    if (!order) {
      const after = JSON.parse(readFileSync("updates/stable/latest.json", "utf8"));
      if (!isDeepStrictEqual(before.platforms, after.platforms) ||
          !isDeepStrictEqual(before.offlineInstallers ?? {}, after.offlineInstallers ?? {})) {
        throw new Error("Cannot change release assets without a new version");
      }
    }
  } else {
    await verifyInventory(arg, args);
  }
}
