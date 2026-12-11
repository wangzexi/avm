#!/bin/zsh
set -eu
export PATH=/opt/homebrew/bin:$PATH
cd "${0:A:h}/.."
source scripts/dev-build-env.sh
swift_flags=()
if [[ -n ${AVM_BUILD_STATE:-} ]]; then
  swift_flags=(--cache-path "$AVM_BUILD_STATE/swift-cache" --config-path "$AVM_BUILD_STATE/swift-config" --security-path "$AVM_BUILD_STATE/swift-security")
fi
python3 tests/guest-agent-install.py
if command -v node >/dev/null; then
  node tests/route-editor.js
else
  echo "skip tests/route-editor.js: no node"
fi
(cd app && swift build "${swift_flags[@]}")
swiftc -parse-as-library app/Sources/avm-guest/DesktopShares.swift tests/guest-desktop-shares.swift -o app/.build/guest-desktop-shares-test
app/.build/guest-desktop-shares-test "$PWD/app/.build"
(cd vm-go && go test ./... && go vet ./...)
(cd gateway && test -z "$(gofmt -l .)" && go vet -tags with_quic,with_utls ./... && go test -tags with_quic,with_utls -race ./...)
echo "check ok"
