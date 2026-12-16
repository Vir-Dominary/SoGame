# TAP 适配器安装与认领自愈方案（收尾版）

- **日期**：2026-12-08 初稿（feature/wireguard 分支，基于旧代码）→ 2026-12-14 重写为 main 基线 → 2026-12-16 收尾归档
- **状态**：**已实施完毕**——F-1~F-5 全部合入 main（`a96e8a6 merge: integrate fix/tap-resilience into main`，5 个修复提交）
- **背景触发**：真实用户反馈"网络适配器安装失败：新建 tap-windows 适配器不唯一"，客服只能指导手动删卡+手动改名；全量读码后发现该报错背后是永久死循环，且伴随多个高危缺陷。

---

## 1. 方案演进史（为什么有两版）

| 版本 | 基线 | 结论 |
|---|---|---|
| 初稿（2026-12-08，feature/wireguard 分支） | wireguard 分支的 tap 模块 | 分析出 D-1~D-6 缺陷并设计 R-1~R-5 |
| 重写（2026-12-14） | 发现**main 才是最新 TAP 代码**（wireguard 分支的 tap 模块停留在 2026-06-22 分叉点，main 此后独立完成 20+ 个 TAP 专项提交：SetupAPI 进程内安装、半成品 defer 清理、改名重试+遍历候选、IsFilterInterface 系统过滤标志等） | 初稿的 D-1/D-3/D-4 已被 main 独立解决；重写为针对 main 的 B-1~B-7 风险 + F-1~F-5 修复 |
| **收尾（本文）** | main @a96e8a6 | F-1~F-5 实施完毕归档 |

> **教训**：wireguard 发布分支（2.2）的 tap 模块仍是 6 月旧版——线上用户带着死循环缺陷。`feature/wireguard ↔ main` 大合并是消除分裂的关键路径（待办，见 §5）。

## 2. 风险 → 修复映射（全部已实施）

| 风险 | 内容 | 修复 | 提交 |
|---|---|---|---|
| B-1（高危·破坏性） | `UpgradeTapDriver` 移除**全系统** tap0901 设备——用户点"升级驱动"即拔掉 OpenVPN/加速器的网卡，断联且无法自愈 | **F-1**：`RemoveOwnedAdapter` 按记忆 GUID（设备注册表 `NetCfgInstanceId` 归一化比对）只删自有设备；步骤 3 失败的中间态注明可自愈 | `853fa57` |
| B-2（高） | 认领盲选可能抢其他软件**在用**的 TAP 卡（改名+接管 IP+重启），对方软件故障且卸载时连带删卡交叉污染 | **F-2**：认领前归属甄别（`ownership.go`）——持有非 link-local 且非 `10.10.10.0/24` 的 IPv4 即跳过（从严原则，不做 IP 段启发）；仅裸卡/APIPA/游戏段旧卡可认领 | `f546e1b` |
| B-3（中） | 安装失败盲目 `/force` 重试 + 裸输出上屏，无分类无指引 | **F-3**：三哨兵（`errors.go`）——`ErrDriverFilesMissing`（目录缺失/退出码 2，语言无关）/`ErrDriverSignatureRejected`（0xE000022F/0x800B010x + 双语特征）/`ErrDriverInstallBlocked`（兜底，多指杀软），错误文本即"原因+解决方法"人话句；文件缺失/签名拒绝不再盲目重试 | `720d586` |
| B-4（中） | pnputil/netsh 无超时——杀软挂住时连接流程永久阻塞 | **F-4**：`EnsureSoGameAdapter` 内部 90s 预算贯通（签名零改动）；`ConfigureTapInterface`/`SetInterfaceMetric` 30s；超时错误带安全软件指引 | `2b31765` |
| B-7（红线） | pnputil/netsh 裸名经 PATH 解析（管理员进程提权劫持面） | **F-4**：全部 System32 绝对路径（`syspath` 积木） | `2b31765` |
| **用户场景**（死循环） | 差分见 ghost+真新建多候选 → 报"新建不唯一"终止且不清理 → 每次重连重复 → **永久失败，只能手动删卡+手动改名** | **F-5**：`FindNewWindowsAdapter` 多候选为正常状态返回全部；`ClaimNewAdapter` 按稳定性排序（Oper/Admin 均 up 优先）→ 归属甄别 → 逐块改名（`renameWithRetry` 吸收 PnP 未就绪）+ 验证生效，成功即锁定；全败才报错并列原因。**用户手动操作彻底消失** | `f69e7f9` |
| B-6（低） | 改名验证超时的回滚失败静默 `_ =` 丢弃 | 记录中间名状态与"下次连接重新收敛"日志 | `2b31765`/`f69e7f9` |
| B-5（低） | 差分多候选报错（=用户场景的代码形态） | 由 F-5 认领路径根治 | `f69e7f9` |

## 3. 测试与验证记录

- **单测**：15 个新用例全绿——归属四形态矩阵（裸/仅APIPA/游戏段/他网段/混合/查询失败从严）、失败七形态分类（真实子进程构造退出码）、认领五场景（稳定优先/次稳回退/在用跳过/全败列因/miniport 过滤）、GUID 归一化；
- **回归**：main 全量 `go test -race` 4 包全绿、vet 干净；
- **真机冒烟**（2026-12-14，本机为多 TAP 共存环境：Array SSL VPN 与 SoGame 同驱动并存）：`taptest resolve`（GUID 命中）+ `ensure --yes`（解析→重启→`TapAlreadyInstalled`）全链路通过。

## 4. 已知未修项（如实记录，非遗忘）

| 项 | 理由 |
|---|---|
| 驱动存储预检（原 D-6：以"有无 TAP 实例"判断"驱动是否已装"的语义错位） | pnputil 幂等，重跑代价 < 引入输出解析/注册表查询的本地化风险；实测未构成故障源 |
| 进程内 SetupAPI 不可被 ctx 中断 | Go 无法中断自己正在执行的系统调用；挂死面已由前置 pnputil 预检收窄，残余风险由 F-5 差分甄别兜底（ghost 可自愈） |
| 落选 ghost 候选不自动删除 | 无法从外部判定 TAP 归属，删除可能弄坏其他软件——由诊断项 A6/A7 文案引导用户自行处理（见 §5） |

## 5. 后续事项（依赖与待办）

1. **`feature/wireguard ↔ main` 大合并**（关键路径）：2.3 发布版由此获得全部 TAP 修复。预演 39 处冲突（诊断机制/审计修复 vs tap 演进），合并原则：安全修复（System32/审计/诊断积木）以 wireguard 为基线，tap 模块以 main 为基线；**本文档的 wireguard 旧版（`f0fd34e`，"待审查"状态）与本文冲突时取本文**；
2. **诊断检测项 A6~A8**（多 TAP 归属/半成品实例/认领错位 + A1 文案升级）：设计见 `DIAGNOSTICS_DESIGN.md` §4.1 扩展预告（该文档在 wireguard 分支），数据源（`IPv4InfoByLuid`/`IsFilterInterface`）已随本次进入 main，**待大合并后实施**；
3. 实施期间的遗留：`syspath`/`ipaddr.go` 积木已同时存在于两分支（内容一致，大合并时零冲突）。
