// Run only as the independent child of smoke-engine.mjs, after engine exit.
// No IPC, API key arguments, real accounts, registry writes or vendor binaries.
import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { readFileSync } from "node:fs";
import { basename, join, resolve } from "node:path";

const origin = process.argv[2];
assert.match(origin, /^http:\/\/127\.0\.0\.1:\d+$/);
const home = resolve(process.env.RELAY_HOME);
assert.ok(basename(home).startsWith("jieshangai-engine-smoke-") && process.env.HOME === home);
assert.ok(!process.env.JIESHANGAI_CODEX_KEY && !process.env.ANTHROPIC_AUTH_TOKEN);
const read = (...parts) => readFileSync(join(home, ...parts), "utf8").replaceAll("\r\n", "\n");
const claude = JSON.parse(read(".claude", "settings.json")).env;
assert.equal(claude.ANTHROPIC_BASE_URL, origin);
assert.equal(claude.USER_CUSTOM, "keep");
const config = read(".codex", "config.toml");
assert.match(config.split(/^\[/m)[0], /^model_provider = "jieshangai"$/m);
const provider = config.split("[model_providers.jieshangai]\n")[1]?.split(/^\[/m)[0];
assert.ok(provider?.split("\n").includes('base_url = "' + origin + '/v1"'));
assert.match(provider, /^env_key = "JIESHANGAI_CODEX_KEY"$/m);
assert.match(provider, /^wire_api = "responses"$/m);
assert.match(config, /^\[profiles\.work\]\napproval_policy = "on-request"$/m);

// Trial Windows profiles deliberately don't edit the real user environment.
// Check their persisted export only. On Unix, require a fresh shell to load it.
const codex = process.platform === "win32"
  ? read(".jieshangai", "codex.env").match(/^export JIESHANGAI_CODEX_KEY='([^'\n]+)'$/m)?.[1]
  : execFileSync("/bin/bash", ["--noprofile", "--norc", "-c",
    '. "$HOME/.bashrc" && printf %s "$JIESHANGAI_CODEX_KEY"'], { encoding: "utf8", timeout: 3000 });
for (const [name, key] of [["claude", claude.ANTHROPIC_AUTH_TOKEN], ["codex", codex]]) {
  assert.ok(key === "sk-smoke-" + name, name + " credentials unavailable after engine exit");
  const response = await fetch(origin + "/v1/models", {
    headers: { Authorization: "Bearer " + key }, redirect: "error", signal: AbortSignal.timeout(3000),
  });
  assert.equal(response.status, 200);
  assert.ok((await response.json()).data.length);
}
