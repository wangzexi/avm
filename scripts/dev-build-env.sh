# 构建和测试会切换模块目录，缓存路径需要使用同一基准。
avm_build_path="${AVM_BUILD_STATE:-$HOME/.avm-dev/build-sandbox}"
avm_build_path="${avm_build_path:A}"
avm_dev_root="${HOME:A}/.avm-dev"
avm_repo_root="${PWD:A}"
if [[ "$avm_build_path" != "$avm_dev_root" && "$avm_build_path" != "$avm_dev_root/"* && \
      "$avm_build_path" != "$avm_repo_root" && "$avm_build_path" != "$avm_repo_root/"* ]]; then
  print -u2 'AVM_BUILD_STATE must be within the repository or ~/.avm-dev.'
  exit 1
fi
export AVM_BUILD_STATE="$avm_build_path"
mkdir -p "$AVM_BUILD_STATE"/{tmp,go-cache,go-mod,clang-cache,xdg-cache,swift-cache,swift-config,swift-security}
export TMPDIR="$AVM_BUILD_STATE/tmp"
export GOCACHE="$AVM_BUILD_STATE/go-cache"
export GOMODCACHE="$AVM_BUILD_STATE/go-mod"
export CLANG_MODULE_CACHE_PATH="$AVM_BUILD_STATE/clang-cache"
export XDG_CACHE_HOME="$AVM_BUILD_STATE/xdg-cache"

build_swift_agent() (
  cd app || exit
  local mode=$1 bin
  local flags=(--cache-path "$AVM_BUILD_STATE/swift-cache"
    --config-path "$AVM_BUILD_STATE/swift-config"
    --security-path "$AVM_BUILD_STATE/swift-security" -c "$mode")
  swift build "${flags[@]}" --product avm-agent >&2 || exit
  bin=$(swift build "${flags[@]}" --show-bin-path) || exit
  if [[ ! -x "$bin/avm-agent" ]]; then
    print -u2 "未找到构建的 Agent：$bin/avm-agent"
    exit 1
  fi
  print -r -- "$bin/avm-agent"
)
