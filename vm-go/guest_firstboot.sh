#!/bin/sh
# Runs once, as root, on the first boot of a new guest: it does what Setup
# Assistant would otherwise ask the user to do. Takes the user name and password.
exec >>/var/log/avm-firstboot.log 2>&1
user=$1 password=$2
support="/Library/Application Support/avm"
daemon=/Library/LaunchDaemons/local.avm.firstboot.plist
# It carries the password.
chmod 600 "$daemon"

# sysadminctl cannot set automatic login this early, so write what it would:
# the password, scrambled with the key loginwindow expects.
autologin() {
	(umask 077; /usr/bin/perl -e '
		my @key = (0x7D, 0x89, 0x52, 0x23, 0xD2, 0xBC, 0xDD, 0xEA, 0xA3, 0xB9, 0x1F);
		my @text = (unpack("C*", $ARGV[0]), 0);
		push @text, 0 while @text % 12;
		print pack("C*", map { $text[$_] ^ $key[$_ % @key] } 0 .. $#text);
	' -- "$password" >/etc/kcpassword) || exit 1
	chown root:wheel /etc/kcpassword
	chmod 600 /etc/kcpassword
}

finish() {
	# The file whose place was taken to get a daemon owned by root.
	chown root:wheel /private/etc/networks
	rm -f "$daemon"
	rm -rf "$support"
	reboot
}

# Accounts can only be made once Open Directory answers.
until dscl . -list /Users >/dev/null 2>&1; do sleep 2; done
id "$user" >/dev/null 2>&1 ||
	sysadminctl -addUser "$user" -fullName "$user" -password "$password" -admin || exit 1
# Right after the account is made the system still answers from a membership
# cache that does not know it, so the new user is not yet an administrator.
dsmemberutil flushcache
dscacheutil -flushcache
home="/Users/$user"
createhomedir -c -u "$user"
# 账号的 UID 要到首启创建后才确定。
if [ -f "$support/authorized_keys" ]; then
	/bin/sh "$support/authorize-ssh.sh" "$home" <"$support/authorized_keys" || exit 1
	chown "$user:staff" "$home/.ssh" "$home/.ssh/authorized_keys" || exit 1
fi
mkdir -p "$home/Library/Application Support/avm" "$home/Library/LaunchAgents" "$home/Library/Preferences"

# The Guest Agent, started at every login.
agent="$home/Library/Application Support/avm/avm-agent"
install -m 700 "$support/avm-agent" "$agent" || exit 1
cat >"$home/Library/LaunchAgents/local.avm.guest.plist" <<PLIST
<?xml version="1.0" encoding="UTF-8"?>
<plist version="1.0"><dict>
<key>Label</key><string>local.avm.guest</string>
<key>ProgramArguments</key><array><string>$agent</string></array>
<key>RunAtLoad</key><true/>
<key>KeepAlive</key><true/>
</dict></plist>
PLIST

# Settings that can only be made from inside the user's session. Removes itself.
quoted=$(printf %s "$password" | sed "s/'/'\\\\''/g")
login="$home/Library/Application Support/avm/first-login.sh"
(umask 077; : >"$login")
cat >"$login" <<LOGIN
#!/bin/sh
sysadminctl -screenLock off -password '$quoted'
defaults -currentHost write com.apple.screensaver idleTime -int 0
rm -f "\$HOME/Library/LaunchAgents/local.avm.first-login.plist" "\$0"
LOGIN
cat >"$home/Library/LaunchAgents/local.avm.first-login.plist" <<PLIST
<?xml version="1.0" encoding="UTF-8"?>
<plist version="1.0"><dict>
<key>Label</key><string>local.avm.first-login</string>
<key>ProgramArguments</key><array><string>/bin/sh</string><string>$home/Library/Application Support/avm/first-login.sh</string></array>
<key>RunAtLoad</key><true/>
</dict></plist>
PLIST

# Skip the screens shown at a new user's first login.
assistant="$home/Library/Preferences/com.apple.SetupAssistant"
for key in DidSeeAccessibility DidSeeActivationLock DidSeeAppearanceSetup DidSeeAppStore DidSeeCloudSetup \
	DidSeeIntelligence DidSeeLockdownMode DidSeePrivacy DidSeeScreenTime DidSeeSiriSetup DidSeeSyncSetup \
	DidSeeSyncSetup2 DidSeeTermsOfAddress DidSeeTouchIDSetup DidSeeTrueTonePrivacy SkipFirstLoginOptimization; do
	defaults write "$assistant" "$key" -bool true
done
version=$(sw_vers -productVersion)
build=$(sw_vers -buildVersion)
defaults write "$assistant" LastSeenCloudProductVersion -string "$version"
defaults write "$assistant" LastSeenBuddyBuildVersion -string "$build"
chown -R "$user:staff" "$home"

# Straight to the desktop, and never locked or asleep: the host's own login
# already protects the guest at its screen.
autologin
defaults write /Library/Preferences/com.apple.loginwindow autoLoginUser "$user"
defaults write /Library/Preferences/com.apple.loginwindow autoLoginUserScreenLocked -bool false
pmset -a sleep 0 displaysleep 0

# A guest's disk is small: a macOS update is fetched only when the user asks.
# Checking and the security data updates stay on.
updates=/Library/Preferences/com.apple.SoftwareUpdate
defaults write "$updates" AutomaticDownload -bool false
defaults write "$updates" AutomaticallyInstallMacOSUpdates -bool false

# macOS 可能因名称冲突给 Bonjour 名加后缀。
for name in ComputerName LocalHostName HostName; do
	if ! scutil --set "$name" AVM; then
		printf '首启名称设置失败，无法将 %s 设为 AVM\n' "$name"
	elif ! actual=$(scutil --get "$name"); then
		printf '首启名称校验失败，无法读回 %s\n' "$name"
	elif [ "$actual" != AVM ]; then
		printf '首启名称校验失败，%s 应为 AVM，读回为 "%s"\n' "$name" "$actual"
	else
		printf '首启名称校验通过，%s 为 %s\n' "$name" "$actual"
	fi
done

# Remote Login and Screen Sharing, for the user's own devices: nothing but
# Tailscale reaches into the guest from outside. Both take effect at the reboot,
# and a guest without them is still a working guest.
launchctl enable system/com.openssh.sshd || true
launchctl enable system/com.apple.screensharing || true

finish
