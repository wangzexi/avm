# AVM 工程规则(给在本仓库工作的 AI agent)

产品说明见 `docs/product.md`。设计决定写进 `docs/design/`,说明备选项和理由。如实报告结果,失败就写失败。

## 红线(违反任何一条都要立刻停止)

1. **不得修改宿主机网络配置**:路由、pf、网卡、DNS 设置、Tailscale、系统代理、任何网络服务。开发机可能只能远程访问,弄断就无法恢复。所有网络测试只用回环地址、socketpair 或本工程创建的虚拟设备。
2. 不使用 sudo,不修改 SIP、系统设置或其他用户的文件。需要 root 的验证步骤,交给用户手动执行。
3. 只修改本仓库和开发数据目录 `~/Library/Application Support/avm-dev/`。**不得读取或修改 `~/.tart`**(用户自己的 VM);需要 Tart 时设置 `TART_HOME=~/Library/Application Support/avm-dev/Tart`。
4. 不结束不是自己启动的进程。
5. 仓库里不得出现真实的代理节点、订阅链接、账号密码或密钥。测试一律使用本地假服务。
6. 大文件(IPSW、虚拟磁盘)只放在开发数据目录。下载或创建前检查剩余磁盘;若剩余空间不足(需要的空间 + 20GB),停止并报告。

## 工程约束

- 核心不变式(fail-closed):**VM 的流量只能经由已配置的出站离开。** 不允许存在任何直连、降级或自动回退的代码路径。(三个由用户明确要求的例外:线路页显式选择的「宿主直连」、「局域网」规则,以及来宾访问 `host` 到宿主回环的中继,见 `docs/design/go-gateway.md` 和 `docs/design/network-plan.md`。)每引入一条新的出站相关路径,就要有对应的测试证明失败时是阻断而不是直连。
- 语言:网络核心、VM 与界面都用 Go(`gofmt`、`go vet` 通过);来宾 Agent 用 Swift(Swift Package)。
- 不复制或改写 Tart、UTM 的源码(许可证问题);只参考行为和 Apple 的公开文档。新增依赖要在 `docs/third-party.md` 登记名称、版本和许可证;项目整体按 GPL-3.0 开源,sing-box 可以链接进 Go 网关;其他 GPL/LGPL 依赖仍需先登记再使用,Tart 必须保持为独立外部程序。
- 每个任务带测试。注释风格保持克制:只写"为什么",不复述代码。
- 提交前运行 `scripts/check.sh`。
- 需要人工观察画面或手动授权的验收项单独列为"待人工验收"(清单见 `docs/testing.md`),不要假装已通过。
