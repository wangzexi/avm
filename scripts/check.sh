#!/bin/zsh
set -eu
export PATH=/opt/homebrew/bin:$PATH
cd "${0:A:h}/.."
source scripts/dev-build-env.sh
python3 tests/guest-agent-install.py
if command -v node >/dev/null; then
  for test in route-editor tailnet-settings web-manifest web-desktop web-adaptive web-aes; do node tests/$test.js; done
else
  echo "skip page tests: no node"
fi
agent=$(build_swift_agent debug)
# 每次使用新的夹具路径，让 Go 重新导出页面数据并保留其他包的测试缓存。
scratch=$(mktemp -d "$TMPDIR/check.XXXXXXXX")
trap 'rm -rf -- "$scratch"' EXIT
clang -fobjc-arc -framework AppKit -framework AVFoundation -framework Virtualization -framework WebKit \
  tests/window-close.m -o "$scratch/window-close"
"$scratch/window-close"
fixtures="$scratch/fixtures.json"
(cd vm-go && AVM_AGENT="$agent" AVM_PAGE_FIXTURE_OUTPUT="$fixtures" go test ./... && go vet ./...)
scripts/check-page.sh --fixtures "$fixtures"
(cd gateway && test -z "$(gofmt -l .)")
scripts/gateway-go.sh vet ./...
python3 tests/gateway-race-coverage.py
echo "check ok"
