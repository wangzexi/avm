#!/bin/zsh
# Builds the current source and opens a second, disposable AVM for testing.
# Its app bundle and profile are separate, so the VM in daily use keeps running.
set -eu
cd "${0:A:h}/.."
dev="$HOME/.avm-dev"
app="$dev/AVM-Dev.app"
# Rebuilding would replace binaries under a running test VM.
if pgrep -qf 'AVM-Dev\.app/Contents/MacOS/'; then
  print -u2 'dev 虚拟机还开着，请先关掉再运行。'
  exit 1
fi
scripts/build-go-vm.sh "$app"
mkdir -p "$dev"
chmod 700 "$dev"
# Lets tests see the guest screen and click in it, e.g. through setup prompts.
export AVM_DEV_INPUT=1
# 设置页直接读源文件，改完页面关掉再打开设置窗口即可，不用重启。
export AVM_DEV_PAGE="$PWD/vm-go/network_plan.html"
exec "$app/Contents/MacOS/avm" -root "$dev"
