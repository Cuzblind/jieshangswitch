#!/usr/bin/env bash
# 接上AI · 清掉本站写进这台电脑的连接（不卸载官方 CLI）
# 有备份且指纹对得上：换回装之前的原样；否则只去掉我方条目。
# 与 client/core（Restore）同一逻辑、同一份 backup-manifest.tsv。
# 写入后用户又改过：打印一行并要求确认（RELAY_CONFIRM=1 或在终端输入 y）。
#
# 正式形态：curl -fsSL https://jieshangai.com/u | bash
# 网关 /u 可注入 RELAY_SITE_ORIGIN。本脚本不调用撤销接口（本机通常没有登录态）。
# 设了 RELAY_HOME 时只动那个目录。屏幕上不打印连接内容。
set +x
if [ -z "${BASH_VERSION:-}" ]; then
  printf '%s\n' '请用 bash 打开命令窗口再粘贴一次。'
  exit 1
fi
set -euo pipefail
umask 077

MARKER_START='# jieshangai-provider-start'
MARKER_END='# jieshangai-provider-end'
RC_START='# jieshangai-connection-start'
RC_END='# jieshangai-connection-end'
NO_BACKUP_MSG='已去掉我们加的设置。如果你以前自己选过模型，需要重新选一次。'
RESTORED_MSG='已经恢复好了。'
EDITED_PROMPT='你后来自己改过的地方，也会一起恢复。要恢复请输入 y 后按回车：'
DECLINED_MSG='没有动任何文件。'

say() { printf '%s\n' "$*"; }
have_cmd() { command -v "$1" >/dev/null 2>&1; }

conf_root() {
  if [ -n "${RELAY_HOME:-}" ]; then
    printf '%s' "$RELAY_HOME"
  else
    printf '%s' "${HOME:?}"
  fi
}


# Validate paths before reading a manifest or touching any managed file.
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
      check_contained_file "$CONF_ROOT/$key" || return 1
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

preflight() {
  local name path
  CONF_ROOT=$(conf_root) || return 1
  case "$CONF_ROOT" in /*) ;; *) CONF_ROOT="$PWD/$CONF_ROOT" ;; esac
  if [ -d "$CONF_ROOT" ]; then
    CONF_ROOT=$(cd -P -- "$CONF_ROOT" && pwd -P) || return 1
  fi
  CONF_ROOT=${CONF_ROOT%/}
  for name in .claude/settings.json .codex/config.toml .bashrc .zshrc; do
    path="$CONF_ROOT/$name"
    check_contained_file "$path" && check_contained_file "$path.jieshangai.bak" || return 1
  done
  for name in backup-manifest.tsv codex.env codex-catalog.json model-prefs.json install-stamp.json install-error.log; do
    check_contained_file "$CONF_ROOT/.jieshangai/$name" || return 1
  done
  MANIFEST_ROWS=$(manifest_lines "$CONF_ROOT/.jieshangai/backup-manifest.tsv") || return 1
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
  local src=$1 dst=$2 expected=$3 tmp hash
  tmp=$(mktemp "${dst%/*}/.jieshangai.XXXXXX") || return 1
  if ! cp -p "$src" "$tmp" || ! hash=$(file_sha "$tmp") || [ "$hash" != "$expected" ]; then
    rm -f "$tmp"
    return 1
  fi
  publish_tmp "$tmp" "$dst"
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
      if (action == "validate") exit 0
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

strip_marked_file() {
  local path=$1 tmp mode status
  [ -f "$path" ] || return 0
  if ! grep -qF -e "$MARKER_START" -e 'jieshangai' "$path"; then return 0; fi
  mode=$(file_mode "$path" 600) || return 1
  tmp=$(mktemp "${path%/*}/.config.XXXXXX") || return 1
  if edit_codex "$path" clear >"$tmp"; then
    if ! validate_toml "$tmp" || ! chmod "$mode" "$tmp"; then
      rm -f "$tmp"
      return 1
    fi
    publish_tmp "$tmp" "$path"
  else
    status=$?
    rm -f "$tmp" || return 1
    [ "$status" -eq 3 ]
  fi
}

strip_rc() {
  local path=$1 mode text
  [ -f "$path" ] && grep -qxF -- "$RC_START" "$path" || return 0
  mode=$(file_mode "$path" 644) || return 1
  text=$(awk -v start="$RC_START" -v end="$RC_END" '
    { marker=$0; sub(/\r$/, "", marker) }
    marker == start { printf "%s", pending; pending=$0 ORS; next }
    marker == end && pending != "" { pending=""; next }
    pending != "" { pending=pending $0 ORS; next }
    { print }
    END { printf "%s", pending }
  ' "$path") || return 1
  printf '%s\n' "$text" | write_file "$path" "$mode"
}

clean_claude() {
  local path=$1 recorded_origin=$2
  [ -f "$path" ] || return 0
  if [ ! -s "$path" ]; then
    return 0
  fi
  if ! command -v python3 >/dev/null 2>&1; then
    say '暂时没法改配置文件，请稍后再试。'
    exit 1
  fi
  if ! RELAY_SETTINGS_PATH="$path" RELAY_RECORDED_ORIGIN="$recorded_origin" python3 - <<'PY'
import json, os, sys, tempfile
from urllib.parse import urlsplit
path = os.environ["RELAY_SETTINGS_PATH"]
keys = (
    "ANTHROPIC_BASE_URL",
    "ANTHROPIC_AUTH_TOKEN",
    "ANTHROPIC_API_KEY",
    "ANTHROPIC_MODEL",
    "ANTHROPIC_DEFAULT_SONNET_MODEL",
    "ANTHROPIC_DEFAULT_OPUS_MODEL",
    "ANTHROPIC_DEFAULT_HAIKU_MODEL",
    "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC",
    "DISABLE_TELEMETRY",
    "DISABLE_ERROR_REPORTING",
)
def normalized(url):
    url = url.strip().rstrip("/")
    return url[:-3] if url.endswith("/v1") else url

def owned(env):
    base = env.get("ANTHROPIC_BASE_URL")
    if not isinstance(base, str) or not base.strip():
        return False
    val = normalized(base)
    try:
        uri = urlsplit(val)
    except ValueError:
        return False
    configured_origin = os.environ.get("RELAY_SITE_ORIGIN", "").strip() or os.environ.get("RELAY_RECORDED_ORIGIN", "").strip()
    origin = normalized(configured_origin or "https://jieshangai.com")
    return val == origin or (uri.scheme == "https" and uri.netloc.lower() in ("jieshangai.com", "www.jieshangai.com"))

tmp = None
try:
    with open(path, encoding="utf-8") as fh:
        raw = fh.read()
    if not raw.strip():
        sys.exit(0)
    data = json.loads(raw)
    if not isinstance(data, dict):
        sys.exit(0)
    env = data.get("env")
    if not isinstance(env, dict) or not owned(env) or not any(key in env for key in keys):
        sys.exit(0)
    for key in keys:
        env.pop(key, None)
    if not env:
        data.pop("env", None)
    mode = os.stat(path).st_mode & 0o777
    out = json.dumps(data, ensure_ascii=False, indent=2, allow_nan=False) + "\n"
    with tempfile.NamedTemporaryFile(mode="w", encoding="utf-8", dir=os.path.dirname(path), prefix=".settings.", delete=False) as fh:
        tmp = fh.name
        fh.write(out)
    os.chmod(tmp, mode)
    os.replace(tmp, path)
except Exception:
    sys.exit(1)
finally:
    if tmp is not None and os.path.exists(tmp):
        os.unlink(tmp)
PY
  then
    say '配置文件读不了，请稍后再试。'
    exit 1
  fi
}

clean_jieshangai() {
  local root=$1 dir
  dir="$root/.jieshangai"
  remove_unused_catalog "$root" &&
    rm -f "$dir/codex.env" "$dir/model-prefs.json" "$dir/install-stamp.json" "$dir/install-error.log"
}

file_sha() {
  if have_cmd sha256sum; then
    sha256sum <"$1" | awk '{print $1}'
  elif have_cmd shasum; then
    shasum -a 256 <"$1" | awk '{print $1}'
  else
    python3 -c 'import hashlib,sys; print(hashlib.sha256(open(sys.argv[1],"rb").read()).hexdigest())' "$1"
  fi
}

confirmed() {
  case "${RELAY_CONFIRM:-}" in 1|true|yes|y) return 0 ;; esac
  local ans=''
  printf '%s' "$EDITED_PROMPT"
  if ! { read -r ans </dev/tty; } 2>/dev/null; then
    printf '\n'
    return 1
  fi
  case "$ans" in y|Y|yes|YES) return 0 ;; esac
  return 1
}

remove_if_left_empty() {
  local f=$1 c
  [ -f "$f" ] || return 0
  c=$(cat "$f" && printf x) || return 1
  c=${c%x}
  case "$c" in
    ''|$'\n'|$'\r\n'|$'{}\n') rm -f "$f" ;;
  esac
}

valid_claude_json() {
  have_cmd python3 && python3 -c '
import json, sys
try:
    with open(sys.argv[1], encoding="utf-8") as source:
        sys.exit(0 if isinstance(json.load(source), dict) else 1)
except (OSError, ValueError):
    sys.exit(1)
' "$1"
}

save_recovery_copy() {
  local path=$1 copy
  copy=$(mktemp "$CONF_ROOT/.jieshangai/${path##*/}.recovery.XXXXXX") || return 1
  if ! cat "$path" >"$copy"; then
    rm -f "$copy"
    return 1
  fi
}

main() {
  local root m rel had orig written path bak hash edited='' used=0 restores='' native='' claude_tracked=0 recorded_origin=''
  if ! preflight; then
    say '配置文件读不了，请稍后再试。'
    return 1
  fi
  root=$CONF_ROOT
  m="$root/.jieshangai/backup-manifest.tsv"
  if [ -f "$m" ]; then
    recorded_origin=$(sed -n '/^# jieshangai Claude origin: /{s///;p;q;}' "$m") || return 1
  fi
  while IFS=$'\t' read -r rel had orig written; do
    [ -n "$rel" ] || continue
    path="$root/$rel"
    if [ "$rel" = '.claude/settings.json' ]; then
      claude_tracked=1
    fi
    hash=-
    if [ -f "$path" ]; then hash=$(file_sha "$path") || return 1; fi
    if [ "$had" = 1 ] && [ "$hash" != '-' ] && [ "$hash" = "$orig" ]; then
      native="$native|$rel|"
    elif [ "$written" != '-' ] && [ "$hash" != "$written" ]; then
      edited="$edited|$rel|"
    elif [ "$written" = '-' ] && [ "$hash" != '-' ]; then
      case "$rel" in
        .claude/settings.json) valid_claude_json "$path" || edited="$edited|$rel|" ;;
        .codex/config.toml) { validate_toml "$path" && edit_codex "$path" validate; } || edited="$edited|$rel|" ;;
      esac
    fi
    bak="$path.jieshangai.bak"
    if [ "$had" = 1 ] && [ -f "$bak" ]; then
      hash=$(file_sha "$bak") || return 1
      if [ "$hash" = "$orig" ]; then restores="$restores|$rel|"; fi
    fi
  done <<<"$MANIFEST_ROWS"
  if [ -n "$edited" ] && ! confirmed; then
    say "$DECLINED_MSG"
    return 1
  fi

  path="$root/.codex/config.toml"
  case "$restores$native" in
    *'|.codex/config.toml|'*) ;;
    *) if [ -f "$path" ] && grep -qF 'jieshangai' "$path"; then
         edit_codex "$path" validate || return 1
       fi ;;
  esac
  for rel in .claude/settings.json .codex/config.toml; do
    case "$edited" in *"|$rel|"*) ;; *) continue ;; esac
    case "$restores" in *"|$rel|"*) ;; *) continue ;; esac
    path="$root/$rel"
    [ -f "$path" ] || continue
    if [ "$rel" = '.claude/settings.json' ]; then
      valid_claude_json "$path" || save_recovery_copy "$path" || return 1
    else
      { validate_toml "$path" && edit_codex "$path" validate; } || save_recovery_copy "$path" || return 1
    fi
  done

  say '正在清掉本站写上的连接……'
  case "$restores$native" in
    *'|.claude/settings.json|'*) ;;
    *) if [ "$claude_tracked" -ne 0 ] || [ ! -f "$m" ]; then
         clean_claude "$root/.claude/settings.json" "$recorded_origin" || return 1
       fi ;;
  esac
  case "$restores$native" in
    *'|.codex/config.toml|'*) ;;
    *) strip_marked_file "$root/.codex/config.toml" || return 1 ;;
  esac
  for rel in .zshrc .bashrc; do
    case "$restores$native" in *"|$rel|"*) ;; *) strip_rc "$root/$rel" || return 1 ;; esac
  done

  while IFS=$'\t' read -r rel had orig written; do
    [ -n "$rel" ] || continue
    path="$root/$rel"
    bak="$path.jieshangai.bak"
    case "$restores" in
      *"|$rel|"*)
        mkdir -p "${path%/*}" || return 1
        copy_file "$bak" "$path" "$orig" || return 1
        used=1 ;;
      *) if [ "$had" = 0 ]; then remove_if_left_empty "$path" || return 1; fi ;;
    esac
  done <<<"$MANIFEST_ROWS"
  clean_jieshangai "$root" || return 1
  rm -f "$m" || return 1
  while IFS=$'\t' read -r rel had orig written; do
    [ -n "$rel" ] || continue
    case "$restores" in *"|$rel|"*) rm -f "$root/$rel.jieshangai.bak" || return 1 ;; esac
  done <<<"$MANIFEST_ROWS"
  rmdir "$root/.jieshangai" 2>/dev/null || true
  if [ "$used" = 1 ]; then
    say "$RESTORED_MSG"
  else
    say "$NO_BACKUP_MSG"
  fi
}

main "$@"
