#!/usr/bin/env bash
# Offline integration test: real Git history and release files, only gh is stubbed.
set -euo pipefail
root=$(git rev-parse --show-toplevel)
tmp=$(mktemp -d)
trap 'rm -rf -- "$tmp"' EXIT
export GIT_CONFIG_GLOBAL=/dev/null GIT_CONFIG_NOSYSTEM=1
export ASSETS="$tmp/assets" PATH="$tmp/bin:$PATH" GITHUB_REF_NAME=v1.2.0
mkdir -p "$ASSETS" "$tmp/bin" "$tmp/repo/.github/workflows" "$tmp/repo/collector"
cat > "$tmp/bin/gh" <<'SH'
#!/usr/bin/env bash
set -eu
if [[ $1 == api ]]; then
  printf '%s\n' "$PAGES"
else
  [[ "$1 $2 $3 $4" == "release download v1.1.0 --dir" ]] || exit 1
  dest=$5
  shift 5
  while [[ $# -gt 0 ]]; do
    [[ $1 == --pattern ]]
    cp "$ASSETS/$2" "$dest/"
    shift 2
  done
fi
SH
chmod +x "$tmp/bin/gh"
cd "$tmp/repo"
git init -qb main
git config user.name test
git config user.email test@example.org
git config commit.gpgsign false
workflow=.github/workflows/release.yml
cp "$root/$workflow" "$workflow"
touch collector/Cargo.lock
git add . && git commit -qm base && git tag v1.1.0
git switch -qc side && git commit --allow-empty -qm side && git tag v9.0.0
git switch -q main
# Neither an unrelated job nor changes to the Collector scheduling are build inputs.
sed -i -e 's/Run Backend Tests/Test backend/' -e 's/needs: \[validate, prepare_collector\]/needs: validate/' "$workflow"
git commit -qam release && git tag "$GITHUB_REF_NAME" && git tag v1.2.0-rc.1

for platform in linux-amd64 macos-arm64 windows-amd64.exe; do
  echo "$platform" > "$ASSETS/yukideck-collector-$platform"
done
(cd "$ASSETS" && sha256sum yukideck-collector-* | sort > SHA256SUMS.txt)
other='{"tag_name":"v9.0.0","draft":false},{"tag_name":"v1.2.0","draft":false},{"tag_name":"v1.2.0-rc.1","draft":true}'
export PAGES
probe() {
  local expected=${1:-}
  RUNNER_TEMP=$(mktemp -d "$tmp/run.XXXXXX")
  export RUNNER_TEMP GITHUB_OUTPUT="$RUNNER_TEMP/outputs"
  touch "$GITHUB_OUTPUT"
  /usr/bin/python3 "$root/.github/scripts/reuse_collector.py"
  if [[ -n $expected ]]; then
    diff -u <(printf 'source=v1.1.0\nbuild_tag=%s\n' "$expected") "$GITHUB_OUTPUT"
    diff -r "$ASSETS" "$RUNNER_TEMP/verified-collector"
  else
    [[ ! -s $GITHUB_OUTPUT ]]
  fi
}

PAGES='[[]]'; probe                       # first release
PAGES="[[$other]]"; probe                 # no published ancestor
PAGES="[[$other],[{\"tag_name\":\"v1.1.0\",\"draft\":false}]]"; probe v1.1.0
PAGES='[[{"tag_name":"v1.1.0","draft":false,"body":"- **Collector build tag**: `v1.0.0`"}]]'
probe v1.0.0                              # preserve original build tag through a reuse chain
for path in collector/Cargo.lock rust-toolchain.toml "$workflow"; do
  if [[ $path == "$workflow" ]]; then
    sed -i 's/MACOSX_DEPLOYMENT_TARGET=11/MACOSX_DEPLOYMENT_TARGET=12/' "$path"
  else
    echo changed >> "$path"
  fi
  git add "$path" && git commit -qm change
  probe
  git revert --no-edit HEAD >/dev/null
done
mv "$ASSETS/SHA256SUMS.txt" "$tmp/sums"
probe                                     # missing manifest
head -1 "$tmp/sums" > "$ASSETS/SHA256SUMS.txt"
probe                                     # valid checksum for only one platform
cp "$tmp/sums" "$ASSETS/SHA256SUMS.txt"
echo corrupt >> "$ASSETS/yukideck-collector-macos-arm64"
probe                                     # checksum mismatch
mv "$ASSETS/yukideck-collector-linux-amd64" "$tmp/missing"
probe                                     # missing binary
echo 'Collector reuse checks passed.'
