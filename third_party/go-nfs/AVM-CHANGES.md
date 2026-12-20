# 本目录相对上游的改动

上游：github.com/willscott/go-nfs v0.1.0（Apache-2.0，许可证见 LICENSE）。

- `nfs4_attrs.go`：创建文件时，macOS 的 NFSv4 客户端会带 archive、hidden、system、owner、owner_group。读出并忽略，不再返回 NFS4ERR_ATTRNOTSUPP。
- `nfs4_state.go`、`nfs4_onopen.go`、`nfs4_onwrite.go`：OPEN 为写入打开文件（创建，或打开已有文件）时保留这个描述符，存在 OPEN 状态里；CLOSE、租约过期或客户端被丢弃时关闭。WRITE 带着该状态的 stateid 时，用它的 `WriteAt` 写，不再按路径重新打开。已有只读文件的写入打开在 OPEN 时就按文件权限被拒绝。描述符所在的文件对象需要实现 `io.WriterAt`，否则退回按路径打开。
- `nfs4_attrs.go`、`nfs4.go`、`nfs4_onwrite.go`：少做重复的文件信息查询。GETATTR 和 READDIR 的 change 属性直接用手头的 stat 计算；一个 COMPOUND 里同一个目录句柄只检查一次是不是目录；用保留描述符写入时不再先按路径 stat。
- 新增 `nfs4_avm_test.go`，覆盖上面两点。
- 删去 `example/`，只保留 AVM 用到的部分；上游的测试文件保留。
