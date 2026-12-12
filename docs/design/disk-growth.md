# 子电脑硬盘扩容

高级设置把目标 GiB 写入 `Guest.vm/settings.json` 的 `diskTargetGiB`。启动进程持有现有来宾锁，在创建虚拟机前比较目标与镜像字节数。每次至少增加 8 GiB，上限 1024 GiB。失败后保留目标，使用原盘开机并记录原因，下次开机重试。

采用 APFS 写时复制和同卷原子替换。原地调整会在 GPT 更新或 APFS 扩容失败时留下部分修改，完整复制则需要更多空间和时间。卷不支持 clonefile 时扩容失败。扩容前至少预留 Recovery 数据长度再加 20 GiB，镜像新增部分保持稀疏。

Go 校验两份 GPT 及分区顺序，预留 Recovery 长度加 4096 扇区的扩容量，将 Recovery 按 2048 扇区对齐搬到新末尾，然后更新主备 GPT 和保护性 MBR。只使用本次 `hdiutil attach -plist` 返回的唯一整盘及其明确列出的第二分区。APFS 扩容和卸载都成功后才替换磁盘。

[Apple Silicon 分区类型参考](https://github.com/AsahiLinux/docs/blob/main/docs/platform/stock-partition-layout.md)
