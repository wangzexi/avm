# 子电脑远程访问

## macOS 的远程登录与屏幕共享

从 IPSW 新建的子电脑在首启脚本里启用 macOS 的「远程登录」和「屏幕共享」。其他设备可访问获准的 Tailscale 节点地址，沿用 macOS 的账号认证和会话权限。备选是 AVM 提供 VNC、SSH 服务或在主电脑监听再转发。复用系统服务省去独立的远程服务和主电脑的 SSH、屏幕共享转发监听，也兼容已有客户端。[首启脚本](../../vm-go/guest_firstboot.sh) · [Tailscale 接入](tailnet-integration.md)

## 屏幕共享授权

屏幕共享的连接和账号认证可以成功，macOS 隐私控制（TCC）仍会分别检查系统组件的录屏和模拟输入权限。缺少 `kTCCServiceScreenCapture` 时远程画面会黑屏，缺少 `kTCCServicePostEvent` 时远程键鼠无法操作。AVM 以 [`screenSharingGrants` 清单](../../vm-go/grants.go)为准，给 `com.apple.screensharing.agent` 和 `com.apple.screensharing.daemon` 各写这两项，并按同一清单自检。

首启脚本启用屏幕共享服务。为在无需用户操作的首次配置中写入系统授权，AVM 等首次登录生成权限库，再通过 `grant-pending` 触发一次自动重启。启动进程持有磁盘锁，在开机前挂载数据卷并写入系统 TCC.db，同时单独处理共享目录权限。子电脑运行时，系统 TCC.db 受 macOS 保护，AVM 使用的命令通道以普通登录用户运行。服务的启用命令没有为这两项权限提供受支持的自动授权接口，因此 AVM 在关机时写盘，等 macOS 启动后加载记录。[首启与磁盘锁](first-launch.md) · [macOS TCC 数据库保护](https://www.microsoft.com/en-us/security/blog/2022/01/10/new-macos-vulnerability-powerdir-could-lead-to-unauthorized-user-data-access/)

### 自检与修复

每轮 AVM 启动中，子电脑登录后，主电脑经既有的 AVM Agent 命令通道读取 macOS 版本，并以只读方式查询子电脑的 `/Library/Application Support/com.apple.TCC/TCC.db`。首次配置需要自动重启时，在接续启动后自检。四条记录都要有对应的服务、bundle ID、客户端类型和对象标识，且 `auth_value = 2`。发现缺失或未允许的记录时，主电脑日志会提示「屏幕共享缺少授权，经远程连上会黑屏或无法操作键鼠」，并列出具体记录。通常打开应用时查看 profile 下的 `launcher.log`，用 `avm start` 启动时查看终端输出。

macOS 可能限制 Agent 读取系统 TCC.db，数据库结构也可能随升级而变化。为让读取受限时仍有依据，AVM 在开机前持锁只读挂载子电脑数据卷，用同一判据核对记录后卸载。在线自检无法完成时，日志会记录能读到的 macOS 版本、在线读取错误和开机前的核对结果。开机前的结果仅反映当时磁盘上的记录，系统在本次开机中执行的迁移需要在线核对才能确认。即使记录齐全，升级后系统组件的标识、授权取值或生效规则也可能改变。真正的画面和输入需要用屏幕共享客户端验收。此方案基于 macOS 26.6 的实机行为。

需要重写授权时，先正常关闭子电脑，再在主电脑运行 `avm advanced repair-screen-sharing`，然后重新打开。命令复用 `grant-pending` 登记请求。下次启动在持有磁盘锁时离线重写屏幕共享的四条记录，并按同一判据读回核对，成功或失败都写入主电脑日志。一次修复只尝试在一次启动中执行。首次配置已有待授权请求时会沿用该请求。

待人工验收：在子电脑完成登录后，从主电脑日志确认 macOS 版本和 TCC 记录检查结果。在待修复的子电脑上登记修复并重新打开，核对离线写入结果，再从一台获准的 Tailscale 设备确认画面及键鼠操作。升级 macOS 后重新打开子电脑，重复检查。

### 备选方案

- **MDM 隐私偏好策略描述文件（PPPC）。** 需要设备加入管理服务并经用户批准。Apple 对不同权限的策略选项有不同限制，录屏的描述文件也无法通用地静默放行。AVM 面向个人本地使用，未引入设备管理服务。[Apple 平台部署指南](https://support.apple.com/en-asia/guide/deployment/dep38df53c2a/web)
- **由虚拟键鼠操作系统授权界面。** 需要子电脑进入正确的会话，并依赖各 macOS 版本的系统设置布局、语言和焦点。命令启用服务时也可能没有可响应的弹窗。
- **由用户在子电脑里操作。** 用户可以在本机窗口里打开系统设置并尝试关闭再开启屏幕共享，适合离线写入失败后排查。首次配置采用离线写入，是为了让远程访问在用户尚未连上子电脑时就能使用。

## 从主电脑连接 SSH

`avm ssh` 使用主电脑的系统 SSH，通过 ProxyCommand 和现有命令通道在子电脑内执行 `nc 127.0.0.1 22`。备选是要求主电脑也加入 tailnet，或开一个主电脑端口中继，例如早期开发的 2222 端口方案。现有实现复用本地通道，既不用新增监听也不依赖 tailnet 登录。建立连接时沿用 `hostControl` 开关，ProxyCommand 需要子电脑 Agent 已可用。关闭开关限制新连接，已建立的会话随命令通道结束。

每个 profile 生成自己的 ed25519 客户端密钥。公钥通过命令通道追加到子电脑账号，私钥留在主电脑。通道指向本机的子电脑，重装系统会更换 SSH 主机密钥，因此内置配置关闭主机指纹校验。`avm ssh-config` 准备好公钥后输出配置段，用户可自行加到 SSH 配置。[SSH 实现](../../vm-go/cmd/avm/ssh.go) · [SSH 参数、授权与开关测试](../../vm-go/cmd/avm/ssh_test.go)

## 账号

远程登录使用安装时选定的密码。AVM 的账号记录只保留用户名，临时密码的处理和子电脑内的自动登录见[首次登录](first-launch.md#安装和首次登录)。不使用统一密码，避免不同子电脑共享用于远程登录的口令。AVM 未提供主电脑侧密码查看或重置。曾尝试由主电脑指挥子电脑的账号管理工具重置受 SecureToken 保护的账号，旧密码仍是必要条件。离线改写系统账号格式可能损坏登录，因此沿用 macOS 自身的账号管理。
