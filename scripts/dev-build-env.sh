# Build and test state stays under the AVM development data directory.
AVM_BUILD_STATE="${AVM_BUILD_STATE:-$HOME/Library/Application Support/avm-dev/build-sandbox}"
avm_build_path="${AVM_BUILD_STATE:A}"
avm_dev_root="${HOME:A}/Library/Application Support/avm-dev"
avm_repo_root="${PWD:A}"
if [[ "$avm_build_path" != "$avm_dev_root" && "$avm_build_path" != "$avm_dev_root/"* && \
      "$avm_build_path" != "$avm_repo_root" && "$avm_build_path" != "$avm_repo_root/"* ]]; then
  print -u2 'AVM_BUILD_STATE must be within the repository or avm-dev.'
  exit 1
fi
mkdir -p "$AVM_BUILD_STATE"/{tmp,go-cache,go-mod,clang-cache,xdg-cache,swift-cache,swift-config,swift-security}
export AVM_BUILD_STATE
export TMPDIR="$AVM_BUILD_STATE/tmp"
export GOCACHE="$AVM_BUILD_STATE/go-cache"
export GOMODCACHE="$AVM_BUILD_STATE/go-mod"
export CLANG_MODULE_CACHE_PATH="$AVM_BUILD_STATE/clang-cache"
export XDG_CACHE_HOME="$AVM_BUILD_STATE/xdg-cache"
