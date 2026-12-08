# TAP 适配器安装与认领自愈方案

- **日期**：2026-12-08
- **状态**：方案待审查（审查通过后按 §6 修复顺序执行）
- **背景触发**：用户实测报告两个真实场景——**TAP 网卡安装失败如何解决**、**安装重复（多块 TAP）如何解决**；全量读码（`internal/platform/tap.go` 编排 + `internal/tap/` 定位/差分/改名/设备层）发现两者背后共 6 处缺陷。
- **关联**：`docs/DIAGNOSTICS_DESIGN.md`（诊断 A 组扩展项 A6-A8 引用本文）、`AGENTS.md` §8.5 修复分级模型

---

## 1. 问题与根因矩阵

用户场景 → 代码缺陷的映射（行号为 2026-12-08 读码基线）：

| # | 位置 | 缺陷 | 对应场景 |
|---|---|---|---|
| D-1 | `internal/tap/create.go:59-61` | `FindNewWindowsAdapter` 差分发现**多块新实例直接报错返回，不清理不认领**。此后每次重连：记录 Missing → 再创建 → tapinstall 又建新实例 → 又不唯一 → **永久死循环**（重连永远失败） | 安装重复 + 安装失败 |
| D-2 | `internal/platform/tap.go:103 renameTapAdapterByNic` | **盲认领第一块 TAP**：用户装有 OpenVPN/加速器（同用 tap-windows 驱动）时可能抢走对方正在用的卡，弄坏其他软件且被其卸载时连带删除 SoGame 卡 | 安装重复 |
| D-3 | `internal/platform/tap.go:379-397` | tapinstall/pnputil 失败仅盲目重试一次，**无失败分类**（文件缺失/签名拒绝/杀软拦截的处置与文案完全不同）；首次失败留下的半成品实例无人清理 | 安装失败 |
| D-4 | `internal/tap/adapter.go:118`、`create.go:65` | 改名单次执行：PnP 枚举未稳定时 `HrRenameConnection` 报 `Incorrect function`——`tap.go:44-58` 的 6s 经验等待是赌概率，改名失败即整个流程失败 | 安装失败 + 重复 |
| D-5 | `EnsureSoGameAdapter` 编排整体 | **无超时预算**：pnputil/tapinstall 被杀软挂住时，经典模式 `classicBusy` 互斥（M-W1 引入）被无限占用，用户连"断开"以外的任何操作都做不了 | 安装失败 |
| D-6 | `internal/platform/tap.go:117-128` | `isTapDriverInstalled` 用"是否有 TAP 实例"判断"驱动是否已装"——语义错位：实例可全被卸载而驱动包仍在存储（白白重跑 pnputil）；实例存在但驱动损坏时不重装 | 安装失败 |

**场景因果链**（为什么用户会看到这两个现象）：

```text
安装失败：杀软拦 tapinstall / 驱动文件缺失 → 盲目重试再失败 → 半成品实例残留
              └→ 残留实例使下次差分"不唯一"（D-1）→ 死循环 → 表现为"安装失败且重试无用"
安装重复：上次安装中断/多软件共存产生多块 TAP → 盲认领（D-2）或差分报错（D-1）
              → 没有甄别机制 → 表现为"系统里多块 TAP，不知道哪块是 SoGame 的"
```

## 2. 设计原则

1. **幂等自愈**：任何时刻中断（断电/杀软拦截/用户强杀），下次连接都能收敛到"恰好一块可用的 SoGame-VPN"；
2. **不碰他软件**（对齐 §8.5 ⛔ 项）：永不删除/禁用/改配非 SoGame 的 TAP 实例——无法从外部判定某块 TAP 属于谁，宁可多建一块裸卡（无害：无 IP 无路由），不做有损清理；
3. **失败可诊断**：每类失败形态映射到一句人话解决方法（衔接诊断面板 FAIL 文案规范——"原因+解决方法"成对）；
4. **全部修复落在既有"重新连接"一键修复通道内部**（幂等、仅动 SoGame 自有资源），不新增修复动作白名单。

## 3. 修复项实施规范（R-1 ~ R-5）

### R-1 多实例甄别认领（解除死循环，对应 D-1）

**改动文件**：`internal/tap/create.go`、`internal/platform/tap.go`

- `FindNewWindowsAdapter(before, after)` 签名改为返回 `([]nic.Info, error)`（多候选是**正常状态**而非错误）；
- 新增 `ClaimNewAdapter(candidates []nic.Info, name string) (*nic.Info, error)`：
  - 排序优先级：`OperStatus==1 && AdminStatus==1` → `AdminStatus==1` → 其余；
  - 按序逐块尝试 `RenameAdapter(luid, name)`——**第一个改名成功者即锁定**（改名是互斥的：一块改名成功后，后续块的改名目标名已被占用，天然不会重复认领）；
  - 全部改名失败 → 返回 `ErrAdapterNotReady`（由调用方走 R-4 的等待重试路径，而非放弃）；
- `platform/tap.go createSoGameAdapter`：`FindNewWindowsAdapter` 返回 N≥1 即进入 `ClaimNewAdapter`；N==0 维持现错误；
- 死循环断点：认领成功后 `rememberCurrentSoGameAdapter()` 记忆 GUID——下次连接走 ① 路径直接命中，不再 tapinstall。

**不清理多余候选**（原则 2）：残留的裸 TAP 由检测项 A6 提示用户自行处理。

### R-2 认领前归属甄别（防抢卡，对应 D-2）

**改动文件**：`internal/tap/adapter.go`（`FindRenameCandidate`）、新增 `internal/tap/ownership.go`

- 包级注入点（可测性，对齐 `device.go:32` 先例）：`var ipv4InfoByLuid = nic.IPv4InfoByLuid`；
- `FindRenameCandidate(newName)` 候选循环内逐块甄别：

```text
候选 TAP 的 IPv4 状态                     → 判定
────────────────────────────────────────────────
无任何单播 IPv4                            → 裸卡，可认领（优先）
仅 169.254.* (APIPA)                       → 未配置/半成品，可认领
有 10.10.10.0/24 内地址                    → 改名丢失的旧 SoGame 卡，可认领（正是目标）
有其他网段 IPv4（如 10.8.0.x/任意）          → 正被其他软件占用，跳过【从严】
```

- **从严原则（上轮拍板问题的默认答案）**：有非 link-local 且非游戏网段的 IPv4 即跳过，不做 IP 段白名单启发——漏认领的代价只是多建一块裸卡，抢卡的代价是弄坏其他软件；
- 全部候选在用 → 认领失败，走创建新实例路径（现状已有）；
- `ClaimNewAdapter`（R-1）内部同规则甄别（差分新实例理论上都是裸卡，防御性应用）。

### R-3 安装失败分类（对应 D-3 + D-6）

**改动文件**：`internal/platform/tap.go`（`installTapDriver`/`createSoGameAdapter`）

哨兵错误类型（连接错误路径与诊断文案据此映射）：

| 哨兵 | 检测依据 | 用户文案（衔接 §8.4 句式） |
|---|---|---|
| `ErrDriverFilesMissing` | `FindDriverDir`/`FindTapinstall` 失败（安装文件不存在） | "安装文件缺失（可能被安全软件删除或解压不完整），导致无法安装虚拟网卡。解决方法：重新下载完整安装包，或将 SoGame 目录加入安全软件信任区后重试" |
| `ErrDriverSignatureRejected` | pnputil/tapinstall 输出含签名错误特征（`signature`/`0xE000022F` 等码表，实施时实测补全） | "系统拒绝了虚拟网卡驱动（驱动签名校验失败），导致无法安装。解决方法：在安全软件中将 SoGame 目录加白；仍失败请反馈开发者" |
| `ErrDriverInstallBlocked`（兜底） | 两次重试均失败且无上述特征 | "虚拟网卡安装被拦截（多为安全软件所致），导致无法联机。解决方法：暂时退出安全软件或将其加入信任区后点「重新诊断」" |

- 盲目 `/force` 重试保留（签名拒绝场景 `/force` 无意义，分类后跳过）；
- **D-6 驱动预检降级为可选**（实施时按代价定）：`isTapDriverInstalled` 语义修正的真实收益是省一次幂等 pnputil 调用，代价是引入输出解析/注册表查询的本地化风险——**本轮不 做**，留待实测发现 pnputil 慢再补（如实记录，不为对称而对称）。

### R-4 改名稳定重试（对应 D-4）

**改动文件**：`internal/tap/adapter.go`、`internal/tap/create.go`

- `RenameCandidate` 与 `RenameAdapter` 失败时统一重试：2s 间隔 × 3 次（总预算 ≤8s，覆盖 PnP 枚举完成窗口；"Incorrect function" 是最常见形态，对所有失败统一重试无需特征匹配）；
- 重试成功 → 正常返回；3 次均败 → 返回原错误（R-1 的 `ErrAdapterNotReady` 路径承接差分新实例场景）。

### R-5 安装流程超时预算（对应 D-5）

**改动文件**：`internal/platform/tap.go`、`internal/tap` 相关函数签名

- `EnsureSoGameAdapter(ctx)` 增 ctx 参数（90s 预算），调用方 `webui/app.go Connect` 传入（Connect 自身已被 `classicBusy` 互斥保护，ctx 与互斥配合）；
- 贯通点：`installTapDriver`/`createSoGameAdapter` 的 pnputil/tapinstall 改 `exec.CommandContext`；`ConfigureTapInterface`/`RestartTapInterface` 的 netsh 同理（链路上每个子进程都可被杀软挂住）；
- 超时返回 `ErrAdapterSetupTimeout` → 文案"虚拟网卡准备超时（安全软件可能在扫描），请稍后重试或将 SoGame 加入信任区"；
- `nic` 包的 API 调用（SetDeviceStatus/Wait）已有各自 10s Wait 超时，不重复包裹。

## 4. 诊断检测项扩展（A6 ~ A8，diagnose A 组）

全部落 `internal/diagnose/checks_local.go checkAdapterClassic`，数据源均 P1 已有积木；文案遵守 §8.4 句式（advisory WARN 必带消解语）：

| # | 检查 | 数据源 | 判定 |
|---|---|---|---|
| A6 | 多 TAP 归属甄别 | `nic.List` + `IPv4InfoByLuid` 逐块 + `KnownAdapter` GUID 排除自己 | 他软件在用卡（有非游戏段 IP）→ PASS 附注"检测到其他软件的 TAP 网卡（属于 OpenVPN/加速器类），不影响联机，无需处理"；裸置/半成品卡 → WARN"存在未使用的 TAP 网卡（可能为残留），不影响联机；如需清理，请在设备管理器中卸载对应软件后再试" |
| A7 | 半成品实例 | `AdminStatus==1 && OperStatus!=1` 的 TAP | WARN"存在异常状态的 TAP 网卡实例（可能为安装中断残留），不影响本次联机；在设备管理器中卸载该设备后重新连接即可重建" |
| A8 | 认领错位 | `LoadKnownAdapter` GUID × 现名卡的 `NetCfgIDFromLuid` 交叉验证 | 不一致 → WARN"虚拟网卡身份与上次记录不符（可能被其他软件改动），不影响联机；重新连接即可刷新记录" + FixAction=reconnect（白名单既有动作） |

**A1 文案同步升级**（依赖 R-1/R-2 落地）："多块 TAP 且无记录"的 WARN 文案从"无法确定该用哪一块"改为"检测到多块 TAP 网卡（其他块属于其他软件），连接时将自动甄别——当前不影响联机"。

## 5. 测试计划

| 层 | 用例 |
|---|---|
| `internal/tap` 单测（新增，注入 `ipv4InfoByLuid`/exec 替身） | R-1：多候选排序认领/改名成功即锁定/全失败返回 NotReady；R-2：四种 IP 形态甄别矩阵（裸/仅 APIPA/游戏段/他软件段）+ 全在用走创建；R-4：改名重试成功/3 次耗尽 |
| `internal/platform` | R-3：三类哨兵错误的输出特征匹配表驱动；R-5：ctx 超时中断子进程（fake exec 慢执行） |
| `internal/diagnose` | A6/A7/A8 判定矩阵入既有表驱动；全环境跑 `TestAllCheckItemsRespectCopyRules`（消解语文案防线自动覆盖新项） |
| 回归门禁 | 主 module 20 包 `go test -race` 全绿；`build-all.ps1` 出包 |

## 6. 修复顺序与批次（执行计划）

按"数据损失风险 × 死循环解除收益 × 依赖关系"排序，**每批一个提交**，批内测试通过才进下一批：

| 批次 | 内容 | 覆盖缺陷 | 理由 |
|---|---|---|---|
| **批次 1** | R-1（多实例甄别认领）+ R-4（改名重试） | D-1、D-4 | 死循环是两个场景的公共根因；R-4 与 R-1 同链路同文件（tap/create.go + adapter.go），一次实施收益最大 |
| **批次 2** | R-2（认领归属甄别） | D-2 | 防抢卡——唯一可能损伤他软件的路径，独立成批便于重点评审；依赖批次 1 的 `ClaimNewAdapter` 结构 |
| **批次 3** | R-3（失败分类哨兵 + 文案映射） | D-3 | 把"安装失败"从盲目重试变为可诊断指引；独立于 1/2（错误路径改造，无交叉） |
| **批次 4** | R-5（90s ctx 贯通） | D-5 | 防杀软挂死互斥；放后是因为签名改造面广（5+ 函数），前置批次改动稳定后做机械性贯通 |
| **批次 5** | A6/A7/A8 检测项 + A1 文案升级 | 检测 | 依赖 R-1/R-2 落地后的甄别语义；纯 diagnose 层，风险最低 |
| **批次 6** | 全量回归（20 包 race）+ 出包 + 提交推送 | — | `build\bin\SoGame.exe` 供双机验证 |

预计总工作量 4~5 小时（批次 1 最重，约 1.5 小时含测试）。

## 7. 验收标准（双机可执行）

1. **死循环解除**：人为制造多块 TAP（临时安装两次 tap 实例或保留残留）→ 连接应认领其中一块并成功改名 SoGame-VPN，后续重连直接命中记录（日志无再次 tapinstall）；
2. **防抢卡**：一块配置了 `10.8.0.x` 的在用 TAP（模拟 OpenVPN）存在时连接 → 认领跳过它，新建专属卡，OpenVPN 卡的 IP/状态不变；
3. **失败可诊断**：临时移走驱动目录 → 连接报"安装文件缺失…"而非裸重试错误；诊断面板 A 组不出现误报 FAIL；
4. **挂起保护**：批次 4 后，模拟慢杀软场景（无法真实模拟则以代码审查 ctx 链路为准）——90s 内必有返回，`classicBusy` 不会永久占用；
5. 诊断面板：A6 对残留 TAP 给 WARN+消解语，A8 对改名丢失场景给 reconnect 一键按钮。

## 8. 风险与不做的事

- **不删除多余 TAP 实例**（含半成品）：删除无法区分归属，可能弄坏其他软件——由 A6/A7 文案引导用户自行处理；
- **不做驱动存储预检**（D-6）：pnputil 幂等，重跑代价小于引入输出解析的本地化风险；如实记录为"已知未修"；
- **R-2 从严甄别的副作用**：一块"有 IP 但实际废弃"的 TAP 会被跳过（少认领一块）→ 后果只是多建一块裸卡，可接受；
- **签名改造风险**（R-5）：`EnsureSoGameAdapter` 增 ctx 会触及 3 个调用点（Connect/诊断 ExecuteFix/其他）——编译器全量检查，风险可控；
- **上轮拍板问题的默认答案**（审查时可否决）：认领甄别**从严**（见 R-2）；A6 闲置卡"不影响联机"消解语成立（闲置卡确无路由/防火墙联动，判定 WARN 级仅作清理建议）。

## 9. 决策点（审查时确认）

| # | 决策 | 默认方案 | 备选 |
|---|---|---|---|
| 1 | 认领甄别是否加 IP 段启发（如识别 OpenVPN 常用段） | 不加，纯从严 | 加白名单可提高认领率，但引入误判抢卡风险 |
| 2 | 半成品 TAP 是否自动禁用（不删除，仅 disable） | 不动，仅文案 | 禁用降低他软件干扰，但仍是"动别人的设备" |
| 3 | 批次 3/4 是否合并实施 | 分开（评审粒度） | 合并可省一次回归，但失败分类与超时改造耦合 |
