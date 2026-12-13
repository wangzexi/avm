#!/bin/zsh
set -eu
export PATH=/opt/homebrew/bin:$PATH
cd "${0:A:h}/.."
source scripts/dev-build-env.sh
gateway_tags=$(<scripts/gateway-tags)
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
# The host side of the command channel is tested against the agent itself.
(cd vm-go && AVM_AGENT="$PWD/../app/.build/debug/avm-agent" go test ./... && go vet ./...)
(cd gateway && export GOEXPERIMENT=nojsonv2 && test -z "$(gofmt -l .)" && go vet -tags "$gateway_tags" ./... && go test -tags "$gateway_tags" -race ./...)
echo "check ok"
