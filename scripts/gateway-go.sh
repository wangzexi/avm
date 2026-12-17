#!/bin/zsh
set -eu
cd "${0:A:h}/.."
gateway_tags=$(<scripts/gateway-tags)
# Tailscale 的 JSON 编解码依赖 encoding/json 的 v1 行为。
export GOEXPERIMENT=nojsonv2
subcommand=$1
shift
cd gateway
exec go "$subcommand" -tags "$gateway_tags" "$@"
