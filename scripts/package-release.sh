#!/bin/zsh
set -eu
cd "${0:A:h}/.."
if (( $# != 2 )); then
  print -u2 'Usage: scripts/package-release.sh "Developer ID Application: ..." notary-keychain-profile'
  exit 2
fi
identity=$1
profile=$2
[[ "$identity" == "Developer ID Application: "* ]] || { print -u2 'Developer ID Application certificate required'; exit 2; }
if ! security find-identity -v -p codesigning | grep -Fq "\"$identity\""; then
  print -u2 'The requested Developer ID Application identity is unavailable.'
  exit 1
fi

mkdir -p dist
[[ ! -e dist/avm.dmg ]] || { print -u2 'dist/avm.dmg already exists'; exit 1; }
stage=$(mktemp -d "$PWD/dist/stage.XXXXXX")
mounted=0
cleanup() {
  if (( mounted )) && ! hdiutil detach "$stage/verify" >/dev/null; then
    print -u2 "Could not detach the verification image at $stage/verify."
    return
  fi
  rm -rf -- "$stage"
}
trap cleanup EXIT
verify_app() {
  local app=$1
  codesign --verify --deep --strict "$app"
  local team
  team=$(codesign --display --verbose=4 "$app" 2>&1 | sed -n 's/^TeamIdentifier=//p')
  [[ -n "$team" && "$team" != 'not set' ]] || { print -u2 'Missing Developer ID team on avm.app.'; return 1; }
  local component component_team
  for component in "$app"/Contents/MacOS/{avm-vm-go,avm-network,avm-gateway} "$app/Contents/Resources/bootstrap/avm-agent"; do
    codesign --verify --strict "$component"
    component_team=$(codesign --display --verbose=4 "$component" 2>&1 | sed -n 's/^TeamIdentifier=//p')
    [[ "$component_team" == "$team" ]] || { print -u2 "Mismatched signing team for ${component:t}."; return 1; }
  done
  test -s "$app/Contents/Resources/ThirdParty/INDEX.txt"
}
bundle="$stage/avm.app"
source scripts/dev-build-env.sh
scripts/build-go-vm.sh "$bundle" release distribution
python3 scripts/collect-notices.py "$bundle/Contents/Resources/ThirdParty"
for component in "$bundle"/Contents/MacOS/{avm-vm-go,avm-network,avm-gateway} "$bundle/Contents/Resources/bootstrap/avm-agent"; do
  entitlements=()
  if [[ "${component:t}" == (avm-vm-go|avm-network) ]]; then
    entitlements=(--entitlements app/Virtualization.entitlements)
  fi
  codesign --force --options runtime --timestamp --sign "$identity" "${entitlements[@]}" "$component"
done
codesign --force --options runtime --timestamp --sign "$identity" "$bundle"
verify_app "$bundle"
mkdir "$stage/image"
mv "$bundle" "$stage/image/"
hdiutil create -volname avm -srcfolder "$stage/image" -format UDZO "$stage/avm.dmg"
codesign --timestamp --sign "$identity" "$stage/avm.dmg"
xcrun notarytool submit "$stage/avm.dmg" --keychain-profile "$profile" --wait \
  --output-format json > "$stage/notary-result.json"
python3 - "$stage/notary-result.json" <<'PY'
import json
import pathlib
import sys

result = json.loads(pathlib.Path(sys.argv[1]).read_text())
print(f"Notarization {result.get('id', 'unknown')}: {result.get('status', 'unknown')}")
if result.get("status") != "Accepted":
    raise SystemExit("Apple did not accept the release image for notarization.")
PY
xcrun stapler staple "$stage/avm.dmg"
xcrun stapler validate "$stage/avm.dmg"
codesign --verify --strict "$stage/avm.dmg"
hdiutil verify "$stage/avm.dmg"
mkdir "$stage/verify"
hdiutil attach -readonly -nobrowse -mountpoint "$stage/verify" "$stage/avm.dmg"
mounted=1
verify_app "$stage/verify/avm.app"
hdiutil detach "$stage/verify"
mounted=0
mv "$stage/avm.dmg" dist/avm.dmg
