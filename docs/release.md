# 发布与更新

## GitHub 发布流程

版本标签 `vX.Y.Z` 触发 [release 工作流](../.github/workflows/release.yml)。工作流刷新分流规则集、运行 `scripts/check.sh`、构建发行版、收集第三方许可文件、临时签署应用并打包。发布为预发布版，附件是 `avm.zip`、`update.json` 和 `update.json.sig`。确认该版本可用后，将目标 GitHub Release 标为正式版及最新版。使用命令行时，例如：

```sh
git tag v1.0.0
git push origin v1.0.0
gh release edit v1.0.0 --prerelease=false --latest
```

用户在高级设置点「检查更新」时，应用查询 GitHub 最新正式版，验证清单的 Ed25519 签名与 ZIP 的 SHA-256，拒绝旧版本，解包后验证 macOS 代码签名再替换应用包。发布签名的公钥随应用构建，分别提供发行包完整性和 macOS 代码签名证据。相比无签名的 ZIP，它允许从静态 GitHub Release 提供更新，无需另设更新服务。应用更新由用户发起。

首次配置可在 `vm-go` 运行 `go run ./cmd/sign-update keygen`。把公钥存为 Actions 变量 `AVM_UPDATE_KEY`，私钥存为 Actions Secret `AVM_UPDATE_PRIVATE_KEY`，另保管私钥。当前更新器只接受内嵌公钥对应的签名，私钥丢失后已安装版本不能直接信任换钥后的更新。[签名工具](../vm-go/cmd/sign-update/main.go) · [更新器与测试](../vm-go/internal/update)

## 更新后何时使用新版

正在运行的子电脑继续使用原进程，网关可单独重启。

| 组件 | 新版生效时机 |
| --- | --- |
| `avm-gateway` | 桌面进程发现程序文件换了就重启网关，期间等待新网关，无直连回退。 |
| `avm-network` | 下次打开设置。 |
| `avm-vm-go` 和 `avm` | 下次启动相应进程。 |
| 子电脑内的 AVM Agent | 继续使用已安装的二进制。 |

维护相邻版本间的接口兼容，包括网关的两个启动参数和继承的网卡、profile 配置与状态、`exec.sock` 及进程间信号。否则运行中的旧桌面进程可能无法与新网关或设置协作。[网关监督](../vm-go/gateway.go) · [程序替换的重启测试](../vm-go/gateway_test.go)

分流规则集在发版时从 SagerNet 更新，随网关打包，用户端不在线获取规则集。发版前的规则测试校验域名和地址样本仍能匹配。开发时可通过 [update-rules.sh](../scripts/update-rules.sh) 更新规则文件。

## Developer ID、公证与许可证

当前 GitHub 发布流程使用 ad hoc 应用签名，和用于应用更新的 Ed25519 签名各自独立。首次打开的系统放行方式、更新后的麦克风、录屏与辅助功能授权，需要在干净 Mac 上验收。

仓库另有 [package-release.sh](../scripts/package-release.sh) 入口，要求 Developer ID Application 身份和 notarytool 钥匙串配置。它构建、签署、公证和验证 `dist/avm.dmg`。发行工作流当前未调用该入口。应用包包含 Agent 和第三方许可文件，不包含 Apple IPSW、子电脑磁盘或 Tart。[第三方依赖](third-party.md) · [项目许可证](../LICENSE)

## 崩溃诊断设计

优先用 macOS 本地崩溃报告，由用户查看后主动提交。拟提供一份只含应用和系统版本、崩溃进程、阶段和错误码的导出文件，避免上传原日志中的线路、订阅、DNS、命令、共享路径等数据。相比自动上传完整报告，用户可以在分享前确认实际内容。目前没有对应后台任务。
