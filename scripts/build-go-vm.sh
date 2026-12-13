#!/bin/zsh
set -eu
cd "${0:A:h}/.."
source scripts/dev-build-env.sh
gateway_tags=$(<scripts/gateway-tags)
bundle="${1:-$HOME/.avm-dev/AVM-Dev.app}"
mode="${2:-debug}"
variant="${3:-development}"
case "$mode" in
  debug|release) ;;
  *) print -u2 'Build mode must be debug or release'; exit 2 ;;
esac
case "$variant" in
  development) bundle_id=local.avm.go.dev ;;
  distribution) bundle_id=local.avm ;;
  *) print -u2 'Bundle variant must be development or distribution'; exit 2 ;;
esac
resources="$bundle/Contents/Resources/bootstrap"
# A release names its version, the GitHub repository that publishes updates and
# the key they are signed with. Without them the build never updates itself.
version="${AVM_VERSION:-0.0.0}"
update_flags="-X local.avm/vm/internal/update.version=$version -X local.avm/vm/internal/update.repository=${AVM_REPOSITORY:-} -X local.avm/vm/internal/update.publicKey=${AVM_UPDATE_KEY:-}"
swift_flags=()
if [[ -n ${AVM_BUILD_STATE:-} ]]; then
  swift_flags=(--cache-path "$AVM_BUILD_STATE/swift-cache" --config-path "$AVM_BUILD_STATE/swift-config" --security-path "$AVM_BUILD_STATE/swift-security")
fi
mkdir -p "$bundle/Contents/MacOS" "$resources"
install -m 644 app/AppIcon.icns "$bundle/Contents/Resources/AppIcon.icns"
install -m 644 README.md "$bundle/Contents/Resources/README.md"
(cd app && swift build "${swift_flags[@]}" -c "$mode" --product avm-agent)
guest_bin="$(cd app && swift build "${swift_flags[@]}" -c "$mode" --show-bin-path)/avm-agent"
install -m 755 "$guest_bin" scripts/install-guest-agent.sh 'scripts/Install Guest Agent.command' "$resources/"
cat > "$bundle/Contents/Info.plist" <<'PLIST'
<?xml version="1.0" encoding="UTF-8"?>
<plist version="1.0"><dict>
<key>CFBundleExecutable</key><string>avm</string>
<key>CFBundleIdentifier</key><string>local.avm.go.dev</string>
<key>CFBundleName</key><string>avm</string>
<key>CFBundleDisplayName</key><string>avm</string>
<key>CFBundleVersion</key><string>1</string>
<key>CFBundleShortVersionString</key><string>0.0.0</string>
<key>NSMicrophoneUsageDescription</key><string>Allow avm to send your Mac microphone input to this virtual machine when enabled.</string>
<key>CFBundlePackageType</key><string>APPL</string>
<key>CFBundleIconFile</key><string>AppIcon</string>
<!-- The launcher only supervises; the programs with windows show themselves in the Dock. -->
<key>LSUIElement</key><true/>
</dict></plist>
PLIST
/usr/libexec/PlistBuddy -c "Set :CFBundleIdentifier $bundle_id" -c "Set :CFBundleVersion $version" -c "Set :CFBundleShortVersionString $version" "$bundle/Contents/Info.plist"
print -r -- "$version" > "$bundle/Contents/Resources/version"
(cd vm-go && go build -mod=readonly -trimpath -ldflags "$update_flags" -o "$bundle/Contents/MacOS/avm-vm-go" .)
install -m 755 "$bundle/Contents/MacOS/avm-vm-go" "$bundle/Contents/MacOS/avm-network"
(cd gateway && GOEXPERIMENT=nojsonv2 go build -mod=readonly -trimpath -tags "$gateway_tags" -o "$bundle/Contents/MacOS/avm-gateway" .)
(cd vm-go && go build -mod=readonly -trimpath -ldflags "-X main.variant=$variant" -o "$bundle/Contents/MacOS/avm" ./cmd/avm)
# The settings window asks Apple which macOS to download, which needs the
# entitlement too.
for program in avm-vm-go avm-network; do
  codesign --force --sign - --entitlements app/Virtualization.entitlements "$bundle/Contents/MacOS/$program"
done
codesign --force --sign - "$bundle"
codesign --verify --deep --strict "$bundle"
echo "$bundle"
