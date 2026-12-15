#!/usr/bin/env bash
set -euo pipefail

PATTERNS='@gmai[l]\.|@yaho[o]\.|@outloo[k]\.|@hotmai[l]\.|co-authored-b[y]|session_0[0-9A-Za-z]'
if [ -n "${HYGIENE_PATTERNS:-}" ]; then
  PATTERNS="$PATTERNS|$HYGIENE_PATTERNS"
fi

fail=0
report() { echo "public-hygiene: $1" >&2; fail=1; }

scan_text() {
  if printf '%s' "$2" | grep -qiE "$PATTERNS"; then
    report "$1 contains a forbidden term"
  fi
}

case "${1:-}" in
msg)
  scan_text "commit message" "$(cat "$2")"
  exit "$fail"
  ;;
esac

if git ls-files -z | grep -zv '^go\.sum$' | xargs -0 grep -IlinE "$PATTERNS" 2>/dev/null | grep -q .; then
  git ls-files -z | grep -zv '^go\.sum$' | xargs -0 grep -IlinE "$PATTERNS" 2>/dev/null | sed 's/^/  /' >&2
  report "forbidden term in tracked files"
fi

if git ls-files '*.go' | xargs grep -nP '^\s*//(?!go:|nolint)|\S\s+//\s' 2>/dev/null | grep -vE '"[^"]*//[^"]*"' | grep -q .; then
  git ls-files '*.go' | xargs grep -nP '^\s*//(?!go:|nolint)|\S\s+//\s' | grep -vE '"[^"]*//[^"]*"' >&2 || true
  report "code comments are not allowed"
fi

if git ls-files '*.yml' '*.yaml' | xargs grep -nP '^\s*#' 2>/dev/null | grep -q .; then
  report "workflow and config comments are not allowed"
fi

if [ -n "${HEAD_SHA:-}" ]; then
  range="$HEAD_SHA"
  case "${BASE_SHA:-}" in
    ""|0000000000000000000000000000000000000000) range="-n 50 $HEAD_SHA" ;;
    *) range="$BASE_SHA..$HEAD_SHA" ;;
  esac
  commits=$(git rev-list $range) || report "cannot list commits"
  for sha in $commits; do
    scan_text "commit $sha message" "$(git log -1 --format='%an <%ae>%n%cn <%ce>%n%B' "$sha")"
  done
fi

if [ "${PR_CHECK:-}" = "1" ]; then
  scan_text "pull request title" "${PR_TITLE:-}"
  scan_text "pull request description" "${PR_BODY:-}"
  if [ "${PR_AUTHOR:-}" = "dependabot[bot]" ]; then
    exit "$fail"
  fi
  section=$(printf '%s\n' "${PR_BODY:-}" | awk '/^## Public review[[:space:]]*$/{f=1;next} /^## /{f=0} f')
  if [ -z "$section" ]; then
    report "pull request description needs a '## Public review' section"
  else
    printf '%s\n' "$section" | grep -qE '^- Reviewer: .+' || report "Public review: missing '- Reviewer:' line"
    printf '%s\n' "$section" | grep -qE '^- Findings: 0[[:space:]]*$' || report "Public review: '- Findings: 0' is required"
    rc=$(printf '%s\n' "$section" | sed -n 's/^- Commit: \([0-9a-f]\{7,40\}\)[[:space:]]*$/\1/p' | head -1)
    if [ -z "$rc" ]; then
      report "Public review: missing '- Commit:' line"
    elif [ -n "${HEAD_SHA:-}" ] && [ "${HEAD_SHA#"$rc"}" = "$HEAD_SHA" ]; then
      report "Public review: reviewed commit is not the latest commit"
    fi
  fi
fi

exit "$fail"
