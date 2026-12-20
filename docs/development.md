# 开发约定

网络核心、启动器和虚拟机管理使用 Go；桌面与设置窗口通过 Objective-C 对接 AppKit、Virtualization 和 WebKit。子电脑内的 AVM Agent 使用 Swift Package。Go 格式、静态检查和测试由 `scripts/check.sh` 运行，测试与人工验收要求见[测试](testing.md)。

界面和文档统一称虚拟机为「子电脑」，线路名称见[术语表](glossary.md)。开发中的设计决定写进 `docs/design/`，包括考虑过的方案和取舍。

AVM 不复制或改写 Tart、UTM 的源码；行为可以参考 Apple 的公开文档。Tart 如用于独立验证，以外部程序运行，且使用独立的 `TART_HOME`。新增依赖需要登记在[第三方依赖](third-party.md)；项目按 GPL-3.0 发布，依赖许可证需与发行方式相容。

构建缓存默认位于 `~/.avm-dev/build-sandbox`。`AVM_BUILD_STATE` 可指向仓库或开发数据目录中的其他路径，构建脚本会检查这个边界。IPSW 和虚拟磁盘可能占用大量空间，创建或下载前应确认容量和至少 20 GB 的余量。
