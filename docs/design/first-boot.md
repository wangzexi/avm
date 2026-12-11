# 第一次启动 macOS 来宾

| 路线 | 验证结果与约束 |
| --- | --- |
| 预先配置本地模板 | macOS 15.6.1 模板复制后可以进入已配置的桌面。avm 为副本生成不同的机器标识和 MAC。模板继承源磁盘上的账户、文件和语言设置。模板来源需要可信，发行包应由用户提供 IPSW 或本地模板。 |
| 离线改写安装后的磁盘 | 探索方向。需要正确定位可写的数据卷并维护账户、设置向导与登录状态的一致性。当前工程没有经过系统版本验证的写入流程。 |
| 自动操作 Setup Assistant | 可以在开发验收中使用虚拟机窗口验证单个系统版本。产品化会依赖向导的页面状态、焦点、语言以及随版本变化的控件。当前工程没有内置这条路线。 |
| Apple 首次启动配置 | 选用受支持的宿主及来宾版本。这个接口在恢复后的第一次启动配置账户、自动登录和远程登录。Swift 构建已通过，本机宿主是 macOS 26.6，尚待在 macOS 27 宿主和来宾上验证。 |

Apple 配置接口适用于账户阶段。当前实现将只读 Guest Agent 安装器挂载到来宾，执行安装脚本仍需进入来宾。具体流程和已经验证过的模板入口见 [首次启动](first-launch.md) 和 [Guest exec](guest-exec.md)。 [Apple 首次启动配置 API](https://developer.apple.com/documentation/virtualization/vzmacguestprovisioningoptions)

## 语言、地区和时区

macOS 27 SDK 的公开首次启动配置字段覆盖账户和登录选项。语言、地区、时区目前只能由用户在来宾的设置向导或系统设置中配置，已有本地模板可以保留预设值。T11 要求的新建时选择常用选项、第一次启动即生效，以及切换出口后询问是否同步时区，仍未实现。来宾用户偏好或系统时区的登录后更新无法作为首次启动验收。 [Apple 首次启动配置 API](https://developer.apple.com/documentation/virtualization/vzmacguestprovisioningoptions)
