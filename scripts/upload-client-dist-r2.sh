#!/usr/bin/env bash
set -euo pipefail
: "${VERSION:?}"
case "$#" in
  0) ;;
  1) [[ "$1" == --check-only ]] || exit 2 ;;
  *) exit 2 ;;
esac
verify="$(cd "$(dirname "$0")" && pwd)/verify-client-dist.mjs"
cd client-dist
origin=https://jieshangai.com
latest=updates/stable/latest.json
jq -e --arg v "$VERSION" '.version == $v and (.platforms | keys == ["darwin-aarch64","darwin-x86_64","windows-aarch64","windows-x86_64"])
  and ((.offlineInstallers // {}) | type == "object" and (keys - ["arm64","x64"] | length == 0) and all(.[]; type == "boolean"))' "$latest" >/dev/null
assets=()
for platform in darwin-aarch64 darwin-x86_64 windows-aarch64 windows-x86_64; do
  url=$(jq -er --arg p "$platform" '.platforms[$p].url' "$latest")
  bundle=${url##*/}
  [[ "$url" == "$origin/client-dist/updates/stable/$bundle" && "$bundle" != *[^a-zA-Z0-9._-]* ]] || exit 1
  case "$platform" in
    darwin-*) [[ "$bundle" == "jieshangai-$VERSION-$platform.app.tar.gz" ]] || exit 1 ;;
    windows-*) case "$bundle" in
      "jieshangai-$VERSION-$platform.exe"|"jieshangai-$VERSION-$platform.nsis.zip"|"jieshangai-$VERSION-$platform.msi.zip") ;;
      *) exit 1 ;;
    esac ;;
  esac
  file="updates/stable/$bundle"
  test -s "$file"
  test -s "$file.sig"
  signature=$(jq -er --arg p "$platform" '.platforms[$p].signature | select(type == "string" and length > 0)' "$latest")
  [[ "$(cat "$file.sig")" == "$signature" ]] || exit 1
  assets+=("$file" "$file.sig")
done
installers=(mac-arm64.dmg mac-x64.dmg win-arm64.exe win-x64.exe)
for suffix in "${installers[@]}"; do
  file="downloads/jieshangai-$VERSION-$suffix"
  test -s "$file"
  assets+=("$file")
done

for arch in arm64 x64; do
  if jq -e --arg arch "$arch" '.offlineInstallers[$arch] == true' "$latest" >/dev/null; then
    file="downloads/jieshangai-$VERSION-win-$arch-offline.exe"
    test -s "$file"
    assets+=("$file")
    installers+=("win-$arch-offline.exe")
  fi
done

node "$verify" "$VERSION" "${assets[@]}"
if [[ "${1:-}" == --check-only ]]; then
  echo "Verified local release $VERSION without network access."
  exit 0
fi
: "${MIRROR_S3_ENDPOINT:?}" "${MIRROR_S3_BUCKET:?}" "${AWS_ACCESS_KEY_ID:?}" "${AWS_SECRET_ACCESS_KEY:?}" "${GITHUB_STEP_SUMMARY:?}"
export AWS_RETRY_MODE=standard AWS_MAX_ATTEMPTS=3 AWS_PAGER=""
export AWS_REQUEST_CHECKSUM_CALCULATION=WHEN_REQUIRED AWS_RESPONSE_CHECKSUM_VALIDATION=WHEN_REQUIRED

work=$(mktemp -d)
activation_verified=false
activated=false
cleanup() {
  if [[ "$activated" == true && "$activation_verified" != true ]]; then
    echo "::error::$VERSION already activated, but public download verification failed. Check the stable manifest and download aliases before retrying." | tee -a "$GITHUB_STEP_SUMMARY" >&2
  fi
  rm -rf "$work"
}
trap cleanup EXIT
s3=(aws --endpoint-url "$MIRROR_S3_ENDPOINT" s3api)
get=(curl -q --fail --silent --show-error --connect-timeout 15 --max-time 300 --retry 3 --retry-all-errors)
checksum=(sha256sum)
if ! command -v sha256sum >/dev/null; then checksum=(shasum -a 256); fi
# Bind activation to the version we checked. A concurrent release or a stale
# run must not move the stable channel backwards.
if "${s3[@]}" get-object --bucket "$MIRROR_S3_BUCKET" --key "client-dist/$latest" "$work/previous" > "$work/meta" 2>"$work/error"; then
  node "$verify" --previous "$VERSION" "$work/previous"
  etag=$(jq -er '.ETag | select(type == "string" and length > 0)' "$work/meta")
  condition=(--if-match "$etag")
elif grep -Eq '\((404|NoSuchKey)\)' "$work/error"; then
  condition=(--if-none-match '*')
else
  cat "$work/error" >&2
  exit 1
fi
for file in "${assets[@]}"; do
  key="client-dist/$file"
  digest=$("${checksum[@]}" "$file" | cut -d' ' -f1)
  if "${s3[@]}" head-object --bucket "$MIRROR_S3_BUCKET" --key "$key" > "$work/head" 2>"$work/error"; then
    if [[ "$(jq -r '.Metadata.sha256' "$work/head")" != "$digest" ]]; then
      echo "::error::Versioned object already exists with different content: $file"
      exit 1
    fi
  elif grep -q '(404)' "$work/error"; then
    # One PUT avoids multipart completion failures on these bounded installers.
    "${s3[@]}" put-object --bucket "$MIRROR_S3_BUCKET" --key "$key" --body "$file" --if-none-match '*' \
      --metadata "sha256=$digest" --content-type application/octet-stream \
      --cache-control 'public,max-age=31536000,immutable' > /dev/null
  else
    cat "$work/error" >&2
    exit 1
  fi
  # Check the bytes at the installed client's exact URL before advertising this version.
  "${get[@]}" "$origin/$key" -o "$work/live"
  echo "$digest  $work/live" | "${checksum[@]}" -c -
  echo "Verified $key"
done
"${s3[@]}" put-object --bucket "$MIRROR_S3_BUCKET" --key "client-dist/$latest" --body "$latest" \
  "${condition[@]}" --content-type application/json --cache-control no-store > /dev/null
activated=true
"${get[@]}" "$origin/client-dist/$latest" -o "$work/live"
cmp "$latest" "$work/live"
for suffix in "${installers[@]}"; do
  expected="downloads/jieshangai-$VERSION-$suffix"
  digest=$("${checksum[@]}" "$expected" | cut -d' ' -f1)
  size=$(wc -c < "$expected" | tr -d '[:space:]')
  for prefix in /downloads /client-dist/downloads; do
    url="$origin$prefix/jieshangai-$suffix"
    status=$("${get[@]}" --range 0-31 -o "$work/prefix" -w '%{http_code}' "$url")
    [[ "$status" == 206 ]] || exit 1
    cmp "$work/prefix" <(head -c 32 "$expected")
    # A stale installer can have the same header and length as this release.
    # Verify the full, ordinary GET as well as resumable downloads.
    status=$("${get[@]}" --max-filesize "$size" -o "$work/live" -w '%{http_code}' "$url")
    if [[ "$status" != 200 || "$("${checksum[@]}" "$work/live" | cut -d' ' -f1)" != "$digest" ]]; then
      echo "::error::$url status or SHA-256 mismatch" >&2
      exit 1
    fi
  done
done
activation_verified=true
echo "Published and verified $VERSION for four platforms." >> "$GITHUB_STEP_SUMMARY"
