#!/usr/bin/env bash
# 接上AI · Mac / Linux 安装脚本草稿（本地，不部署）
#
# 正式形态：curl -fsSL https://jieshangai.com/i/{token} | bash
# 管道本身看不到网址。服务端接入前，助手种类和短期凭证从下面几处读取
# （先到先用，空着的才用下一处）：
#   1. 环境变量 RELAY_AGENT、RELAY_TOKEN
#   2. 第一个参数：完整网址，或查询串 agent=claude&token=...
#   3. RELAY_INSTALL_URL
#   4. RELAY_QUERY，其次 QUERY_STRING
# 写入配置的内容默认就是这份短期凭证（可假）。若已设置 RELAY_SECRET，则改写它。
# 网关 /i/{token} 下发时会注入 RELAY_CLAIM=1 与 RELAY_SITE_ORIGIN：脚本向
# POST /api/install/claim 领取一次连接凭证，并向 /api/install/progress 回报进度
# （beat 1..5 / done / failed），最后用 GET /v1/models 测一次连接。
# 这些值都不会打到屏幕上。
set +x
if [ -z "${BASH_VERSION:-}" ]; then
  printf '%s\n' '请用 bash 打开命令窗口再粘贴一次。'
  exit 1
fi
set -euo pipefail
umask 077

CLAUDE_INSTALL_URL='https://claude.ai/install.sh'
CODEX_INSTALL_URL='https://chatgpt.com/codex/install.sh'
PROVIDER_ID='jieshangai'
CODEX_ENV_NAME='JIESHANGAI_CODEX_KEY'
DEFAULT_CODEX_MODEL='gpt-5.6-sol'
MARKER_START='# jieshangai-provider-start'
MARKER_END='# jieshangai-provider-end'
RC_START='# jieshangai-connection-start'
RC_END='# jieshangai-connection-end'
MODEL_TAG='# jieshangai-model'
CATALOG_TAG='# jieshangai-catalog'
MANIFEST_HEADER='# jieshangai backup manifest v1'
CLAUDE_ORIGIN_PREFIX='# jieshangai Claude origin: '
REPORT_TOKEN=''
REPORT_ORIGIN=''
INSTALL_LOCK=''

say() { printf '%s\n' "$*"; }

conf_root() {
  if [ -n "${RELAY_HOME:-}" ]; then
    printf '%s' "$RELAY_HOME"
  else
    printf '%s' "${HOME:?}"
  fi
}


# Check paths before touching managed files.
check_contained_file() {
  local path=$1 parent=${1%/*}
  if [ "$parent" != "$CONF_ROOT" ]; then
    [ ! -L "$parent" ] && { [ ! -e "$parent" ] || [ -d "$parent" ]; } || return 1
  fi
  [ ! -L "$path" ] && { [ ! -e "$path" ] || [ -f "$path" ]; }
}

resolve_managed_path() {
  local key=${1//\\/\/}
  case "/$key/" in */../*) return 1 ;; esac
  case "$key" in
    [a-zA-Z]:/*|//*)
      have_cmd cygpath || return 1
      key=$(cygpath -au "$key") || return 1
      ;;
  esac
  case "$key" in
    /*)
      case "$key" in
        "$CONF_ROOT"/*) key=${key#"$CONF_ROOT"/} ;;
        *) return 1 ;;
      esac
      ;;
  esac
  case "$key" in
    .claude/settings.json|.codex/config.toml|.bashrc|.zshrc)
      printf '%s\n' "$key" ;;
    *) return 1 ;;
  esac
}

manifest_lines() {
  local path=$1 rows rel had orig written key seen=''
  check_contained_file "$path" || return 1
  [ -f "$path" ] || return 0
  rows=$(LC_ALL=C awk -F '\t' '
    { sub(/\r$/, "") }
    /^#/ || /^$/ { next }
    NF != 4 || $2 !~ /^[01]$/ { exit 1 }
    { for (i = 3; i <= 4; i++) {
        if ($i != "-" && (length($i) != 64 || $i !~ /^[0-9a-fA-F]+$/)) exit 1
      }
      print
    }' "$path") || return 1
  [ -n "$rows" ] || return 0
  while IFS=$'\t' read -r rel had orig written; do
    [ -n "$rel" ] || return 1
    key=$(resolve_managed_path "$rel") || return 1
    orig=$(printf '%s' "$orig" | tr 'A-F' 'a-f') || return 1
    written=$(printf '%s' "$written" | tr 'A-F' 'a-f') || return 1
    case "$seen" in *"|$key|"*) return 1 ;; esac
    seen="$seen|$key|"
    printf '%s\t%s\t%s\t%s\n' "$key" "$had" "$orig" "$written" || return 1
  done <<<"$rows"
}

set_conf_root() {
  CONF_ROOT=$(conf_root) || return 1
  case "$CONF_ROOT" in /*) ;; *) CONF_ROOT="$PWD/$CONF_ROOT" ;; esac
  if [ -d "$CONF_ROOT" ]; then
    CONF_ROOT=$(cd -P -- "$CONF_ROOT" && pwd -P) || return 1
  fi
  CONF_ROOT=${CONF_ROOT%/}
}

preflight() {
  local agent=$1 name path selected=() shared=(backup-manifest.tsv install-stamp.json install-error.log)
  case "$agent" in
    claude) selected=("$CONF_ROOT/.claude/settings.json") ;;
    codex)
      selected=("$CONF_ROOT/.codex/config.toml" "$(pick_rc)")
      shared+=(codex.env)
      if [ -n "$CATALOG_CODEX_JSON" ] || [ "$CATALOG_STATUS" = 'withdrawn' ]; then
        shared+=(codex-catalog.json)
      fi
      ;;
  esac
  for path in ${selected[@]+"${selected[@]}"}; do
    check_contained_file "$path" && check_contained_file "$path.jieshangai.bak" || return 1
  done
  for name in "${shared[@]}"; do
    check_contained_file "$CONF_ROOT/.jieshangai/$name" || return 1
  done
  MANIFEST_ROWS=$(manifest_lines "$CONF_ROOT/.jieshangai/backup-manifest.tsv") || return 1
}

release_install_lock() {
  if [ -n "$INSTALL_LOCK" ]; then
    rmdir "$INSTALL_LOCK/owner.$$" 2>/dev/null && rmdir "$INSTALL_LOCK" 2>/dev/null || true
    INSTALL_LOCK=''
  fi
}

acquire_install_lock() {
  local lock="$CONF_ROOT/.jieshangai/install.lock" attempt owner pid
  mkdir -p "${lock%/*}" || return 1
  trap release_install_lock EXIT
  trap 'exit 129' HUP
  trap 'exit 130' INT
  trap 'exit 143' TERM
  for ((attempt = 0; attempt < 300; attempt++)); do
    if mkdir -- "$lock" 2>/dev/null; then
      if ! mkdir -- "$lock/owner.$$"; then
        rmdir "$lock" 2>/dev/null || true
        return 1
      fi
      INSTALL_LOCK=$lock
      return 0
    fi
    [ -d "$lock" ] && [ ! -L "$lock" ] || return 1
    # An empty lock may still be initializing. Reap only a known dead
    # owner's directory, then let its successful remover reap the lock.
    for owner in "$lock"/owner.*; do
      [ -d "$owner" ] && [ ! -L "$owner" ] || continue
      pid=${owner##*.}
      case "$pid" in ''|0|*[!0-9]*) continue ;; esac
      if ! kill -0 "$pid" 2>/dev/null && have_cmd ps; then
        if ! ps -p "$pid" -o pid= >/dev/null 2>&1 && rmdir -- "$owner" 2>/dev/null; then
          rmdir -- "$lock" 2>/dev/null || true
        fi
      fi
    done
    sleep 0.1
  done
  return 1
}

file_mode() {
  if [ -f "$1" ]; then
    local mode
    mode=$(stat -f '%Lp' "$1" 2>/dev/null) || mode=$(stat -c '%a' "$1") || return 1
    printf '%s\n' "$mode"
  else
    printf '%s\n' "$2"
  fi
}

publish_tmp() {
  local tmp=$1 path=$2
  if ! check_contained_file "$path" || ! mv -f "$tmp" "$path"; then
    rm -f "$tmp"
    return 1
  fi
}

write_file() {
  local path=$1 mode=$2 tmp
  tmp=$(mktemp "${path%/*}/.jieshangai.XXXXXX") || return 1
  if ! cat >"$tmp" || ! chmod "$mode" "$tmp"; then
    rm -f "$tmp"
    return 1
  fi
  publish_tmp "$tmp" "$path"
}

copy_file() {
  local src=$1 dst=$2 tmp
  tmp=$(mktemp "${dst%/*}/.jieshangai.XXXXXX") || return 1
  if ! cp -p "$src" "$tmp"; then
    rm -f "$tmp"
    return 1
  fi
  publish_tmp "$tmp" "$dst"
}

log_code() {
  local root code
  root=$CONF_ROOT
  code=$1
  mkdir -p "$root/.jieshangai" &&
    printf '%s\n' "$code" | write_file "$root/.jieshangai/install-error.log" 600
  report '' failed "$code"
}

claim_mode() { [ "${RELAY_CLAIM:-}" = '1' ]; }

# report <beat> <status> [error]: best effort, never fails the install.
report() {
  claim_mode || return 0
  [ -n "$REPORT_TOKEN" ] && [ -n "$REPORT_ORIGIN" ] || return 0
  command -v curl >/dev/null 2>&1 || return 0
  local beat=${1:-} status=${2:-running} err=${3:-} body
  case "$err" in *[!A-Za-z0-9_-]*) err='INSTALL_FAILED' ;; esac
  body="{\"token\":\"$REPORT_TOKEN\",\"status\":\"$status\",\"error\":\"$err\""
  if [ -n "$beat" ]; then
    body="$body,\"beat\":$beat"
  fi
  body="$body}"
  curl -fsS -m 10 -X POST -H 'Content-Type: application/json' \
    --data "$body" "$REPORT_ORIGIN/api/install/progress" >/dev/null 2>&1 || true
}

# claim_secret <origin> <token>: prints the relay credential once.
claim_secret() {
  local origin=$1 token=$2 resp key
  command -v curl >/dev/null 2>&1 || return 1
  resp=$(curl -fsS -m 20 -X POST -H 'Content-Type: application/json' \
    --data "{\"token\":\"$token\"}" "$origin/api/install/claim" 2>/dev/null) || return 1
  key=$(printf '%s' "$resp" | tr -d '\n' | sed -n 's/.*"key"[[:space:]]*:[[:space:]]*"\([A-Za-z0-9_-]*\)".*/\1/p')
  [ -n "$key" ] || return 1
  printf '%s' "$key"
}

# test_connection <origin> <secret>
test_connection() {
  curl -fsS -m 20 -o /dev/null -H "Authorization: Bearer $2" "$1/v1/models" 2>/dev/null
}

# fetch_install_catalog <origin> <secret> <agent> <root>: best-effort live catalog fetch
# Sets CATALOG_STATUS ('ok' | 'withdrawn' | ''), CATALOG_CLAUDE_PRIMARY, CATALOG_CLAUDE_SONNET,
# CATALOG_CLAUDE_OPUS, CATALOG_CLAUDE_HAIKU, CATALOG_CODEX_MODEL, CATALOG_CODEX_JSON.
# Network failures leave CATALOG_STATUS='' (preserve existing config); explicit server
# withdrawal (enabled=false or empty models) sets CATALOG_STATUS='withdrawn' so stale
# managed catalogs/slots are cleared on reinstall.
CATALOG_STATUS=''
CATALOG_CLAUDE_PRIMARY=''
CATALOG_CLAUDE_SONNET=''
CATALOG_CLAUDE_OPUS=''
CATALOG_CLAUDE_HAIKU=''
CATALOG_CODEX_MODEL=''
CATALOG_CODEX_JSON=''

fetch_install_catalog() {
  local origin=$1 secret=$2 agent=$3 root=$4 raw='' parsed=''
  claim_mode || return 0
  have_cmd curl && have_cmd python3 || return 0
  raw=$(curl -fsS -m 10 -H "Authorization: Bearer $secret" "$origin/api/install/catalog" 2>/dev/null) || return 0
  [ -n "$raw" ] || return 0
  parsed=$(RELAY_CATALOG_RAW="$raw" RELAY_CATALOG_AGENT="$agent" RELAY_CATALOG_ROOT="$root" python3 - <<'PY' 2>/dev/null
import json, os, re, sys

raw = os.environ.get("RELAY_CATALOG_RAW", "")
agent = os.environ.get("RELAY_CATALOG_AGENT", "")
root = os.environ.get("RELAY_CATALOG_ROOT", "")
re_model = re.compile(r"^[A-Za-z0-9._:/-]+$")

def clean(v):
    s = (v or "").strip() if isinstance(v, str) else ""
    return s if s and re_model.match(s) else ""

try:
    payload = json.loads(raw)
except Exception:
    sys.exit(0)

if not isinstance(payload, dict) or not payload.get("success"):
    sys.exit(0)
data = payload.get("data")
if not isinstance(data, dict):
    sys.exit(0)
models = data.get("models")
if not data.get("enabled") or not isinstance(models, list) or not models:
    print("CATALOG_STATUS=withdrawn")
    sys.exit(0)

print("CATALOG_STATUS=ok")
if agent == "claude":
    slots = data.get("claude_slots") if isinstance(data.get("claude_slots"), dict) else {}
    primary = clean(data.get("default_model")) or clean(slots.get("primary"))
    if not primary:
        primary = next(filter(None, (clean(item.get("id")) for item in models if isinstance(item, dict))), "")
    sonnet = clean(slots.get("sonnet")) or primary
    opus = clean(slots.get("opus")) or sonnet or primary
    haiku = clean(slots.get("haiku")) or sonnet or primary
    if primary and not primary.lower().startswith("claude"):
        sonnet = opus = haiku = primary
    # The aliases apply to named selections. Claude Code also needs the startup model.
    print(f"CLAUDE_PRIMARY={primary}")
    print(f"CLAUDE_SONNET={sonnet}")
    print(f"CLAUDE_OPUS={opus}")
    print(f"CLAUDE_HAIKU={haiku}")
elif agent == "codex":
    default_model = clean(data.get("default_model"))
    entries = []
    default_levels = [
        {"effort": "low", "description": "Faster responses with lighter reasoning"},
        {"effort": "medium", "description": "Balanced speed and reasoning depth"},
        {"effort": "high", "description": "Greater reasoning depth for complex tasks"},
    ]
    for i, item in enumerate(models):
        if not isinstance(item, dict):
            continue
        mid = clean(item.get("id"))
        if not mid:
            continue
        name = (item.get("display_name") or "").strip() if isinstance(item.get("display_name"), str) else ""
        if not name:
            name = mid
        ctx = item.get("context_window")
        if not isinstance(ctx, int) or ctx <= 0:
            ctx = 200000
        vis = (item.get("visibility") or "").strip().lower() if isinstance(item.get("visibility"), str) else ""
        if vis != "hide":
            vis = "list"
        vendor = (item.get("vendor") or "").strip() if isinstance(item.get("vendor"), str) else ""
        entry = {
            "slug": mid,
            "display_name": name,
            "default_reasoning_level": "medium",
            "supported_reasoning_levels": default_levels,
            "shell_type": "shell_command",
            "visibility": vis,
            "supported_in_api": True,
            "priority": i,
            "base_instructions": "",
            "supports_reasoning_summaries": True,
            "support_verbosity": False,
            "truncation_policy": {"mode": "tokens", "limit": 10000},
            "supports_parallel_tool_calls": True,
            "context_window": ctx,
            "experimental_supported_tools": [],
        }
        if vendor:
            entry["description"] = vendor + " via 接上AI"
        entries.append(entry)
    print(f"CODEX_MODEL={default_model}")
    if entries and root:
        print("CODEX_JSON=" + json.dumps({"models": entries}, ensure_ascii=True, separators=(",", ":"), allow_nan=False))
PY
  ) || return 0
  local line k v
  while IFS= read -r line; do
    k=${line%%=*}
    v=${line#*=}
    case "$k" in
      CATALOG_STATUS) CATALOG_STATUS=$v ;;
      CLAUDE_PRIMARY) CATALOG_CLAUDE_PRIMARY=$v ;;
      CLAUDE_SONNET) CATALOG_CLAUDE_SONNET=$v ;;
      CLAUDE_OPUS) CATALOG_CLAUDE_OPUS=$v ;;
      CLAUDE_HAIKU) CATALOG_CLAUDE_HAIKU=$v ;;
      CODEX_MODEL) CATALOG_CODEX_MODEL=$v ;;
      CODEX_JSON) CATALOG_CODEX_JSON=$v ;;
    esac
  done <<<"$parsed"

}

clear_log() {
  local root
  root=$(conf_root)
  rm -f "$root/.jieshangai/install-error.log"
}

trim() {
  local s=$1
  s=${s#"${s%%[![:space:]]*}"}
  s=${s%"${s##*[![:space:]]}"}
  printf '%s' "$s"
}

lower() { printf '%s' "$1" | tr '[:upper:]' '[:lower:]'; }

url_decode() {
  local s=${1//+/ }
  local out='' ch
  while [[ "$s" =~ ^([^%]*)%([0-9A-Fa-f]{2})(.*)$ ]]; do
    out+="${BASH_REMATCH[1]}"
    printf -v ch '%b' "\\x${BASH_REMATCH[2]}"
    out+="$ch"
    s=${BASH_REMATCH[3]}
  done
  printf '%s' "$out$s"
}

extract_query() {
  local raw=$1
  case "$raw" in
    *\?*)
      raw=${raw#*\?}
      raw=${raw%%\#*}
      printf '%s' "$raw"
      ;;
    *://*) ;;
    *=*) printf '%s' "$raw" ;;
  esac
}

extract_path_token() {
  local raw=$1 path
  case "$raw" in
    *://*)
      path=${raw%%\?*}
      path=${path%%\#*}
      case "$path" in
        */i/*)
          path=${path##*/i/}
          path=${path%%/*}
          url_decode "$path"
          ;;
      esac
      ;;
  esac
}

query_value() {
  local query=$1 want=$2 part key val
  query=${query#\?}
  [ -n "$query" ] || return 0
  set -f
  local IFS='&'
  for part in $query; do
    [ -n "$part" ] || continue
    key=${part%%=*}
    if [ "$part" = "$key" ]; then
      val=''
    else
      val=${part#*=}
    fi
    key=$(lower "$(url_decode "$key")")
    if [ "$key" = "$want" ]; then
      url_decode "$val"
      set +f
      return 0
    fi
  done
  set +f
}

fill_from_raw() {
  local raw=$1 query path_token q_agent q_token
  [ -n "$raw" ] || return 0
  query=$(extract_query "$raw")
  path_token=$(extract_path_token "$raw")
  q_agent=$(query_value "$query" agent)
  q_token=$(query_value "$query" token)
  if [ -z "$agent" ] && [ -n "$q_agent" ]; then
    agent=$(lower "$(trim "$q_agent")")
  fi
  if [ -z "$token" ]; then
    if [ -n "$q_token" ]; then
      token=$(trim "$q_token")
    elif [ -n "$path_token" ]; then
      token=$(trim "$path_token")
    fi
  fi
}

valid_token() {
  local t=$1
  [ -n "$t" ] || return 1
  [ "${#t}" -le 200 ] || return 1
  case "$t" in
    *[!A-Za-z0-9._~+/=-]*) return 1 ;;
  esac
  return 0
}

skip_cli() {
  local v
  v=$(lower "$(trim "${RELAY_SKIP_CLI:-}")")
  case "$v" in
    1|true|yes|y) return 0 ;;
    *) return 1 ;;
  esac
}

site_root() {
  local origin
  origin=$(trim "${RELAY_SITE_ORIGIN:-https://jieshangai.com}")
  origin=${origin%/}
  # Plain http only for a gateway on this machine (local testing); anywhere
  # else the one-time ticket and the key would cross the network unencrypted.
  case "$origin" in
    https://*) ;;
    http://127.0.0.1|http://127.0.0.1:*|http://localhost|http://localhost:*|http://\[::1\]|http://\[::1\]:*) ;;
    *) return 1 ;;
  esac
  case "$origin" in
    *[[:space:]]*|*[\'\"\\@]*) return 1 ;;
  esac
  case "$origin" in
    */v1) origin=${origin%/v1} ;;
  esac
  printf '%s' "$origin"
}

have_cmd() { command -v "$1" >/dev/null 2>&1; }

refresh_user_path() {
  local root dir
  root=$(conf_root)
  for dir in "$root/.local/bin" "${HOME:-}/.local/bin" "/opt/homebrew/bin" "/usr/local/bin"; do
    [ -n "$dir" ] && [ -d "$dir" ] || continue
    case ":$PATH:" in
      *":$dir:"*) ;;
      *) PATH="$dir:$PATH" ;;
    esac
  done
  export PATH
  hash -r 2>/dev/null || true
}

# --- backup manifest (same format as client/core/backup.go) ---
# ~/.jieshangai/backup-manifest.tsv: header line, then sorted
# <relpath>\t<had_original 0|1>\t<sha256 of .bak|->\t<sha256 of our last write|->
manifest_path() { printf '%s' "$CONF_ROOT/.jieshangai/backup-manifest.tsv"; }

file_sha() {
  if have_cmd sha256sum; then
    sha256sum <"$1" | awk '{print $1}'
  elif have_cmd shasum; then
    shasum -a 256 <"$1" | awk '{print $1}'
  else
    python3 -c 'import hashlib,sys; print(hashlib.sha256(open(sys.argv[1],"rb").read()).hexdigest())' "$1"
  fi
}

manifest_get() {
  local key=$1 rel had orig written
  while IFS=$'\t' read -r rel had orig written; do
    if [ "$rel" = "$key" ]; then
      printf '%s\t%s\t%s\t%s\n' "$rel" "$had" "$orig" "$written"
      return
    fi
  done <<<"$MANIFEST_ROWS"
  return 1
}

manifest_put() {
  local m rows origin_line=''
  m=$(manifest_path) || return 1
  MANIFEST_ROWS=$(manifest_lines "$m") || return 1
  if [ -n "${5:-}" ]; then
    origin_line="$CLAUDE_ORIGIN_PREFIX$5"
  elif [ -f "$m" ]; then
    origin_line=$(sed -n '/^# jieshangai Claude origin: /{p;q;}' "$m") || return 1
  fi
  rows=$(
    printf '%s\n' "$MANIFEST_ROWS" | awk -F '\t' -v k="$1" 'NF && $1 != k' &&
    printf '%s\t%s\t%s\t%s\n' "$1" "$2" "$3" "$4"
  ) || return 1
  rows=$(printf '%s\n' "$rows" | LC_ALL=C sort) || return 1
  {
    printf '%s\n' "$MANIFEST_HEADER"
    if [ -n "$origin_line" ]; then printf '%s\n' "$origin_line"; fi
    printf '%s\n' "$rows"
  } | write_file "$m" 600 || return 1
  MANIFEST_ROWS=$rows
}

backup_once() {
  local f=$1 rel bak had=0 orig=-
  rel=$(resolve_managed_path "${f#"$CONF_ROOT"/}") || return 1
  if manifest_get "$rel" >/dev/null; then return 0; fi
  bak="$f.jieshangai.bak"
  if [ ! -f "$bak" ] && [ -f "$f" ]; then
    copy_file "$f" "$bak" || return 1
  fi
  if [ -f "$bak" ]; then
    had=1
    orig=$(file_sha "$bak") || return 1
  fi
  manifest_put "$rel" "$had" "$orig" -
}

record_write() {
  local f=$1 rel line had orig written
  rel=$(resolve_managed_path "${f#"$CONF_ROOT"/}") || return 1
  line=$(manifest_get "$rel") || return 1
  IFS=$'\t' read -r rel had orig written <<<"$line" || return 1
  # Syncing the model does not make earlier user edits safe to discard.
  if [ -n "${3:-}" ] && [ "$written" != - ] && [ "$3" != "$written" ] && [ "$3" != "$orig" ]; then
    if [ -n "${2:-}" ]; then manifest_put "$rel" "$had" "$orig" "$written" "$2" || return 1; fi
    return 0
  fi
  written=$(file_sha "$f") || return 1
  manifest_put "$rel" "$had" "$orig" "$written" "${2:-}"
}

shell_quote() {
  local s=$1
  s=${s//\'/\'\\\'\'}
  printf "'%s'" "$s"
}

write_claude_settings() {
  local path=$1 base=$2 secret=$3 dir=${1%/*} previous=''
  mkdir -p "$dir" || return 1
  backup_once "$path" || return 1
  if [ -f "$path" ]; then previous=$(file_sha "$path") || return 1; fi
  if have_cmd python3; then
    if ! RELAY_SETTINGS_PATH="$path" \
      RELAY_SETTINGS_BASE="$base" \
      RELAY_SETTINGS_SECRET="$secret" \
      RELAY_SETTINGS_CATALOG_STATUS="${CATALOG_STATUS:-}" \
      RELAY_SETTINGS_PRIMARY="${CATALOG_CLAUDE_PRIMARY:-}" \
      RELAY_SETTINGS_SONNET="${CATALOG_CLAUDE_SONNET:-}" \
      RELAY_SETTINGS_OPUS="${CATALOG_CLAUDE_OPUS:-}" \
      RELAY_SETTINGS_HAIKU="${CATALOG_CLAUDE_HAIKU:-}" \
      python3 - <<'PY'
import json, os, sys, tempfile
path = os.environ["RELAY_SETTINGS_PATH"]
base = os.environ["RELAY_SETTINGS_BASE"]
secret = os.environ["RELAY_SETTINGS_SECRET"]
cat_status = os.environ.get("RELAY_SETTINGS_CATALOG_STATUS", "").strip()
m_primary = os.environ.get("RELAY_SETTINGS_PRIMARY", "").strip()
m_sonnet = os.environ.get("RELAY_SETTINGS_SONNET", "").strip()
m_opus = os.environ.get("RELAY_SETTINGS_OPUS", "").strip()
m_haiku = os.environ.get("RELAY_SETTINGS_HAIKU", "").strip()
tmp = None
try:
    data = {}
    if os.path.isfile(path) and os.path.getsize(path) > 0:
        with open(path, encoding="utf-8") as fh:
            data = json.load(fh)
    if not isinstance(data, dict):
        sys.exit(2)
    env = data.get("env")
    if not isinstance(env, dict):
        env = {}
    env["ANTHROPIC_BASE_URL"] = base
    env["ANTHROPIC_AUTH_TOKEN"] = secret
    env.pop("ANTHROPIC_API_KEY", None)
    env["CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC"] = "1"
    env["DISABLE_TELEMETRY"] = "1"
    env["DISABLE_ERROR_REPORTING"] = "1"
    if cat_status == "withdrawn":
        for k in ("ANTHROPIC_MODEL", "ANTHROPIC_DEFAULT_SONNET_MODEL", "ANTHROPIC_DEFAULT_OPUS_MODEL", "ANTHROPIC_DEFAULT_HAIKU_MODEL"):
            env.pop(k, None)
    elif m_primary:
        env["ANTHROPIC_MODEL"] = m_primary
        if m_sonnet:
            env["ANTHROPIC_DEFAULT_SONNET_MODEL"] = m_sonnet
        if m_opus:
            env["ANTHROPIC_DEFAULT_OPUS_MODEL"] = m_opus
        if m_haiku:
            env["ANTHROPIC_DEFAULT_HAIKU_MODEL"] = m_haiku
    data["env"] = env
    out = json.dumps(data, ensure_ascii=False, indent=2, allow_nan=False) + "\n"
    with tempfile.NamedTemporaryFile(mode="w", encoding="utf-8", dir=os.path.dirname(path), prefix=".settings.", delete=False) as fh:
        tmp = fh.name
        fh.write(out)
    os.chmod(tmp, 0o600)
    os.replace(tmp, path)
except Exception:
    sys.exit(1)
finally:
    if tmp is not None and os.path.exists(tmp):
        os.unlink(tmp)
PY
    then
      return 1
    fi
    record_write "$path" "$base" "$previous"
    return
  fi
  if [ -e "$path" ]; then
    log_code 'config-write-failed'
    return 1
  fi
  local qbase qsecret
  qbase=$(json_quote "$base") || return 1
  qsecret=$(json_quote "$secret") || return 1
  write_file "$path" 600 <<EOF
{
  "env": {
    "ANTHROPIC_BASE_URL": $qbase,
    "ANTHROPIC_AUTH_TOKEN": $qsecret,
    "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC": "1",
    "DISABLE_TELEMETRY": "1",
    "DISABLE_ERROR_REPORTING": "1"
  }
}
EOF
  [ "$?" -eq 0 ] || return 1
  record_write "$path" "$base" "$previous"
}

json_quote() {
  local s=$1
  s=${s//\\/\\\\}
  s=${s//\"/\\\"}
  printf '"%s"' "$s"
}

# Edit only standalone TOML assignments in the root table. Track strings and
# multiline values so table-looking text inside a value stays untouched.
edit_codex() {
  local file=$1 action=$2 base=${3:-} model=${4:-} catalog=${5:-}
  [ -f "$file" ] || file=/dev/null
  EDIT_BASE="$base" EDIT_MODEL="$model" EDIT_CATALOG="$catalog" EDIT_CONFIG_DIR="${1%/*}" EDIT_HOME="$CONF_ROOT" LC_ALL=C awk \
    -v action="$action" -v start="$MARKER_START" -v stop="$MARKER_END" \
    -v default_model="${DEFAULT_CODEX_MODEL:-}" -v model_tag='# jieshangai-model' \
    -v catalog_tag='# jieshangai-catalog' -v withdrawn="${CATALOG_STATUS:-}" '
    function scan(s,    i,c,t) {
      comment = ""
      comment_at = 0
      for (i = 1; i <= length(s); i++) {
        c = substr(s,i,1)
        t = substr(s,i,3)
        if (quote != "") {
          if (c == "\\" && substr(quote,1,1) == dq) { i++; continue }
          if (substr(s,i,length(quote)) == quote) {
            i += length(quote)-1
            quote = ""
          }
        } else if (c == "#") {
          comment = substr(s,i)
          sub(/[ \t]+$/, "", comment)
          comment_at = i
          break
        } else if (c == dq || c == sq) {
          quote = t == c c c ? t : c
          i += length(quote)-1
        } else if (c == "[" || c == "{") {
          depth++
        } else if (c == "]" || c == "}") {
          if (--depth < 0) bad = 1
        }
      }
      if (length(quote) == 1) bad = 1
    }
    function replace(i, value, tag,    c) {
      c = comments[i]
      if (tag != "" && tagged(c,tag)) c = substr(c,length(tag)+4)
      if (tag != "") value = value " " tag (c != "" ? " | " c : "")
      else if (c != "") value = value " " c
      lines[i] = substr(lines[i],1,prefixes[i]) value crs[i]
    }
    function tagged(c,tag) { return c == tag || index(c,tag " | #") == 1 }
    function drop(i, tag,    c, indent) {
      c = comments[i]
      if (tag != "") c = substr(c,length(tag)+4)
      if (c == "") { delete lines[i]; return }
      match(lines[i],/^[ \t]*/)
      lines[i] = substr(lines[i],1,RLENGTH) c crs[i]
    }
    function add(line) { out[++n] = line cr }
    function catalog_value(literal,    body,value,c,i) {
      body = substr(literal,2,length(literal)-2)
      if (substr(literal,1,1) == sq) return body
      for (i = 1; i <= length(body); i++) {
        c = substr(body,i,1)
        if (c == "\\") {
          c = substr(body,++i,1)
          if (c != "\\" && c != dq) {
            # Keep the catalog when unable to decode an uncommon escape.
            bad = 1
            return ""
          }
        }
        value = value c
      }
      return value
    }
    function absolute_path(path,    parts,count,i,n,out) {
      if (substr(path,1,2) == "~/") path = ENVIRON["EDIT_HOME"] substr(path,2)
      if (substr(path,1,1) != "/") path = ENVIRON["EDIT_CONFIG_DIR"] "/" path
      count = split(path,parts,"/")
      for (i = 1; i <= count; i++) {
        if (parts[i] == "" || parts[i] == ".") continue
        if (parts[i] == "..") { if (n) n--; continue }
        parts[++n] = parts[i]
      }
      for (i = 1; i <= n; i++) out = out "/" parts[i]
      return out
    }
    BEGIN { dq = "\""; sq = sprintf("%c",39); root = 1 }
    {
      raw = $0
      eol = sub(/\r$/, "", raw) ? "\r" : ""
      if (NR == 1) cr = eol
      top = quote == "" && depth == 0
      marker = raw
      sub(/^[ 	]+/, "", marker)
      sub(/[ 	]+$/, "", marker)
      if (top && marker == start) {
        if (block_seen) bad = 1
        block_seen = skip = changed = 1
        block_provider = 0
        next
      }
      if (top && marker == stop && skip) {
        if (!block_provider) bad = 1
        skip = 0
        next
      }
      scan(raw)
      if (top) {
        statement = comment_at ? substr(raw,1,comment_at-1) : raw
        if (statement ~ /^[ \t]*\[/) {
          root = 0
          if (depth || quote != "" || statement !~ /\][ \t]*$/) bad = 1
          if (skip) {
            is_provider = statement ~ /^[ \t]*\[[ \t]*(model_providers|"model_providers"|\047model_providers\047)[ \t]*\.[ \t]*(jieshangai|"jieshangai"|\047jieshangai\047)[ \t]*\][ \t]*$/
            if (!block_provider) {
              if (!is_provider) bad = 1
              block_provider = 1
            } else {
              # Codex can insert user tables before the trailing end marker.
              if (is_provider || !relay_env || !relay_wire) bad = 1
              preserve_tail = 1
            }
          }
        } else if (statement !~ /^[ \t]*$/ && ((skip && !block_provider) || statement !~ /=[ \t]*[^ \t]/)) {
          bad = 1
        }
      }
      if (skip && !preserve_tail) {
        if (top && block_provider) {
          if (relay_env && relay_wire && statement ~ /^[ \t]*$/) { lines[NR] = $0; crs[NR] = eol }
          if (statement ~ /^[ \t]*env_key[ \t]*=[ \t]*"JIESHANGAI_CODEX_KEY"[ \t]*$/) relay_env = 1
          if (statement ~ /^[ \t]*wire_api[ \t]*=[ \t]*"responses"[ \t]*$/) relay_wire = 1
        }
        next
      }
      lines[NR] = $0
      crs[NR] = eol
      if (!top || !root || !match(raw,/^[ \t]*([A-Za-z_]+|"[A-Za-z_]+"|\047[A-Za-z_]+\047)[ \t]*=[ \t]*/)) next
      end = RLENGTH
      key = substr(raw,1,end)
      gsub(/[ \t"\047=]/,"",key)
      if (key != "model" && key != "model_provider" && key != "model_catalog_json") next
      if (keys[key] || depth || quote != "") bad = 1
      keys[key] = NR
      comments[NR] = comment
      prefixes[NR] = end
      val = substr(raw,end+1,(comment_at ? comment_at-1 : length(raw))-end)
      sub(/[ \t]+$/, "", val)
      if (val !~ /^"([^"\\]|\\.)*"$/ && val !~ /^\047[^\047]*\047$/) bad = 1
      values[NR] = val
    }
    END {
      if (bad || skip || depth || quote != "") exit 1
      p = keys["model_provider"]; m = keys["model"]; c = keys["model_catalog_json"]
      if (action == "references") {
        target = c ? catalog_value(values[c]) : ""
        if (bad) exit 1
        exit (target != "" && absolute_path(target) == ENVIRON["EDIT_CATALOG"]) ? 0 : 3
      }
      if (action == "clear") {
        if (p && (values[p] == dq "jieshangai" dq || values[p] == sq "jieshangai" sq)) { drop(p,""); changed = 1 }
        if (m && tagged(comments[m],model_tag)) { drop(m,model_tag); changed = 1 }
        if (c && tagged(comments[c],catalog_tag)) { drop(c,catalog_tag); changed = 1 }
        if (!changed) exit 3
      } else {
        if (p) replace(p,dq "jieshangai" dq,"")
        else add("model_provider = \"jieshangai\"")
        model = ENVIRON["EDIT_MODEL"]
        if (!m && model == "") model = default_model
        if (m && model != "") replace(m,dq model dq,model_tag)
        if (!m && !p) add("model = \"" model "\" " model_tag)
        catalog = ENVIRON["EDIT_CATALOG"]
        if (catalog != "") {
          if (c) replace(c,catalog,catalog_tag)
          else if (!p && !m) add("model_catalog_json = " catalog " " catalog_tag)
        } else if (c && withdrawn == "withdrawn" && tagged(comments[c],catalog_tag)) drop(c,catalog_tag)
      }
      for (i = 1; i <= NR; i++) {
        if (i in lines) out[++n] = lines[i]
        if (action != "clear") {
          if (!m && i == p) add("model = \"" model "\" " model_tag)
          if (catalog != "" && !c && (p || m) && i == (p > m ? p : m)) add("model_catalog_json = " catalog " " catalog_tag)
        }
      }
      while (n && (out[n] == "" || out[n] == "\r")) n--
      for (i = 1; i <= n; i++) print out[i]
      if (action == "clear") {
        if (!n) print cr
        exit
      }
      print cr
      print start cr
      print "[model_providers.jieshangai]" cr
      print "name = \"接上AI\"" cr
      print "base_url = \"" ENVIRON["EDIT_BASE"] "\"" cr
      print "env_key = \"JIESHANGAI_CODEX_KEY\"" cr
      print "wire_api = \"responses\"" cr
      print stop cr
    }
  ' "$file"
}

remove_unused_catalog() {
  local root=$1 path="$1/.jieshangai/codex-catalog.json" status
  [ -f "$path" ] || return 0
  if edit_codex "$root/.codex/config.toml" references '' '' "$path"; then
    return 0
  else
    status=$?
    if [ "$status" -eq 3 ]; then rm -f "$path"; fi
  fi
}

validate_toml() {
  if have_cmd python3; then
    python3 -c '
import sys
try:
    import tomllib
except ImportError:
    sys.exit(0)
try:
    with open(sys.argv[1], "rb") as fh:
        tomllib.load(fh)
except Exception:
    sys.exit(1)
' "$1"
  fi
}

write_codex_config() {
  local path=$1 base=$2 model=$3 tmp mode quoted='' cat_path cat_tmp previous=-
  if [ -f "$path" ]; then previous=$(file_sha "$path") || return 1; fi
  cat_path="$CONF_ROOT/.jieshangai/codex-catalog.json"
  if [ -n "${CATALOG_CODEX_JSON:-}" ]; then
    quoted=$(json_quote "$cat_path") || return 1
  fi
  mkdir -p "${path%/*}" || return 1
  mode=$(file_mode "$path" 600) || return 1
  tmp=$(mktemp "${path%/*}/.config.XXXXXX") || return 1
  if ! edit_codex "$path" install "$base" "$model" "$quoted" >"$tmp" ||
    ! validate_toml "$tmp" || ! backup_once "$path" || ! chmod "$mode" "$tmp"; then
    rm -f "$tmp"
    return 1
  fi
  if [ -n "$quoted" ]; then
    cat_tmp=$(mktemp "${cat_path%/*}/.catalog.XXXXXX") || { rm -f "$tmp"; return 1; }
    if ! printf '%s\n' "$CATALOG_CODEX_JSON" | python3 -c '
import json, sys
try:
    data = json.load(sys.stdin)
    assert data["models"] and all(model["slug"] for model in data["models"])
    json.dump(data, sys.stdout, ensure_ascii=False, indent=2, allow_nan=False)
    sys.stdout.write("\n")
except Exception:
    sys.exit(1)
' >"$cat_tmp" || ! chmod 600 "$cat_tmp" || ! publish_tmp "$cat_tmp" "$cat_path"; then
      rm -f "$tmp" "$cat_tmp"
      return 1
    fi
  fi
  publish_tmp "$tmp" "$path" || return 1
  record_write "$path" '' "$previous" || return 1
  if [ "${CATALOG_STATUS:-}" = 'withdrawn' ]; then
    remove_unused_catalog "$CONF_ROOT" || return 1
  fi
}

write_codex_env_file() {
  local path=$1 secret=$2 quoted
  mkdir -p "${path%/*}" || return 1
  quoted=$(shell_quote "$secret") || return 1
  printf 'export %s=%s\n' "$CODEX_ENV_NAME" "$quoted" | write_file "$path" 600
}

pick_rc() {
  local root=$CONF_ROOT shell_name=${SHELL:-bash}
  shell_name=${shell_name##*/}
  case "$shell_name" in
    zsh) printf '%s\n' "$root/.zshrc" ;;
    *) printf '%s\n' "$root/.bashrc" ;;
  esac
}

write_shell_rc() {
  local rc=$1 text='' mode previous=-
  backup_once "$rc" || return 1
  if [ -f "$rc" ]; then
    previous=$(file_sha "$rc") || return 1
    text=$(cat "$rc") || return 1
    text=$(printf '%s\n' "$text" | awk -v start="$RC_START" -v end="$RC_END" '
      { marker=$0; sub(/\r$/, "", marker) }
      marker == start { printf "%s", pending; pending=$0 ORS; next }
      marker == end && pending != "" { pending=""; next }
      pending != "" { pending=pending $0 ORS; next }
      { print }
      END { printf "%s", pending }
    ') || return 1
  fi
  mode=$(file_mode "$rc" 644) || return 1
  {
    if [ -n "$text" ]; then
      printf '%s\n' "$text"
      printf '\n'
    fi
    printf '%s\n' "$RC_START"
    printf '%s\n' 'if [ -f "$HOME/.jieshangai/codex.env" ]; then'
    printf '%s\n' '  . "$HOME/.jieshangai/codex.env"'
    printf '%s\n' 'fi'
    printf '%s\n' "$RC_END"
  } | write_file "$rc" "$mode" || return 1
  record_write "$rc" '' "$previous"
}

write_stamp() {
  local assistant=$1 cli=$2 root=$CONF_ROOT
  mkdir -p "$root/.jieshangai" || return 1
  write_file "$root/.jieshangai/install-stamp.json" 600 <<EOF
{"assistant":"$assistant","cli":"$cli","connection":"ok"}
EOF
}

install_official() {
  local url=$1
  have_cmd curl || return 1
  curl -fsSL "$url" | bash
}

finish_claude() {
  local installed_now=$1 found=$2
  local os
  os=$(uname -s 2>/dev/null || printf 'unknown')
  say '好了。'
  case "$os" in
    Darwin|Linux)
      if [ "$installed_now" = '1' ]; then
        say '请新开一个命令窗口，输入 claude ，按回车。刚装上的话，这个窗口可能还找不到它。'
      else
        say '在命令窗口输入 claude ，按回车就能开始。'
      fi
      ;;
    *)
      if [ "$found" = '1' ]; then
        say '在命令窗口输入 claude ，按回车就能开始。'
      else
        say '如果这个窗口提示找不到 claude，关掉再开一次，然后输入 claude ，按回车。'
      fi
      ;;
  esac
}

finish_codex() {
  local found=$1
  local os
  os=$(uname -s 2>/dev/null || printf 'unknown')
  say '好了。'
  case "$os" in
    Darwin|Linux)
      say '请新开一个命令窗口，再输入 codex ，按回车。不重开会连不上。'
      ;;
    *)
      if [ "$found" = '1' ]; then
        say '在这个窗口输入 codex ，按回车。'
      else
        say '如果这个窗口提示找不到 codex，关掉再开一次，然后输入 codex ，按回车。'
      fi
      ;;
  esac
  say '如果它问要不要信任这个文件夹，选信任当前项目。'
}

main() {
  local agent='' token='' secret='' root origin cli_state found installed_now base rc
  agent=$(lower "$(trim "${RELAY_AGENT:-}")")
  token=$(trim "${RELAY_TOKEN:-}")
  if [ -n "${1:-}" ]; then
    fill_from_raw "$1"
  fi
  fill_from_raw "${RELAY_INSTALL_URL:-}"
  fill_from_raw "${RELAY_QUERY:-}"
  fill_from_raw "${QUERY_STRING:-}"

  if ! set_conf_root || ! preflight "$agent"; then
    say '配置文件读不了，请稍后再试。'
    return 1
  fi
  if [ -z "$agent" ] && [ -z "$token" ]; then
    log_code 'missing-input'
    say '这行命令不完整，回到网页重新复制一次。'
    exit 1
  fi
  case "$agent" in
    claude|codex) ;;
    '')
      log_code 'bad-agent'
      say '不知道要装哪一个助手，回到网页重新复制一次命令。'
      exit 1
      ;;
    *)
      log_code 'bad-agent'
      say '不知道要装哪一个助手，回到网页重新复制一次命令。'
      exit 1
      ;;
  esac
  if ! valid_token "$token"; then
    log_code 'missing-input'
    say '这行命令不完整，回到网页重新复制一次。'
    exit 1
  fi

  secret=$(trim "${RELAY_SECRET:-}")
  if [ -z "$secret" ]; then
    secret=$token
  fi
  if ! valid_token "$secret" && [ "$secret" = "$token" ]; then
    log_code 'missing-input'
    say '这行命令不完整，回到网页重新复制一次。'
    exit 1
  fi
  case "$secret" in
    *[$'\n\r']*)
      log_code 'config-write-failed'
      say '写连接的时候出错了。回到网页看看下一步，或打开帮助页联系我们。'
      exit 1
      ;;
  esac

  if ! origin=$(site_root); then
    log_code 'config-write-failed'
    say '写连接的时候出错了。回到网页看看下一步，或打开帮助页联系我们。'
    exit 1
  fi
  REPORT_TOKEN=$token
  REPORT_ORIGIN=$origin
  report 1 running
  if claim_mode && [ -z "$(trim "${RELAY_SECRET:-}")" ]; then
    if ! secret=$(claim_secret "$origin" "$token"); then
      log_code 'claim-failed'
      say '连不上服务器，请检查网络后回到网页重新复制一次命令。'
      exit 1
    fi
  fi

  root=$CONF_ROOT
  report 2 running
  found=0
  installed_now=0
  cli_state='present'
  case "$agent" in
    claude) say '正在看看这台电脑上有没有 Claude Code……' ;;
    codex) say '正在看看这台电脑上有没有 Codex……' ;;
  esac
  refresh_user_path
  if have_cmd "$agent"; then
    found=1
    say '已经有了，不用再装。'
    cli_state='present'
  elif skip_cli; then
    say '这台电脑上还没有这个助手，这次没有去官网下载。'
    cli_state='skipped'
  else
    say '没找到，我去官网帮你装，可能要等一会儿。'
    local installer_status=1
    set +e
    case "$agent" in
      claude)
        install_official "$CLAUDE_INSTALL_URL"
        installer_status=$?
        ;;
      codex)
        CODEX_NON_INTERACTIVE=1 install_official "$CODEX_INSTALL_URL"
        installer_status=$?
        ;;
    esac
    set -e
    refresh_user_path
    if have_cmd "$agent"; then
      found=1
      installed_now=1
      cli_state='installed'
      say '装好了。'
    elif [ "$installer_status" -eq 0 ]; then
      installed_now=1
      cli_state='installed'
      say '装好了。'
    else
      cli_state='failed'
    fi
  fi

  report 3 running
  say '正在把连接写好……'
  fetch_install_catalog "$origin" "$secret" "$agent" "$root"
  if ! acquire_install_lock || ! preflight "$agent"; then
    say '配置文件读不了，请稍后再试。'
    return 1
  fi
  if [ "$agent" = 'claude' ]; then
    if ! write_claude_settings "$root/.claude/settings.json" "$origin" "$secret"; then
      say '写连接的时候出错了。回到网页看看下一步，或打开帮助页联系我们。'
      exit 1
    fi
  else
    local model=''
    model=$(trim "${RELAY_CODEX_MODEL:-}")
    case "$model" in
      ''|*[!A-Za-z0-9._:-]*)
        if [ -n "$model" ]; then
          log_code 'config-write-failed'
          say '写连接的时候出错了。回到网页看看下一步，或打开帮助页联系我们。'
          exit 1
        fi
        ;;
    esac
    if [ -z "$model" ] && [ -n "${CATALOG_CODEX_MODEL:-}" ]; then
      model=$CATALOG_CODEX_MODEL
    fi
    if ! write_codex_config "$root/.codex/config.toml" "$origin/v1" "$model"; then
      log_code 'config-write-failed'
      say '写连接的时候出错了。回到网页看看下一步，或打开帮助页联系我们。'
      exit 1
    fi
    if ! write_codex_env_file "$root/.jieshangai/codex.env" "$secret"; then
      log_code 'config-write-failed'
      say '写连接的时候出错了。回到网页看看下一步，或打开帮助页联系我们。'
      exit 1
    fi
    rc=$(pick_rc)
    if ! write_shell_rc "$rc"; then
      log_code 'config-write-failed'
      say '写连接的时候出错了。回到网页看看下一步，或打开帮助页联系我们。'
      exit 1
    fi
  fi
  release_install_lock

  if [ "$cli_state" = 'failed' ]; then
    log_code 'cli-install-failed'
    say '连接已经写好了，但助手没装上。回到网页看看下一步，或打开帮助页联系我们。'
    exit 1
  fi

  if claim_mode; then
    report 4 running
    say '正在测试连接……'
    if ! test_connection "$origin" "$secret"; then
      log_code 'connection-test-failed'
      say '连接没测通。检查网络后回到网页重新复制一次命令，或打开帮助页联系我们。'
      exit 1
    fi
  fi

  write_stamp "$agent" "$cli_state"
  clear_log
  report 5 'done'
  say '写好了。'
  if [ "$cli_state" = 'skipped' ]; then
    if [ "$agent" = 'claude' ]; then
      say '等助手装上之后，在命令窗口输入 claude ，按回车。'
    else
      say '等助手装上之后，请新开一个命令窗口，再输入 codex ，按回车。不重开会连不上。'
      say '如果它问要不要信任这个文件夹，选信任当前项目。'
    fi
    return 0
  fi
  if [ "$agent" = 'claude' ]; then
    finish_claude "$installed_now" "$found"
  else
    finish_codex "$found"
  fi
}

main "$@"
