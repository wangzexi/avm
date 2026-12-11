#!/bin/zsh
# Turns a running, logged-in guest into a template for `avm-vm-go -clone-from`.
# Makes it boot straight to the desktop and never lock, then installs the
# personalize script as root and a sudoers rule that lets the Guest Agent run
# only that script without a password. Asks once for the guest administrator's
# password. Automatic login keeps it inside the guest, as macOS always does.
#
#   scripts/prepare-template.sh <avm binary> <profile>
set -eu
avm=$1 profile=$2
here=${0:A:h}
script=$(base64 < "$here/guest-personalize.sh" | tr -d '\n')
printf 'Guest administrator password: ' >&2
read -rs password; echo >&2
target='/Library/Application Support/avm/personalize'
rule='%admin ALL=(root) NOPASSWD: /Library/Application\ Support/avm/personalize'
"$avm" -root "$profile" exec -- /bin/sh -c "
set -e
s() { printf '%s\n' \"\$AVM_PW\" | sudo -S -p '' \"\$@\"; }
AVM_PW=\$(printf '%s' '$(printf '%s' "$password" | base64)' | base64 -D)
# The host's own login already protects the guest; a second lock only gets in
# the way, and nothing can unlock it unattended.
s sysadminctl -autologin set -userName \"\$(id -un)\" -password \"\$AVM_PW\"
sysadminctl -screenLock off -password \"\$AVM_PW\"
sysadminctl -screenLock status 2>&1 | grep -qi 'screenLock is off' || { echo 'screen lock is still on' >&2; exit 1; }
defaults -currentHost write com.apple.screensaver idleTime -int 0
s defaults write /Library/Preferences/com.apple.loginwindow autoLoginUserScreenLocked -bool false
tmp=\$(mktemp)
printf '%s' '$script' | base64 -D > \"\$tmp\"
s mkdir -p '/Library/Application Support/avm'
s install -o root -g wheel -m 755 \"\$tmp\" '$target'
printf '%s\n' '$rule' > \"\$tmp\"
s visudo -c -f \"\$tmp\" > /dev/null
s install -o root -g wheel -m 440 \"\$tmp\" /etc/sudoers.d/avm-personalize
rm -f \"\$tmp\"
sudo -n -l '$target' > /dev/null && echo 'template prepared: no login or screen lock; personalize runs without a password'
"
