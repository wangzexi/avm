#!/bin/zsh
set -eu
export PATH=/opt/homebrew/bin:$PATH

output=()
fixture_json=
if [[ $# == 2 && $1 == --output-dir && -n $2 ]]; then
  mkdir -p -- "$2"
  output=("${2:A}")
elif [[ $# == 2 && $1 == --fixtures && -n $2 ]]; then
  fixture_json="${2:A}"
elif [[ $# != 0 ]]; then
  print -u2 '用法：scripts/check-page.sh [--output-dir 产物目录 | --fixtures 夹具文件]'
  exit 2
fi

cd "${0:A:h}/.."
mkdir -p .build-state
scratch=$(mktemp -d "$PWD/.build-state/page-render.XXXXXXXX")
trap 'rm -rf -- "$scratch"' EXIT
export TMPDIR="$scratch"
if [[ -z "$fixture_json" ]]; then
  fixture_json="$scratch/fixtures.json"
  (cd vm-go && AVM_PAGE_FIXTURE_OUTPUT="$fixture_json" GOPROXY=off GOSUMDB=off \
    go test -run '^TestExportNetworkPageFixtures$' -count=1 .)
fi
if [[ ! -s "$fixture_json" ]]; then
  print -u2 "缺少页面夹具：$fixture_json"
  exit 1
fi
renderer="$PWD/tests/network-plan"
/usr/bin/clang -fobjc-arc -Wall -Werror -framework AppKit -framework WebKit \
  "$renderer/render.m" -o "$scratch/check-page"
"$scratch/check-page" "$PWD/vm-go/network_plan.html" "$renderer/observe-errors.js" \
  "$renderer/assert-layout.js" "$fixture_json" "${output[@]}"
