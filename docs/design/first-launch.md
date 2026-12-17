# 子电脑运行与安装

## 进程和数据目录

直接用 Apple Virtualization.framework。Go 通过 Code-Hex/vz 创建并持有 VM，Objective-C 桥接 AppKit 与 `VZVirtualMachineView`。启动器 `avm` 用 MyGo，只在需要报告问题时显示自己的窗口。设置进程 `avm-network` 和桌面进程 `avm-vm-go` 由同一 Go 包构建，各自运行窗口事件循环。设置嵌入 WebKit，以 profile 内的配置、状态、命令套接字和信号与桌面进程配合。网关 `avm-gateway` 单独受监督，Swift Package 只构建子电脑内的 AVM Agent。

曾考虑用 Tart 管理磁盘和生命周期，或用 Swift 管理界面和 VM。直接调用框架让 AVM 自己决定网卡与进程生命周期，也省去分发 Tart 和跨 VM 后端的抽象。AppKit 桥接保留原生桌面视图，Go 进程之间共用网络、设置和 CLI 逻辑。

发行版启动器使用 `~/.avm`，开发版默认使用 `~/.avm-dev`，可传绝对路径 `-root` 选择专用目录。启动器要求目录归当前用户所有且其他用户无访问权限。调试使用独立 profile 和磁盘副本。子电脑状态存放在 `Guest.vm`，其中包括 `settings.json`、`disk.img` 和辅助存储 `aux`。安装、克隆和运行共用 `guest.lock`。隔离网卡见[网关设计](go-gateway.md)，窗口、文件共享与剪贴板见[日常控制](user-controls.md)，命令和手动安装 Agent 见[命令通道](host-exec.md)。

实现入口为 [启动器](../../vm-go/cmd/avm/main.go)、[子电脑进程](../../vm-go/main.go)、[窗口桥接](../../vm-go/desktop_darwin_arm64.m)和[构建脚本](../../scripts/build-go-vm.sh)。

## 安装和首次登录

创建页从 Apple 取得当前 Mac 支持的恢复镜像，下载到主电脑的「下载」目录，支持继续下载已有的分片并显示进度。也可由开发版底层 CLI 安装本地 IPSW。安装器在 profile 的临时目录中恢复稀疏磁盘，安装阶段不接网卡。恢复成功并写入首启标记后才发布为 `Guest.vm`。取消或恢复失败不会发布安装中的目录。恢复由 Apple 安装器负责，AVM 显示安装进度。发行包内不提供 IPSW。

用户名沿用主电脑用户名。用户输入至少四位的密码，换行无效，创建失败后重试须重新输入。密码经标准输入传给安装进程，暂存在权限为 0600 的 `setup-pending`。安装进程退出并释放磁盘后，首次启动挂载这张磁盘的数据卷，放入 Agent、一次性 LaunchDaemon 和向导完成标记。LaunchDaemon 借用数据卷上一个已有的 root 所有文件来满足加载条件，并还原原内容。其权限为 0600，首启脚本完成后移除。准备完成后主电脑仅在 `account.json` 记录用户名，并清除 `setup-pending`。子电脑内自动登录使用 macOS 的系统凭据文件。

首启脚本创建管理员账号、打开自动登录、降低空闲睡眠与锁屏的干扰，并启用远程登录、屏幕共享、用户 Agent。首次登录并等 Agent 可用后，程序等待约 20 秒再请求正常关机。关机超时会记录原因，子电脑继续运行。关机成功后，启动器根据退出码 75 重新拉起桌面进程，让旧进程先释放磁盘。新进程在开机前持锁挂载数据卷，尝试写入共享目录及屏幕共享权限。拿不到权限库或写入失败时按 macOS 的授权流程处理。权限体验和诊断分别见[日常控制](user-controls.md#应用权限)和[远程访问](remote-access.md#屏幕共享授权)。

首启脚本把 `ComputerName`、`HostName` 和 `LocalHostName` 都设为 `AVM`，对应的 Bonjour 名为 `AVM.local`。脚本逐项读回校验，将结果写入子电脑的 `/var/log/avm-firstboot.log`。遇到 macOS 添加 `-2` 等后缀或命令失败时，日志会标明失败的项，首启继续。macOS 的默认名称较长，包含的机型或系统生成的标识对用户没有意义。名称随一次性首启脚本设定，因为每次开机强制设定会覆盖用户后来改的名称。

备选有自动操作 Setup Assistant、使用支持特定系统版本的 Apple 账号预配置接口，以及让用户完成向导。自动操作依赖语言、焦点和每版向导布局。Apple 接口原是候选，当前安装代码采用离线准备加一次性首启脚本。代价是依赖磁盘布局与权限库格式，跨 macOS 版本需要实机检验。语言、地区和时区由用户在子电脑设置中修改，线路切换本身不会改这些设置。

实现见 [下载安装](../../vm-go/setup.go)、[恢复镜像](../../vm-go/install.go)、[账号](../../vm-go/account.go)、[首启准备](../../vm-go/provision.go)、[首启脚本](../../vm-go/guest_firstboot.sh)和[权限写入](../../vm-go/grants.go)。自动测试覆盖空间预算、断点续传、只修改目标磁盘所列设备和首启文件写入。完整首启见[人工验收](../testing.md)。

## 模板克隆

开发版保留为已配置的本地模板克隆的 CLI。用 [prepare-template.sh](../../scripts/prepare-template.sh) 准备好模板，再关机并在目标 profile 使用 `avm-vm-go -clone-from <模板profile>`。只导入可信模板，目标 profile 与模板要在同一 APFS 卷。克隆复制磁盘和辅助存储并分配新的机器标识和 MAC，继续使用模板内的账号和数据。已按模板脚本准备好的子电脑会在首次登录后运行个性化脚本，成功后清除标记，失败则留待下次启动。相比每次恢复 IPSW，APFS 写时复制能复用已配置系统并节约空间，代价是继承源盘的数据和账号状态。实现见 [克隆](../../vm-go/clone.go)和[个性化](../../vm-go/personalize.go)。

## 资源与硬盘

新建推荐值是 4 核和 8 GiB，主电脑资源不足时下调，恢复镜像要求的最低值更高时取其最低值。固定推荐值比按主电脑规格分档更可预期。硬盘默认 50 GiB，安装空间按预估占盘量计算，已有 IPSW 预留 30 GB，需下载再加 20 GB。按稀疏磁盘的标称容量预留会把尚未分配的空间也算进去。

高级设置将硬盘目标写入 `Guest.vm/settings.json` 的 `diskTargetGiB`。启动持锁后检查目标，每次至少增加 8 GiB，上限 1024 GiB。采用同卷 APFS 写时复制和原子替换。原地扩容可能在更新 GPT 或 APFS 中途失败时留下部分修改，完整复制则要更多空间和时间。扩容预留 Recovery 数据长度加 20 GiB，新增磁盘空间保持稀疏。程序校验主备 GPT 和分区顺序，搬移 Recovery 后更新 GPT 与保护性 MBR。只操作本次 `hdiutil attach -plist` 找到的唯一整盘和明确列出的第二分区，APFS 扩容、卸载均成功才替换。失败保留原盘和目标，记录提示，下次启动可重试。

实现见 [资源设置](../../vm-go/preferences.go)、[扩容入口](../../vm-go/disk_grow.go)和[扩容与测试](../../vm-go/internal/diskgrow)。

## 关机与删除

关闭桌面窗口会确认并请求正常关机。先用 Virtualization.framework 的电源请求，失败再经 Agent 请求系统关机。命令行 `avm stop` 请求关机并等磁盘锁释放。选择删除时先写请求标记，正常退出后移除 `Guest.vm`，保留网络与共享设置。关机失败会撤销该请求。命令行删除需先关机并明确传入 `avm advanced delete --yes`。这避免从另一进程移除仍在写入的磁盘。实现见 [关机](../../vm-go/shutdown.go)、[退出处理](../../vm-go/main.go)和[删除](../../vm-go/settings_window.go)。

## 开发输入

`AVM_DEV_INPUT=1` 在私有 profile 下开启权限为 0600 的 `input.sock`。支持 `key`、`click`、`shot`、`toolbar` 和查询 VNC 端口的 `vnc`，直接操作子电脑视图，便于测试系统向导与窗口。开发代码还有显式环境变量触发的 Apple 私有 VNC 接口，按实现说明会监听所有接口。这是测试用的主电脑入站服务，详见[出口总表](egress-policy.md)。实现见 [开发输入](../../vm-go/devinput.go)和[窗口桥接](../../vm-go/desktop_darwin_arm64.m)。
