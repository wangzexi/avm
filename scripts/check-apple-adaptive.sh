#!/bin/zsh
set -eu
cd "${0:A:h}/.."
source scripts/dev-build-env.sh
export CARGO_HOME="$AVM_BUILD_STATE/cargo-home"
export CARGO_TARGET_DIR="$AVM_BUILD_STATE/cargo-target"
export RUSTFLAGS="-C target-feature=+simd128 --remap-path-prefix=$PWD=/avm --remap-path-prefix=$CARGO_HOME=/cargo"
command -v cargo >/dev/null
if [[ "$(wasm-bindgen --version)" != "wasm-bindgen 0.2.114" ]]; then
  print -u2 '需要 wasm-bindgen 0.2.114 和 wasm32-unknown-unknown 目标'
  exit 1
fi
builddir=$(mktemp -d "$TMPDIR/adaptive.XXXXXXXX")
trap 'rm -rf -- "$builddir"' EXIT
(cd third_party/zdesk-apple-adaptive && cargo build --locked --release --target wasm32-unknown-unknown)
wasm-bindgen --target web --out-dir "$builddir" "$CARGO_TARGET_DIR/wasm32-unknown-unknown/release/zdesk_apple_adaptive.wasm"
cmp "$builddir/zdesk_apple_adaptive.js" gateway/web/zdesk/zdesk_apple_adaptive.js
cmp "$builddir/zdesk_apple_adaptive_bg.wasm" gateway/web/zdesk/zdesk_apple_adaptive_bg.wasm
print 'Adaptive decoder build matches checked-in files'
