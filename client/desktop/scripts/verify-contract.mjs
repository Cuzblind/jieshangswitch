#!/usr/bin/env node
import { readFileSync } from "node:fs";
import { posix } from "node:path";

const root = new URL("../../../", import.meta.url);
// Preserve line boundaries and quoted text while excluding commented-out code.
const quoted = /"(?:\\.|[^"\\])*"|`[^`]*`/g;
const commentOrString = new RegExp(`${quoted.source}|/\\*[\\s\\S]*?\\*/|//[^\\n]*`, "g");
const mask = text => text.replace(/[^\r\n]/g, " ");

function source(...segments) {
  const file = posix.join(...segments);
  return {
    file,
    code: readFileSync(new URL(file, root), "utf8").replace(commentOrString, token => (
      token.startsWith("/") ? mask(token) : token
    )),
  };
}

function requireMatch({ file, code }, pattern, field) {
  const match = pattern.exec(code);
  if (!match) throw new Error(`${file} · ${field}: expected ${pattern}`);
  return match;
}

function body(source, start, field) {
  const match = requireMatch(source, start, field);
  const open = match.index + match[0].length;
  const rest = source.code.slice(open);
  let depth = 1;
  for (const token of rest.matchAll(new RegExp(`${quoted.source}|[{}]`, "g"))) {
    if (token[0] === "{") depth++;
    if (token[0] === "}" && --depth === 0) {
      return { file: source.file, code: rest.slice(0, token.index) };
    }
  }
  throw new Error(`${source.file} · ${field}: unclosed block`);
}

function topLevel(code) {
  let depth = 0;
  let start = 0;
  let result = "";
  for (const token of code.matchAll(new RegExp(`${quoted.source}|[{}]`, "g"))) {
    if (token[0] === "{" && depth++ === 0) {
      result += code.slice(start, token.index + 1);
      start = token.index + 1;
    }
    if (token[0] === "}" && --depth === 0) {
      result += mask(code.slice(start, token.index));
      start = token.index;
    }
  }
  return result + code.slice(start);
}

function equal(file, field, actual, expected, reference) {
  if (actual !== expected) {
    throw new Error(`${file} · ${field}: found ${actual}, expected ${expected}${reference ? ` from ${reference}` : ""}`);
  }
}

function sameNames(file, field, actual, expected, reference) {
  const seen = new Set(actual);
  equal(file, `${field} duplicate entries`, actual.length - seen.size, 0);
  const wanted = new Set(expected);
  const missing = [...wanted].filter(name => !seen.has(name));
  const extra = [...seen].filter(name => !wanted.has(name));
  if (missing.length || extra.length) {
    throw new Error(`${file} · ${field}: missing [${missing}], extra [${extra}]${reference ? ` compared with ${reference}` : ""}`);
  }
}

function strings(text) {
  return [...text.matchAll(/"([\w-]+)"/g)].map(match => match[1]);
}

function goCases(code) {
  return [...topLevel(code).matchAll(/^\s*case\s+((?:"[\w-]+"\s*,\s*)*"[\w-]+")\s*:/gm)]
    .flatMap(match => strings(match[1]));
}

function goFields(source, field) {
  const { code } = body(source, new RegExp(`\\btype\\s+${field}\\s+struct\\s*{`), field);
  return [...topLevel(code).matchAll(/^\s*\w+[ \t]+([^\s]+)[ \t]+`json:"(\w+)(,omitempty)?"`/gm)]
    .map(([, type, name, optional]) => ({ name, type, optional: Boolean(optional) }));
}

function tsFields(source, field) {
  return tsObjectFields(body(source, new RegExp(`\\bexport\\s+interface\\s+${field}\\s*{`), field));
}

function tsObjectFields({ code }) {
  return [...topLevel(code).matchAll(/(?:^|;)\s*(\w+)(\?)?\s*:\s*([^;]+)(?=;|$)/gd)]
    .map(match => ({
      name: match[1], type: code.slice(...match.indices[3]).trim(), optional: Boolean(match[2]),
    }));
}

function crossCheckReply(go, engine) {
  const reply = goFields(go, "desktopReply");
  const readers = [...engine.code.matchAll(/\breply\s*(?:\.get\(\s*"([\w]+)"\s*\)|\[\s*"([\w]+)"\s*])/g)]
    .map(([, getKey, indexKey]) => getKey ?? indexKey);
  sameNames(engine.file, "desktopReply readers", [...new Set(readers)], reply.map(field => field.name), go.file);
  sameNames(go.file, "desktopReply JSON fields", reply.map(field => field.name), ["id", "state", "error", "mcpDetail"]);
  for (const { name, type, optional } of reply) {
    equal(go.file, `desktopReply.${name} type`, type, { state: "*DesktopState", mcpDetail: "*MCPServer" }[name] ?? "string", engine.file);
    equal(go.file, `desktopReply.${name} optional`, optional, true, engine.file);
  }
  requireMatch(engine, /let Some\(state\)\s*=\s*reply\.get\("state"\)\.filter\(\|s\| s\.is_object\(\)\)/, "desktopReply.state object reader");
  requireMatch(engine, /let Some\(id\)\s*=\s*reply\.get\("id"\)\.and_then\(Value::as_str\)/, "desktopReply.id string reader");
  requireMatch(engine, /let error\s*=\s*reply\.get\("error"\)\.and_then\(Value::as_str\)/, "desktopReply.error string reader");
}

function goWireType(rawType) {
  const type = rawType.replace(/^\*/, "");
  if (type.startsWith("[]")) return `${goWireType(type.slice(2))}[]`;
  if (/^(?:u?int(?:8|16|32|64)?|float(?:32|64))$/.test(type)) return "number";
  return {
    bool: "boolean",
    DesktopCatalogModel: "CatalogModel",
    DesktopClaudeSlots: "ClaudeSlots",
    UsageBilling: "{}",
    workspaceStatus: "{}",
    InstallFailure: "{}",
  }[type] ?? type;
}

function tsWireType(type) {
  const shape = topLevel(type).replace(/\{\s*}/g, "{}");
  return /^(?:"[^"]+"\s*\|\s*)+string$/.test(shape) ? "string" : shape;
}

function crossCheckDto(go, goName, ts, tsName, fields, { refinements = {}, rendererOptional = [], wireOnly = [] } = {}) {
  const dto = goFields(go, goName);
  sameNames(ts.file, tsName, [...fields.map(field => field.name), ...wireOnly], dto.map(field => field.name), go.file);
  for (const { name, type, optional } of dto) {
    if (wireOnly.includes(name)) continue;
    const tsField = fields.find(field => field.name === name);
    const wireType = goWireType(type);
    equal(ts.file, `${tsName}.${name} type`, tsWireType(tsField.type),
      wireType === "string" ? refinements[name] ?? wireType : wireType, go.file);
    equal(ts.file, `${tsName}.${name} optional`, tsField.optional, optional || rendererOptional.includes(name), go.file);
  }
}

function crossCheckNestedDtos(ts, tsState) {
  const runtime = name => source("client/runtime", name);
  const app = runtime("app.go");
  const catalog = runtime("tool_gui_config.go");
  const toolFailure = runtime("tool_failure.go");
  const getObject = (fields, name) => {
    const type = fields.find(field => field.name === name)?.type ?? "";
    return tsObjectFields(body({ file: ts.file, code: type }, /{/, name));
  };
  const checkInterface = (go, goName, tsName = goName, options) =>
    crossCheckDto(go, goName, ts, tsName, tsFields(ts, tsName), options);
  const checkObject = (go, goName, parent, name, options) => {
    const fields = getObject(parent, name);
    crossCheckDto(go, goName, ts, goName, fields, options);
    return fields;
  };

  checkInterface(runtime("gateway_http.go"), "GatewayCheck");
  checkInterface(app, "UsageSnapshot", "UsageSnapshot", { refinements: { range: "UsageRange" } });
  checkInterface(app, "UsageHeatmapDay");
  checkInterface(app, "UsageLogRow");
  checkObject(app, "UsageBilling", tsFields(ts, "UsageLogRow"), "billing");
  checkInterface(catalog, "DesktopCatalogPayload", "CatalogSnapshot");
  checkInterface(catalog, "DesktopCatalogModel", "CatalogModel");
  checkInterface(catalog, "DesktopClaudeSlots", "ClaudeSlots");
  checkInterface(runtime("prompts.go"), "Prompt");
  // Source records install provenance for the engine. The renderer does not consume it.
  checkInterface(runtime("skills.go"), "Skill", "Skill", { refinements: { origin: "Agent" }, wireOnly: ["source"] });

  const tools = getObject(tsState, "tools");
  crossCheckDto(runtime("tool_manager.go"), "ToolStatus", ts, "ToolStatus", tools, {
    refinements: { agent: "Agent" }, rendererOptional: ["inspected", "guiInspected"],
  });
  checkObject(runtime("workspace.go"), "workspaceStatus", tools, "workspace");
  const status = tsFields(ts, "ComponentStatus");
  crossCheckDto(toolFailure, "ComponentStatus", ts, "ComponentStatus", status, {
    refinements: { operation: '"install" | "update"' }, rendererOptional: ["phase", "message", "updatedAt"],
  });
  checkObject(toolFailure, "InstallFailure", status, "failure", { rendererOptional: ["retryable"], wireOnly: ["stage", "source", "detail"] });
}

function crossCheckActions(policy, native, ts, go, goApp) {
  const variants = body(policy, /pub enum Action\s*{/, "Action");
  requireMatch(policy, /#\[serde\(rename_all\s*=\s*"kebab-case"\)\]\s*pub enum Action\b/, "Action serde naming");
  const names = body(policy, /pub fn name\(self\)[^{]*{/, "Action::name()");
  const pairs = [...names.code.matchAll(/Self::(\w+)\s*=>\s*"([\w-]+)"/g)];
  const nameByVariant = new Map(pairs.map(([, variant, name]) => [variant, name]));
  sameNames(policy.file, "Action::name() variants", pairs.map(([, variant]) => variant),
    [...variants.code.matchAll(/\b(\w+)\s*,/g)].map(([, variant]) => variant), "enum Action");
  for (const [variant, name] of nameByVariant) {
    const serdeName = variant.replace(/([A-Z])/g, "-$1").slice(1).toLowerCase();
    equal(policy.file, `Action::${variant} wire name`, name, serdeName);
  }
  const rustNames = [...nameByVariant.values()];
  equal(policy.file, "Action count", rustNames.length, 58);
  const tsUnion = requireMatch(ts, /export type Action\s*=([^;]+);/, "Action");
  sameNames(ts.file, "Action", strings(tsUnion[1]), rustNames, policy.file);
  const clipboard = ["copy-qq", "copy-email", "copy-report", "copy-first-prompt"];
  const nativeAction = body(native, /async fn desktop_action\([^]*?\)\s*->\s*Result<Value, String>\s*{/, "desktop_action");
  const beforeDispatch = requireMatch(nativeAction, /([^]*?)\.request\(json!\(/, "desktop_action engine dispatch")[1];
  const handled = [...beforeDispatch.matchAll(/\bAction::(\w+)/g)].map(([, variant]) => nameByVariant.get(variant));
  sameNames(native.file, "native-only clipboard actions", handled, clipboard, policy.file);
  const desktopAction = body(go, /func \(a \*App\) DesktopAction\([^)]*\) error\s*{/, "DesktopAction");
  const dispatch = body(desktopAction, /r\s*=\s*a\.reserveDesktopRequest\(r\)\s*switch r\.Action\s*{/, "DesktopAction dispatcher");
  const admission = body(desktopAction, /switch r\.Action\s*{/, "DesktopAction agent admission");
  const serve = body(go, /func \(a \*App\) ServeDesktop\([^)]*\) error\s*{/, "ServeDesktop");
  const dispatchNames = goCases(dispatch.code);
  sameNames(go.file, "DesktopAction cases", dispatchNames,
    [...rustNames.filter(name => !clipboard.includes(name)), "connect-ticket"], policy.file);
  const internal = [...serve.code.matchAll(/if r\.Action\s*==\s*"([\w-]+)"/g)].map(([, name]) => name);
  sameNames(go.file, "ServeDesktop special actions", internal, ["state", "refresh", "cancel-install", "mcp-list"]);
  requireMatch(serve, /r\.Action == "mcp-list" && r\.PromptID != ""\s*{\s*detail, err := readMCPDetail\(r.Agent, r.PromptID\)/, "single masked MCP detail reply");
  requireMatch(ts, /invoke<McpServer>\("desktop_action", { action: "mcp-list", agent, confirm: false, promptId }\)/, "single MCP detail reader");
  requireMatch(serve, /if r\.Action\s*==\s*"state"\s*{\s*emit\(r\.ID, ""\)\s*continue/, "internal state reply");
  requireMatch(native, /json!\(\s*{\s*"action"\s*:\s*"connect-ticket"\s*,\s*"ticket"\s*:\s*ticket\s*,\s*"agent"\s*:\s*agent/, "internal connect-ticket request");
  const agents = strings(requireMatch(ts, /export type Agent\s*=([^;]+);/, "Agent")[1]);
  sameNames(policy.file, "valid_agent()", strings(body(policy, /pub fn valid_agent\([^)]*\)[^{]*{/, "valid_agent").code), agents, ts.file);
  sameNames(goApp.file, "validAgent()", strings(body(goApp, /func validAgent\([^)]*\) bool\s*{/, "validAgent").code), agents, ts.file);
  requireMatch(admission, /default:\s*if !validAgent\(r\.Agent\)\s*{\s*return errors\.New\(/, "agent-required fallback");
  requireMatch(nativeAction, /!policy::valid_agent\(value\)\)\s*\|\|\s*\(action\.requires_agent\(\) && agent\.is_none\(\)\)/, "requires_agent() enforcement");
  const requires = body(policy, /pub fn requires_agent\(self\)[^{]*{/, "requires_agent()");
  const pattern = requireMatch(requires, /^\s*matches!\(\s*self,\s*(Self::\w+(?:\s*\|\s*Self::\w+)*)\s*\)\s*$/, "requires_agent() members");
  const required = [...pattern[1].matchAll(/Self::(\w+)/g)].map(([, variant]) => nameByVariant.get(variant));
  const optional = goCases(admission.code);
  sameNames(go.file, "agent-optional cases", optional, optional.filter(name => dispatchNames.includes(name)));
  sameNames(policy.file, "requires_agent()", [...required, "connect-ticket"],
    dispatchNames.filter(name => !optional.includes(name)), go.file);
  console.log(`[contract] ${rustNames.length} public actions, 4 native clipboard handlers, 2 engine-only actions and ${required.length} required-agent actions agree.`);
  return { ...nativeAction, params: requireMatch(native, /async fn desktop_action\(([^]*?)\)\s*->/, "desktop_action parameters")[1] };
}

function crossCheckFields(policy, nativeAction, ts, go, mcpGo, engine) {
  const request = goFields(go, "DesktopRequest");
  const outbound = requireMatch(nativeAction, /\.request\(json!\(\s*{([^]*?)}\s*\)\)/, "Rust request payload")[1];
  const nativeKeys = [...outbound.matchAll(/"([\w]+)"\s*:/g)].map(([, key]) => key);
  requireMatch(engine, /request\["id"\]\s*=\s*json!\(id\)/, "request ID injection");
  sameNames(go.file, "DesktopRequest JSON fields", request.map(field => field.name),
    [...nativeKeys, "id", "ticket"], nativeAction.file);

  for (const { name, type } of request) {
    if (["id", "ticket", "skillZip"].includes(name)) continue;
    const rustName = name.replace(/[A-Z]/g, letter => `_${letter.toLowerCase()}`);
    const rustType = { action: "Action", confirm: "bool", mcp: "Option<policy::McpServer>" }[name] ?? "Option<String>";
    requireMatch({ file: nativeAction.file, code: nativeAction.params },
      new RegExp(`\\b${rustName}:\\s*${rustType}\\s*,`), `desktop_action.${name}`);
    equal(go.file, `DesktopRequest.${name} type`, type, { confirm: "bool", mcp: "*MCPServer" }[name] ?? "string");
  }

  const state = goFields(go, "DesktopState");
  const tsState = tsFields(ts, "DesktopState");
  const nativeState = { engineReady: "boolean", engineError: "string", revision: "number" };
  const nativeFields = Object.keys(nativeState);
  const rustStateKeys = [...engine.code.matchAll(/\b(?:state|cache)\["(\w+)"\]\s*=/g)].map(([, key]) => key);
  sameNames(engine.file, "native DesktopState fields", [...new Set(rustStateKeys)], nativeFields);
  sameNames(ts.file, "DesktopState JSON fields", tsState.map(field => field.name),
    [...state.map(field => field.name), ...nativeFields], go.file);
  const initialState = body(engine, /cache:\s*Mutex::new\(\s*json!\(\s*{/, "initial DesktopState cache");
  const required = [...topLevel(initialState.code).matchAll(/"(\w+)"\s*:/g)]
    .map(([, key]) => key).filter(key => !Object.hasOwn(nativeState, key));
  sameNames(ts.file, "DesktopState required during startup", tsState.filter(field => !field.optional).map(field => field.name), required, engine.file);
  const stateTypes = {
    bool: "boolean",
    uint64: "number",
    "[]string": "string[]",
    "[]AgentStatus": "Assistant[]",
    "*Balance": "{}",
    "*WorkspaceInfo": "WorkspaceInfo",
    "*TodayUsageSummary": "TodayUsageSummary",
    "*UsageSnapshot": "UsageSnapshot",
    "map[string]*DesktopCatalogPayload": "Partial<Record<Agent, CatalogSnapshot>>",
    "[]ToolStatus": "Array<{}>",
    "[]GatewayCheck": "GatewayCheck[]",
    "[]InstallTask": "Array<{}>",
    UpdateCheckState: "{}",
    "map[string][]Prompt": "Partial<Record<Agent, Prompt[]>>",
    "map[string][]MCPServer": "Partial<Record<Agent, McpServer[]>>",
    "map[string][]Skill": "Partial<Record<Agent, Skill[]>>",
    "*RemoteSkillsCatalog": "RemoteSkillsCatalog",
  };
  for (const { name, optional, type } of state) {
    const tsField = tsState.find(field => field.name === name);
    equal(ts.file, `DesktopState.${name} type`, tsWireType(tsField.type), stateTypes[type] ?? type, go.file);
    if (optional) equal(ts.file, `DesktopState.${name} optional`, tsField.optional, true, go.file);
  }
  for (const [name, type] of Object.entries(nativeState)) {
    equal(ts.file, `DesktopState.${name} type`, tsState.find(field => field.name === name).type, type, engine.file);
  }
  crossCheckReply(go, engine);
  crossCheckNestedDtos(ts, tsState);

  requireMatch(policy, /#\[serde\(deny_unknown_fields\)\]\s*pub struct McpServer\b/, "McpServer denies unknown fields");
  const rustMcp = body(policy, /pub struct McpServer\s*{/, "McpServer");
  const rustMcpFields = [...rustMcp.code.matchAll(/((?:#\[serde\([^\n]*\)\]\s*)*)pub\s+(\w+):\s*(.*),/g)]
    .map(([, attrs, name, type]) => ({
      name: /rename\s*=\s*"(\w+)"/.exec(attrs)?.[1] ?? name,
      type, optional: attrs.includes("default"),
    }));
  const goMcp = goFields(mcpGo, "MCPServer");
  const tsMcp = tsFields(ts, "McpServer");
  const mcpInput = strings(requireMatch(ts, /export type McpInput\s*=\s*Pick<McpServer,([^>]+)>/, "McpInput")[1]);
  sameNames(ts.file, "McpInput", mcpInput, rustMcpFields.map(field => field.name), policy.file);
  sameNames(ts.file, "McpServer", tsMcp.map(field => field.name), goMcp.map(field => field.name), mcpGo.file);
  sameNames(mcpGo.file, "MCPServer state-only fields", goMcp.map(field => field.name).filter(name => !mcpInput.includes(name)),
    ["enabled", "conflict", "external", "summaryOnly"]);
  for (const { name, optional, type } of goMcp) {
    const stateField = tsMcp.find(field => field.name === name);
    const tsType = { bool: "boolean", "[]string": "string[]", "map[string]string": "Record<string, string>" }[type] ?? type;
    equal(ts.file, `McpServer.${name} type`, name === "type" ? strings(stateField.type).join("|") : stateField.type,
      name === "type" ? "stdio|http|sse" : tsType, mcpGo.file);
    equal(ts.file, `McpServer.${name} optional`, stateField.optional, optional, mcpGo.file);
    const input = rustMcpFields.find(field => field.name === name);
    if (input) {
      const rustType = { string: "String", "[]string": "Vec<String>", "map[string]string": "BTreeMap<String, String>" }[type];
      equal(policy.file, `McpServer.${name} type`, input.type, rustType, mcpGo.file);
      equal(policy.file, `McpServer.${name} serde default`, input.optional, optional || name === "id");
    }
  }
  const transport = body(mcpGo, /switch s\.Type\s*{/, "validateMCP transport switch");
  sameNames(mcpGo.file, "MCPServer transport cases", goCases(transport.code), ["stdio", "http", "sse"], ts.file);
  console.log(`[contract] ${request.length} request fields, ${tsState.length} state fields, the reply envelope and nested DTOs agree.`);
}

function checkLimits(nativeAction, policy, engine, go, ipc, mcp, prompts, skills, workDir, flow) {
  function number(source, pattern, field) {
    return Number(requireMatch(source, pattern, field)[1]);
  }
  function limit(source, pattern, field, expected, reference) {
    equal(source.file, field, number(source, pattern, field), expected, reference);
  }
  const serve = body(go, /func \(a \*App\) ServeDesktop\([^)]*\) error\s*{/, "ServeDesktop frame");
  const frame = number(ipc, /^[ \t]*desktopRequestLimit\s*=\s*(\d+)\s*<<\s*10[ \t]*$/m, "desktopRequestLimit KiB");
  equal(ipc.file, "desktopRequestLimit KiB", frame, 256);
  const replyFrame = number(ipc, /^[ \t]*desktopReplyLimit\s*=\s*(\d+)\s*<<\s*10[ \t]*$/m, "desktopReplyLimit KiB");
  requireMatch(engine, /let mut reader\s*=\s*BufReader::new\(stdout\)/, "Rust stdout reply reader");
  const [, count, multiplier = "1"] = requireMatch(engine,
    /reader\s*\.by_ref\(\)\s*\.take\(\s*(\d+)(?:\s*\*\s*(\d+))?\s*\)\s*\.read_until\(b'\\n', &mut bytes\)/,
    "Rust stdout reply read cap");
  const rustReplyCap = Number(count) * Number(multiplier);
  if (replyFrame * 1024 > rustReplyCap) {
    throw new Error(`${ipc.file} · desktopReplyLimit: ${replyFrame * 1024} bytes exceeds ${engine.file} stdout cap of ${rustReplyCap} bytes`);
  }
  requireMatch(serve, /readDesktopLine\(reader, line\)/, "bounded request line reader");
  requireMatch(serve, /d\.DisallowUnknownFields\(\)/, "DesktopRequest rejects unknown fields");
  const encode = body(engine, /fn encode_request\([^)]*\)[^{]+{/, "encoded request");
  limit(encode, /if frame\.len\(\) > (\d+) \* 1024/, "encoded request KiB", frame, ipc.file);
  requireMatch(encode, /let mut frame\s*=\s*serde_json::to_vec\(&request\)[^;]*;[^]*?return Err\([^]*?frame\.push\(b'\\n'\)/, "bounded JSON Lines request framing");
  requireMatch(engine, /let frame = encode_request\(request\)\?;/, "use bounded JSON encoder");
  limit(serve, /len\(r\.ID\) > (\d+)/, "request ID bytes", 64);
  const promptKiB = number(prompts, /maxPromptContent\s*=\s*(\d+)\s*\*\s*1024/, "prompt content KiB");
  limit(nativeAction, /content\.len\(\) > (\d+)\s*\*\s*1024/, "prompt content KiB", promptKiB, prompts.file);
  limit(nativeAction, /name\.chars\(\)\.count\(\) > (\d+)/, "prompt name characters",
    number(prompts, /maxPromptName\s*=\s*(\d+)/, "prompt name characters"), prompts.file);
  requireMatch(prompts, /len\(\[\]rune\(name\)\) > maxPromptName|utf8\.RuneCountInString\(name\) > maxPromptName/, "prompt name units");
  requireMatch(prompts, /len\(content\) > maxPromptContent/, "prompt content enforcement");
  limit(nativeAction, /prompt_id\.len\(\) > (\d+)/, "prompt ID bytes", 64);
  const dir = body(policy, /pub fn skill_dir_fits\([^)]*\)[^{]*{/, "skill_dir_fits");
  const runes = number(skills, /const maxSkillDirRunes\s*=\s*(\d+)/, "maxSkillDirRunes");
  requireMatch(skills, /utf8\.RuneCountInString\(dir\) > maxSkillDirRunes/, "skill directory length enforcement");
  limit(dir, /dir\.chars\(\)\.count\(\) <= (\d+)/, "skill directory characters", runes, skills.file);
  limit(dir, /dir\.len\(\) <= (\d+)/, "skill directory bytes", runes * 4, skills.file);
  for (const [field, expected] of [["tier", 32], ["mode", 16], ["range", 16], ["work_dir", 1024], ["approval", 64]]) {
    limit(nativeAction, new RegExp(`\\b${field}\\.len\\(\\) > (\\d+)`), `${field} bytes`, expected);
  }
  limit(workDir, /len\(trimmed\) > (\d+)/, "work directory bytes", 1024, nativeAction.file);
  const model = body(policy, /pub fn model_id_fits\([^)]*\)[^{]*{/, "model_id_fits");
  limit(model, /model\.len\(\) <= (\d+)/, "model ID bytes", 255);
  for (const field of ["model_id_fits", "skill_dir_fits", "McpServer::too_large"]) {
    requireMatch(nativeAction, new RegExp(`policy::${field}\\b`), `${field} enforcement`);
  }
  const goTicket = requireMatch(flow, /var reTicket = regexp\.MustCompile\(`\^\[A-Za-z0-9_-\]\{(\d+),(\d+)\}\$`\)/, "ticket alphabet and bytes");
  const nativeTicket = requireMatch(policy, /!\((\d+)\.\.=(\d+)\)\.contains\(&ticket\.len\(\)\)/, "ticket bytes");
  equal(policy.file, "ticket bytes", nativeTicket.slice(1).join("–"), goTicket.slice(1).join("–"), flow.file);
  requireMatch(policy, /b\.is_ascii_alphanumeric\(\)\s*\|\|\s*b == b'_'\s*\|\|\s*b == b'-'/, "ticket alphabet");

  const oversized = body(policy, /pub fn too_large\(&self\)[^{]*{/, "McpServer::too_large");
  const rustMcpLimits = [...oversized.code.matchAll(/(?:self\s*\.\s*)?(\w+)\.len\(\)\s*>\s*(\d+)/g)]
    .map(([, field, cap]) => `${field}=${cap}`);
  const validator = body(mcp, /func validateMCP\(s MCPServer\) error\s*{/, "validateMCP");
  const goMcpLimits = [
    "id=64", "k=64", "k=64", // ID travels via promptId on other operations. Both key regexes cap at 64 ASCII bytes.
    `name=${number(mcp, /reMCPName\s*=.*\{1,(\d+)\}/, "MCP name bytes")}`,
    `a=${number(validator, /!ok\(a, (\d+)\)/, "MCP argument bytes")}`,
    ...[...validator.code.matchAll(/!ok\(s\.(\w+), (\d+)\)/g)].map(([, field, cap]) => `${field.toLowerCase()}=${cap}`),
    ...[...validator.code.matchAll(/len\(s\.(\w+)\) > (\d+)/g)].map(([, field, cap]) => `${field.toLowerCase()}=${cap}`),
    ...[...validator.code.matchAll(/!ok\(v, (\d+)\)/g)].map(([, cap]) => `v=${cap}`),
  ];
  requireMatch(mcp, /reEnvName\s*=.*\{0,63\}/, "MCP environment key bytes");
  requireMatch(mcp, /reHeaderName\s*=.*\{1,64\}/, "MCP header key bytes");
  equal(policy.file, "MCP field limits", rustMcpLimits.sort().join(", "), goMcpLimits.sort().join(", "), mcp.file);

  const bytes = frame * 1024;
  const promptBytes = promptKiB * 1024;
  console.log(`[contract] JSON Lines: ${frame} KiB request, ${replyFrame} KiB Go reply, ${rustReplyCap / 1024} KiB Rust read cap.`);
  const outbound = requireMatch(nativeAction, /\.request\(json!\(\s*{([^]*?)}\s*\)\)/, "Rust request payload")[1];
  const envelope = Object.fromEntries([...outbound.matchAll(/"(\w+)"\s*:/g)].map(([, key]) => [key, ""]));
  const input = source("client/desktop/src/lib/mcp-import.ts");
  limit(input, /const wireLimit = (\d+) \* 1024/, "MCP request KiB", frame, ipc.file);
  const validatorTS = body(input, /function validateMcpSaveSize\([^)]*\)[^{]*{/, "MCP save request");
  const draft = body(validatorTS, /const request = JSON.stringify\(\{/, "MCP JSON envelope");
  sameNames(input.file, "MCP serialized request keys",
    [...topLevel(draft.code).matchAll(/^\s*(\w+):/gm)].map(([, name]) => name),
    ["id", ...Object.keys(envelope)], nativeAction.file);
  requireMatch(validatorTS, /encoder\.encode\(request\)\.length > wireLimit/, "MCP aggregate request size check");
  const wireBytes = fields => Buffer.byteLength(JSON.stringify({
    ...envelope, id: "9".repeat(64), agent: "claude", confirm: false, mcp: null, ...fields,
  }));
  const promptFrame = char => wireBytes({
    action: "prompt-save", promptId: "p".repeat(64), name: "名".repeat(80), content: char.repeat(promptBytes),
  });
  equal(go.file, "plain maximum-size prompt fits JSON line", promptFrame("a") <= bytes, true);
  const mcpLimit = Object.fromEntries(goMcpLimits.map(entry => {
    const [name, cap] = entry.split("=");
    return [name, Number(cap)];
  }));
  const mcpFrame = char => wireBytes({
    action: "mcp-save",
    mcp: {
      id: "m".repeat(mcpLimit.id), name: "m".repeat(mcpLimit.name), type: "stdio",
      command: "c".repeat(mcpLimit.command), cwd: "d".repeat(mcpLimit.cwd), url: "", headers: {},
      args: Array(mcpLimit.args).fill(char.repeat(mcpLimit.a)),
      env: Object.fromEntries(Array.from({ length: mcpLimit.env }, (_, i) => [
        `V${i}`.padEnd(mcpLimit.k, "_"), char.repeat(mcpLimit.v),
      ])),
    },
  });
  equal(go.file, "escaped maximum-size prompt fits JSON line", promptFrame("\u0001") <= bytes, true);
  const oversizedFrames = [mcpFrame("a"), mcpFrame("\u0001")].filter(size => size > bytes);
  if (oversizedFrames.length) {
    console.log("[contract] MCP aggregate limit checked in UI and Rust. Oversized fixtures (" +
      oversizedFrames.join(", ") + " bytes) exceed the " + bytes + "-byte cap.");
  }
}

try {
  const policy = source("client/desktop/src-tauri/src/policy.rs");
  const native = source("client/desktop/src-tauri/src/lib.rs");
  const engine = source("client/desktop/src-tauri/src/engine.rs");
  const ts = source("client/desktop/src/lib/desktop.ts");
  const go = source("client/runtime/desktop.go");
  const ipc = source("client/runtime/desktop_ipc.go");
  const mcp = source("client/runtime/mcp.go");
  const nativeAction = crossCheckActions(policy, native, ts, go, source("client/runtime/app.go"));
  crossCheckFields(policy, nativeAction, ts, go, mcp, engine);
  checkLimits(nativeAction, policy, engine, go, ipc, mcp, source("client/runtime/prompts.go"),
    source("client/runtime/skills.go"), source("client/runtime/workdir.go"), source("client/runtime/flow.go"));
  console.log("[contract] PASS");
} catch (error) {
  console.error(`[contract] FAIL: ${error.message}`);
  process.exitCode = 1;
}
