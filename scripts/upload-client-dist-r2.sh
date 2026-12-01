#!/usr/bin/env bash
set -euo pipefail
: "${MIRROR_S3_ENDPOINT:?}" "${MIRROR_S3_BUCKET:?}" "${VERSION:?}" "${AWS_ACCESS_KEY_ID:?}" "${AWS_SECRET_ACCESS_KEY:?}"
cd client-dist
origin=https://jieshangai.com
latest=updates/stable/latest.json
jq -e --arg v "$VERSION" '.version == $v and (.platforms | keys == ["darwin-aarch64","darwin-x86_64","windows-aarch64","windows-x86_64"])' "$latest"
assets=()
for platform in darwin-aarch64 darwin-x86_64 windows-aarch64 windows-x86_64; do
  url=$(jq -er --arg p "$platform" '.platforms[$p].url' "$latest")
  bundle=${url##*/}
  [[ "$url" == "$origin/client-dist/updates/stable/$bundle" && "$bundle" == "jieshangai-$VERSION-$platform."* && "$bundle" != *[^a-zA-Z0-9._-]* ]]
  file="updates/stable/$bundle"
  test -s "$file"
  test -s "$file.sig"
  [[ "$(cat "$file.sig")" == "$(jq -er --arg p "$platform" '.platforms[$p].signature' "$latest")" ]]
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
  fi
done

work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
s3=(aws --endpoint-url "$MIRROR_S3_ENDPOINT" s3api)
get=(curl --fail --silent --show-error --retry 3 --retry-all-errors)
for file in "${assets[@]}"; do
  key="client-dist/$file"
  digest=$(sha256sum "$file" | cut -d' ' -f1)
  if "${s3[@]}" head-object --bucket "$MIRROR_S3_BUCKET" --key "$key" > "$work/head" 2>"$work/error"; then
    if [[ "$(jq -r '.Metadata.sha256' "$work/head")" != "$digest" ]]; then
      echo "::error::Versioned object already exists with different content: $file"
      exit 1
    fi
  elif grep -q '(404)' "$work/error"; then
    aws --endpoint-url "$MIRROR_S3_ENDPOINT" s3 cp "$file" "s3://$MIRROR_S3_BUCKET/$key" \
      --metadata "sha256=$digest" --cache-control 'public,max-age=31536000,immutable' --only-show-errors
  else
    cat "$work/error" >&2
    exit 1
  fi
  # Check the bytes at the installed client's exact URL before advertising this version.
  "${get[@]}" "$origin/$key" -o "$work/live"
  echo "$digest  $work/live" | sha256sum -c -
  echo "Verified $key"
done
"${s3[@]}" put-object --bucket "$MIRROR_S3_BUCKET" --key "client-dist/$latest" --body "$latest" \
  --content-type application/json --cache-control no-store > /dev/null
"${get[@]}" "$origin/client-dist/$latest" -o "$work/live"
cmp "$latest" "$work/live"
for suffix in "${installers[@]}"; do
  expected="downloads/jieshangai-$VERSION-$suffix"
  for prefix in /downloads /client-dist/downloads; do
    status=$("${get[@]}" --range 0-31 -o "$work/prefix" -w '%{http_code}' "$origin$prefix/jieshangai-$suffix")
    [[ "$status" == 206 ]]
    cmp "$work/prefix" <(head -c 32 "$expected")
  done
done
echo "Published and verified $VERSION for four platforms." >> "$GITHUB_STEP_SUMMARY"
