# 发布新版本

推一个版本标签就行：

```sh
git tag v1.0.0
git push origin v1.0.0
```

GitHub Actions 会跑检查、构建、签名，发布包含 `avm.app` 的 `avm.zip`，然后建一个预发布版。确认能用以后把它标成最新版：

```sh
gh release edit v1.0.0 --prerelease=false --latest
```

之后用户在设置里点「检查更新」就装上它。应用不会自己更新。

## 分流规则集

发版时流水线会先从 SagerNet 的 sing-geosite / sing-geoip 拉最新的规则集，再跑检查，规则集随应用打包，用户端不联网下载。上游改坏了（例如 `claude.ai` 不再匹配 Claude），`scripts/check.sh` 里的规则测试会失败，发版随之停下。本地想手动更新，运行 `scripts/update-rules.sh`。

## 只需配一次

更新包用你自己的密钥签名，应用只接受这把密钥签过的版本。

```sh
cd vm-go && go run ./cmd/sign-update keygen
```

在仓库的 Settings → Secrets and variables → Actions 里：

- Variables 新建 `AVM_UPDATE_KEY`（公钥）
- Secrets 新建 `AVM_UPDATE_PRIVATE_KEY`（私钥）

私钥丢了就没法再给已安装的用户推更新，另存一份。

## 更新时发生什么

应用包整个替换，正在运行的子电脑不受影响：

| 部分 | 什么时候用上新版 |
|---|---|
| 网关（`avm-gateway`） | 立刻。虚拟机进程发现程序换了就重启它，断网约一秒，期间不会改走直连 |
| 设置窗口（`avm-network`） | 下次打开 |
| 虚拟机进程（`avm-vm-go`）和启动器 | 下次打开子电脑 |

所以改这三者之间的接口时要兼容上一版：旧的虚拟机进程会配着新的网关和设置窗口运行。接口只有这些：网关的两个启动参数和从标准输入拿到的虚拟网卡、配置目录里的文件、`exec.sock`、给父进程的 `SIGHUP` / `SIGTERM`。

## 还没做的

应用目前是临时签名，没有苹果开发者证书。后果：用户第一次打开要在系统设置里放行；每次更新后，屏幕录制、辅助功能、麦克风这些授权要重新给。有了 Developer ID 证书后用 `scripts/package-release.sh` 里的签名和公证步骤接进流水线即可解决。
