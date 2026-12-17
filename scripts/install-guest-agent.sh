#!/bin/bash
set -euo pipefail
umask 077
base="$HOME/Library/Application Support/avm"
mkdir -p "$base" "$HOME/Library/LaunchAgents"
agent="$base/avm-agent"
plist="$HOME/Library/LaunchAgents/local.avm.guest.plist"
domain="gui/$(id -u)"
service="$domain/local.avm.guest"
stage=$(mktemp -d "$base/install.XXXXXX")
rollback=0
was_loaded=0
cleanup() {
    local result=$?
    set +e
    if (( rollback )); then
        if [ -f "$stage/previous-agent" ]; then
            mv -f "$stage/previous-agent" "$agent"
        elif [ -f "$agent" ]; then
            unlink "$agent"
        fi
        if [ -f "$stage/previous.plist" ]; then
            mv -f "$stage/previous.plist" "$plist"
        elif [ -f "$plist" ]; then
            unlink "$plist"
        fi
        if (( was_loaded )); then
            launchctl bootstrap "$domain" "$plist" ||
                printf '无法重新启动先前安装的子电脑 Agent。\n' >&2
        fi
    fi
    for file in "$stage"/{avm-agent,next.plist,previous-agent,previous.plist}; do
        if [ -f "$file" ]; then unlink "$file"; fi
    done
    rmdir "$stage"
    exit "$result"
}
trap cleanup EXIT
trap 'exit 129' HUP
trap 'exit 130' INT
trap 'exit 143' TERM
install -m 700 "$(dirname "$0")/avm-agent" "$stage/avm-agent"
/usr/bin/plutil -create xml1 "$stage/next.plist"
/usr/bin/plutil -insert Label -string local.avm.guest "$stage/next.plist"
/usr/bin/plutil -insert ProgramArguments -json '[]' "$stage/next.plist"
/usr/bin/plutil -insert ProgramArguments.0 -string "$agent" "$stage/next.plist"
/usr/bin/plutil -insert RunAtLoad -bool YES "$stage/next.plist"
/usr/bin/plutil -insert KeepAlive -bool YES "$stage/next.plist"
/usr/bin/plutil -lint "$stage/next.plist"
if [ -f "$agent" ]; then cp -p "$agent" "$stage/previous-agent"; fi
if [ -f "$plist" ]; then cp -p "$plist" "$stage/previous.plist"; fi
if launchctl print "$service" >/dev/null 2>&1; then
    launchctl bootout "$service"
    was_loaded=1
fi
rollback=1
mv -f "$stage/avm-agent" "$agent"
mv -f "$stage/next.plist" "$plist"
launchctl bootstrap "$domain" "$plist"
rollback=0
printf '子电脑 Agent 已注册。请在主电脑运行 avm exec -- /usr/bin/sw_vers 验证。\n'
