# Go 虚拟机开发版

Go 进程通过 Code-Hex/vz 调用 Virtualization.framework，持有 VM 实例并运行原生窗口的 AppKit 事件循环。MyGo 主窗口与 VM 窗口运行在各自的进程及 AppKit 事件循环中。开发和发行入口均使用 Go。Swift Package 只构建来宾 Agent。

Go 读取现有的 settings.json、disk.img 和 aux，并使用同一个 guest.lock 协议。开发验收使用单独的私有目录和 APFS 磁盘副本。虚拟网卡只接 Unix 数据报 socketpair。avm-gateway 继承另一端，负责代理策略。没有配置代理或网关进程停止时，虚拟网卡仍无直连路径。

exec 使用[带帧的流式 Guest Agent 协议](../../app/Sources/avm-agent/Session.swift)，通过私有 profile 内的 exec.sock 接入。已安装旧版 Agent 的来宾需要重新安装 Agent。Agent 只负责执行宿主发来的命令;共享文件夹、剪贴板和 `avm` 命令都由宿主经这个通道完成。来宾创建后 Agent 不再随应用更新,新功能要做在宿主侧。

开发版支持从本地 IPSW 新建。安装持有同一 profile 锁，先在私有临时目录恢复磁盘。Apple 安装器成功后发布为 Guest.vm。安装时来宾配置没有网卡，首次启动使用现有隔离网卡。若要安装来宾代理，可在首次启动时使用 `-bootstrap-agent`，在来宾里运行只读共享卷内的安装命令。
