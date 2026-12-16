# Dependencies

## Go VM process (`vm-go/`)

| Dependency | Version | License | Use |
| --- | --- | --- | --- |
| golang.org/x/sys | v0.50.0 | BSD-3-Clause | `clonefile(2)` for APFS clones of a template guest |
| github.com/willscott/go-nfs | v0.1.0 | Apache-2.0 | NFSv3 server that shares host folders with the guest |
| github.com/go-git/go-billy/v5 | v5.9.2 | Apache-2.0 | Filesystem interface go-nfs serves |
| github.com/willscott/go-nfs-client | v0.0.0-20261119163802-435f28074572 | BSD-2-Clause | XDR encoding used by go-nfs |
| github.com/rasky/go-xdr | v0.0.0-20170124162913-1a41d1a06c93 | ISC | XDR decoding used by go-nfs |
| github.com/google/uuid | v1.6.0 | BSD-3-Clause | NFS file handles |
| github.com/hashicorp/golang-lru/v2 | v2.0.7 | MPL-2.0 | NFS file handle cache |

## Go gateway (`gateway/`)

| Dependency | Version | License | Use |
| --- | --- | --- | --- |
| github.com/sagernet/sing-box | v1.13.14 | GPL-3.0-or-later | Embedded proxy core: outbound protocols and `detour` chains |
| github.com/miekg/dns | v1.1.72 | BSD-3-Clause | Decode and encode guest DNS messages for the embedded sing-box DNS router |
| github.com/sagernet/sing | v0.8.11 | GPL-3.0-or-later | sing-box foundation library |
| github.com/sagernet/tailscale | v1.92.4-sing-box-1.13-mod.7 | BSD-3-Clause | WireGuard 隧道、ACL 与 Tailscale 登录 |
| github.com/go-json-experiment/json | v0.0.0-20260214004413-d219187c3433 | BSD-3-Clause | Tailscale 间接依赖，兼容 Go 1.27 的标准库 JSON API |
| github.com/sagernet/gvisor | v0.0.0-20250811.0-sing-box-mod.1 | Apache-2.0 | User-space TCP/IP stack that terminates the guest's flows |

Many further modules are pulled in transitively by sing-box.
`scripts/collect-notices.py` copies the license and notice files of every Go
module linked into the release and fails when one has none; the licenses
themselves have not been audited. avm as a whole is released under GPL-3.0
because sing-box is linked in; Tart stays an external program.

Apple frameworks are supplied by macOS;
the distribution script does not bundle Tart, a macOS IPSW, or a guest image.

## Package verification

The release script requires a Developer ID Application identity and a
notarytool keychain profile. The audit machine currently has an Apple
Development identity. Developer ID signing and notarization are pending.

The distribution bundle uses `local.avm` and stores its guest under
`~/.avm`. Development builds use
`local.avm.go.dev` and `~/.avm-dev`. The distribution
bundle ignores the development profile environment variable and rejects
the development profile CLI flag. Share selection protects both data
directories.

## Go virtual machine development build

These dependencies are used by the separate Go development build.

| Dependency | Version | License | Use |
| --- | --- | --- | --- |
| Code-Hex/vz/v4 | v4.0.0-20261123071726-0ec4d9e82d53 | MIT | Apple Virtualization.framework and the native VM window |
| purego | v0.11.3 | Apache-2.0 | macOS framework bridge |
| golang.org/x/mod | v0.43.0 | BSD-3-Clause | Module and version utilities |

| Go launcher dependency | Version | License |
| --- | --- | --- |
| MyGo | v0.9.2 | MIT |
| go-text/typesetting | v0.3.5 | Unlicense OR BSD-3-Clause |
| golang.org/x/image | v0.46.0 | BSD-3-Clause |
| golang.org/x/net | v0.59.0 | BSD-3-Clause |
| golang.org/x/text | v0.43.0 | BSD-3-Clause |

| Bundled data | Source commit (rule-set branch) | License | Use |
| --- | --- | --- | --- |
| geosite-cn.srs | SagerNet/sing-geosite 2e7430fc | GPL-3.0; built from v2fly/domain-list-community (MIT) | Domestic domain matching |
| geosite-category-ai-!cn.srs | SagerNet/sing-geosite rule-set branch, fetched 2026-12-08 | GPL-3.0; built from v2fly/domain-list-community (MIT) | AI service domain matching |
| geosite-openai.srs, geosite-google-deepmind.srs, geosite-anthropic.srs, geosite-xai.srs | SagerNet/sing-geosite rule-set branch, fetched 2026-12-15 | GPL-3.0; built from v2fly/domain-list-community (MIT) | ChatGPT and Gemini domain matching, once split off the AI rule |
| geosite-google.srs, geosite-youtube.srs, geosite-apple.srs, geosite-microsoft.srs, geosite-github.srs, geosite-telegram.srs, geosite-twitter.srs, geosite-netflix.srs | SagerNet/sing-geosite rule-set branch, fetched 2026-12-16 | GPL-3.0; built from v2fly/domain-list-community (MIT) | Rules the user can drag onto the routing page |
| geoip-cn.srs | SagerNet/sing-geoip 66c864fc | GPL-3.0 build scripts; MaxMind GeoLite2 data (CC BY-SA 4.0, attribution required) | Domestic address matching |
| Lucide icons zap, ban, loader-circle (inline in network_plan.html) | lucide-icons/lucide | ISC | Routing page icons |
