#!/bin/zsh
set -eu
export PATH=/opt/homebrew/bin:$PATH

output=()
if [[ $# == 2 && $1 == --output-dir && -n $2 ]]; then
  mkdir -p -- "$2"
  output=("${2:A}")
elif [[ $# != 0 ]]; then
  print -u2 '用法：scripts/check-page.sh [--output-dir 产物目录]'
  exit 2
fi

cd "${0:A:h}/.."
mkdir -p .build-state
scratch=$(mktemp -d "$PWD/.build-state/page-render.XXXXXXXX")
trap 'rm -rf -- "$scratch"' EXIT
export TMPDIR="$scratch"
fixtures="$PWD/tests/network-plan"
(cd vm-go && AVM_PAGE_FIXTURE_OUTPUT="$scratch/fixtures.json" GOPROXY=off GOSUMDB=off \
  go test -run '^TestExportNetworkPageFixtures$' -count=1 .)
/usr/bin/clang -fobjc-arc -Wall -Werror -framework AppKit -framework WebKit \
  "$fixtures/render.m" -o "$scratch/check-page"
"$scratch/check-page" "$PWD/vm-go/network_plan.html" "$fixtures/observe-errors.js" \
  "$fixtures/assert-layout.js" "$scratch/fixtures.json" "${output[@]}"
