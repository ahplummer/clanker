#!/usr/bin/env bash
# Snapshot public, non-fork GitHub repos and their READMEs into content/repos.json.
# Requires: gh (authenticated), jq. Usage: scripts/sync-repos.sh [github-user]
set -euo pipefail

content="$(cd "$(dirname "$0")/.." && pwd)/content"
user="${1:-$(jq -er .github_user "$content/owner.json")}"
out="$content/repos.json"
tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT

gh repo list "$user" --visibility public --source --limit 1000 \
  --json name,description,url,primaryLanguage,isArchived,stargazerCount,pushedAt > "$tmp/list.json"

fetch_readme() {
  local name="$1"
  if ! gh api "repos/$user/$name/readme" -H "Accept: application/vnd.github.raw" \
      > "$tmp/$name.readme" 2> "$tmp/$name.err"; then
    # A repo without a README is normal. Anything else should stop the sync.
    grep -q "HTTP 404" "$tmp/$name.err" || { cat "$tmp/$name.err" >&2; return 1; }
    : > "$tmp/$name.readme"
  fi
  jq -n --arg name "$name" --rawfile readme "$tmp/$name.readme" \
    '{name: $name, readme: $readme}' > "$tmp/$name.entry"
}
export -f fetch_readme
export user tmp

jq -r '.[].name' "$tmp/list.json" | xargs -P 8 -I{} bash -c 'fetch_readme "$1"' _ {}
find "$tmp" -name '*.entry' -exec cat {} + \
  | jq -s 'map({(.name): .readme}) | add // {}' > "$tmp/readmes.json"

jq --slurpfile readmes "$tmp/readmes.json" '
  map({
    name,
    description: (.description // ""),
    url,
    language: (.primaryLanguage.name // ""),
    archived: .isArchived,
    stars: .stargazerCount,
    pushed_at: .pushedAt,
    readme: ($readmes[0][.name] // "")
  }) | sort_by(.pushed_at) | reverse' "$tmp/list.json" > "$tmp/repos.json"
mv "$tmp/repos.json" "$out"
echo "wrote $(jq length "$out") repos to $out"
