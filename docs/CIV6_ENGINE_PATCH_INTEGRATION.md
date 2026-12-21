# 文明6 引擎热补丁集成方案（injciv6 v0.4.0 → SoGame）

- **日期**：2026-12-21
- **状态**：方案待审查（审查通过后按 §6 批次执行）
- **输入**：`task/readme.md`（injciv6 v0.4.0 引擎补丁审计报告）+ `D:\Sogame\injciv6` 源码 + SoGame `feature/civ6-injciv6` 分支（分叉点 `2ad6aee`，2026-06-24）
- **关联**：`docs/PLUGIN.md`（插件系统）、`AGENTS.md` §7 外部产物红线

---

## 1. 两个 Bug 与修复引擎的本质

injciv6 报告已完整论证，此处只保留本方案依赖的结论：

| Bug | 位置 | 后果 | 修复 |
|---|---|---|---|
| 1. `NetIntroduction::Execute` 中继分支漏 `PopFront` | **房主进程内**的待连队列 | 第 4+ 名玩家永久卡"正在检索创建人信息" | `0F 85 CD 02 00 00` → `EB 04`（2 字节） |
| 2. `enet_protocol_check_timeouts` 恒零开关 | 各玩家进程内 | 任一异常掉线 → 整局永久卡死 | `74 51` → `66 90`（2 字节） |

修复引擎 = 注入游戏进程的 DLL 内的 `enginepatch.cpp`（v0.4.0 新增）：AOB 特征码唯一匹配（零命中/多命中即安全跳过）→ 写前 `memcmp` 校验 → 原子写 → 卸载自动还原；随 `enable_engine_patch=true`（默认）在注入后的 `reload_config` 中自动生效（`fkhook.cpp:968`），补丁独立于覆盖网逻辑、只受"进程是文明6"与"配置开关"两个条件约束。

**关键事实：这套修复引擎已经存在、已验证（真实双 EXE 唯一性断言 + 单测）、且修复行为完全发生在游戏进程内。**

## 2. SoGame 侧现状盘点

`feature/civ6-injciv6` 分支（未合入任何主线）已有完整集成框架：

| 组件 | 现状 | 与 v0.4.0 的差距 |
|---|---|---|
| 插件接口 `internal/plugin/`（Plugin/Meta/Status/Action/Session） | 完备，通用 | 无——直接复用 |
| `internal/plugins/civ6/plugin.go` | 调用随包 `bin/civ6/` 运行时：写 `injciv6-config.txt`（一行房主 IP）→ 跑 `injciv6.exe` 注入；**房主被排除**（`IsHost → "房主无需注入"`） | ① 运行时是旧版（无覆盖网、**无引擎补丁**）；② 配置格式过时（v0.4.0 用 `injciv6-config.json`，`version=2`）；③ **房主必须注入**（Bug 1 的队列在房主进程内——v0.4.0 FAQ 明确"房主与所有客机均升级"） |
| 运行时分发 `bin/civ6/`（hookdll32/64.dll、injciv6.exe、civ6remove.exe、injector32/64.exe 直接入库） | 旧版二进制 | 需整体替换为 v0.4.0 构建 + 哈希清单（§4.4） |
| 前端面板（App.jsx +51 行）/ webui 绑定 | 已有注入/解除按钮与状态 | 文案与流程随 §4.3 更新 |
| 进程定位 `findProcessPath` | PowerShell Get-CimInstance + WMIC 兜底 | 顺带修：裸名 `powershell`/`wmic` 违反 System32 绝对路径红线（H-7 同族）；改 Go 原生 `CreateToolhelp32Snapshot` 更佳（免子进程开销） |

**分工关系**（两项目的边界）：SoGame 提供虚拟网 L2/L3 互通（10.10.10.x / 100.x）；injciv6 在游戏进程内做三件事——UDP 广播发现定向单播（原有能力，让游戏在虚拟网内找到房主房间）、覆盖网中继（公网直连场景设计，SoGame 场景为叠加项，见 §7 开放问题）、**引擎热补丁（本方案目标）**。

## 3. 路线决策：升级运行时 vs Go 重写补丁引擎

| 维度 | 甲：升级随包 injciv6 运行时至 v0.4.0（选定） | 乙：SoGame 用 Go 重写外部 AOB 扫写引擎 |
|---|---|---|
| 复用已验证资产 | 六道安全闸门/双 EXE 唯一性断言/单元测试全部继承 | 全部重写，且进程外写语义不同（WriteProcessMemory + 跨进程 FlushInstructionCache，无 CAS 路径，需线程暂停方案）——新的验证负担 |
| 生命周期自洽 | 注入生效/卸载还原随 DLL 完整闭环（报告 §4.3） | 还原时机需自造（SoGame 退出时对游戏进程"补"？游戏先退了呢？） |
| 签名维护责任 | 游戏版本更新→重编 injciv6→替换 bin/civ6 产物，**SoGame 代码零改动** | SoGame 源码内维护签名，双处维护 |
| 缺点 | 依赖随包二进制完整性（§4.4 哈希清单补齐） | — |

**结论：路径甲。** SoGame 不重写补丁引擎，工作集中在"运行时升级 + 插件层适配 + 状态可见"三件事。两个 Bug 的修复对 SoGame 用户的表现就是：升级后房主+客机都点一次"注入"，4 人+联机与掉线卡死消失。

## 4. SoGame 侧适配设计

### 4.1 配置生成：`injciv6-config.json`

对齐 `icv6_config.h` 的 `Config`（version=2），替换旧 txt 一行式写入。字段决策：

```jsonc
// 客机（session.IsHost == false）
{ "version": 2, "role": 0,               /* ICV6_ROLE_CLIENT */
  "mode": 2,                              /* ICV6_MODE_IPV4：SoGame 虚拟网是 IPv4 单播场景 */
  "host_address": "<房主虚拟IP>",          /* 从 plugin.Session.HostIP 注入 */
  "enable_engine_patch": true,
  "vlan_broadcast_fanout": true,          /* 虚网多网卡广播扇出，兼容经典/极速两种 overlay */
  "enable_p2p": true }                    /* 保持默认；覆盖网行为见 §7 */
// 房主（新增流程）：role:1（ICV6_ROLE_HOST），host_address 留空
```

- 写入位置不变（游戏 exe 目录，沿用 `findGamePath`）；
- `config_seq` 递增：支持"换房主热更新"（v0.4.0 能力，插件后续可加"更新房主地址"action，本期不做）；
- 保留 txt 回退无必要——运行时随包分发、版本自控，直接 json。

### 4.2 房主注入流程（重大行为变更）

```
旧：CanActivate: IsHost → false "房主无需注入，请直接在游戏内创建局域网房间"
新：房主与客机均显示注入按钮（Bug 1 修复点在房主进程内，房主不注入则 4 人卡死依旧）
   房主注入：role=HOST、host_address=""（仅吃引擎补丁与本地 hook，不经中继自连）
   客机注入：role=CLIENT、host_address=房主虚拟 IP
   文案区分：房主按钮"注入文明6（启用防卡死补丁）"，客机"注入文明6（连接房主 <IP>）"
```

### 4.3 注入后状态可见（IPC 读取）

injciv6 以命名共享内存发布 `ICV6State`（`injciv6_ipc.h:146+`，`patch_status` 在 offset 40）。SoGame 插件在注入成功后轮询（如 2s×3）按名 `OpenFileMapping` 读取，把状态映射进插件 `Status.Details`：

| patch_status 位 | 面板显示 |
|---|---|
| 两个 `*_APPLIED` | "引擎补丁已生效（防卡死 ×2）" |
| 任一 `*_NOMATCH` | "引擎补丁未匹配——游戏版本可能已更新，本次未修改任何字节；联机可能出现 4 人卡死，请反馈"（诚实边界原则：跳过≠成功） |
| `ICV6_PATCH_ERROR` | "补丁写入失败（可能被安全软件拦截），请检查信任区设置" |
| 未注入/无游戏进程 | 维持既有状态文案 |

### 4.4 运行时完整性与分发

- `bin/civ6/` 整体替换为 injciv6 v0.4.0 构建（hookdll64.dll、injciv6.exe、civ6remove.exe、injector64.exe；x86 产物不再分发——文明6 仅 x64，报告与游戏目录均证实）；
- **新增 `internal/plugins/civ6/manifest.go`**：文件名→SHA256 固定清单（随版本升级更新），`Ready()` 与注入前校验失败即拒绝执行并给出"运行时文件损坏/版本不符"哨兵（对齐 AGENTS.md"外部产物先校验哈希再执行"红线；NetBird MSI 的 releasebuild 先例）；
- `installer/sogame.iss` 的 civ6 运行时打包行随新产物清单核对。

### 4.5 错误哨兵（衔接 F-3 人话模式）

| 形态 | 检测 | 文案 |
|---|---|---|
| 注入器被杀软拦（Readme FAQ：Defender 大概率报毒） | 注入器输出/退出码特征 | "注入被安全软件拦截（Windows Defender 大概率会拦截注入器）。解决方法：暂时关闭实时防护或将 SoGame 目录与游戏目录加入信任区后重试" |
| 游戏未运行 | `CreateToolhelp32Snapshot` 找不到进程 | "未检测到文明6 进程，请先启动游戏再注入" |
| 游戏以更高完整性级别运行 | OpenProcess 拒绝访问 | "权限不足（游戏以管理员运行？）。解决方法：右键 SoGame 以管理员身份运行后重试"（SoGame 本身要求管理员，通常不触发） |
| 进程定位改造 | `findProcessPath` 弃 PowerShell/WMIC 双子进程 | Go 原生 `CreateToolhelp32Snapshot` + `QueryFullProcessImageName`（免子进程、免本地化输出解析、自动对齐 System32 红线） |

### 4.6 用户知情（新红线类别）

本项目首次出现"修改第三方进程内存"类别。插件面板描述与首次注入前提示必须写明："注入将向文明6 进程加载辅助 DLL，并对游戏引擎打 2 字节热补丁（修复 4 人加入卡死/掉线卡死，原版 Steam 联机同样存在的引擎缺陷）；解除注入自动还原，不改磁盘文件。"——知情同意落在产品文案，后续同类插件（如 injbg3）沿用此模板。

## 5. 与 SoGame 既有设施的关系

- **诊断机制（diagnose）不新增游戏特定检查项**——通用联机诊断保持游戏无关；补丁状态经插件面板呈现（§4.3），两者不混；
- **模式无关**：经典/极速两模式都适用（引擎补丁只看游戏进程），插件激活条件仍是"已连接房间"（Session.Connected）；
- **审计红线核对**：随包二进制哈希校验（§4.4）✓；不再有裸名系统程序调用（§4.5）✓；注入器子进程 `HideWindow` 沿用 ✓。

## 6. 批次计划（每批一个提交，批内验证通过才进下一批）

| 批次 | 内容 | 说明 |
|---|---|---|
| **0** | **`feature/civ6-injciv6` 分支合入主线** | 前置：插件框架目前不在任何主线。分叉点 `2ad6aee`（6-24）早于 wireguard↔main 大合并，冲突预计集中在 webui/app.go、App.jsx、wailsjs、installer（同上次大合并的处理路径：插件包为纯新增零冲突；绑定重新 generate；安全红线以当前主线为基线）。合并基线：**当前 `feature/wireguard`**（发布线，含刚完成的 TAP 修复） |
| 1 | 运行时升级 v0.4.0 + manifest 哈希校验 + `findProcessPath` 原生化 | bin/civ6 替换 + `manifest.go` + Ready 校验扩展 |
| 2 | 插件逻辑适配：json 配置生成、房主注入、注入后 IPC patch_status 读取、错误哨兵 | plugin.go 主改造 |
| 3 | 前端：双角色按钮/文案/补丁状态显示/知情提示 | App.jsx + index.css |
| 4 | 验证（§7）+ 出包 + 推送 | — |

## 7. 验收标准（需真机与多人）

1. **Bug 1 修复实证**：≥4 人经 SoGame 虚拟网联机，第 4、5 名玩家正常进房（修复前必卡）——房主与全部客机均已注入、面板显示两枚 `*_APPLIED`；
2. **Bug 2 修复实证**：4 人局中任一玩家强杀游戏进程，其余玩家短暂"等待"后本局继续（修复前整局永久卡死）；
3. **还原语义**：`civ6remove.exe` 解除注入后日志确认两补丁 reverted（引擎字节回到原样）；
4. **NOMATCH 降级**：人为改动一个签名字节模拟版本漂移（或待真实游戏更新）→ 注入成功但补丁位显示 NOMATCH、游戏行为退回原始 bug 状态且无任何写入错误——安全闸门在 SoGame 分发链上仍然成立；
5. 回归：主 module `go test -race` 全绿（插件单测：配置 json 生成矩阵、role/host 决策、哈希校验、哨兵分类表驱动）。

## 8. 风险与开放问题

| # | 项 | 处理 |
|---|---|---|
| 1 | **双网叠加**：SoGame 虚拟网（10.10.10.x）+ injciv6 覆盖网（169.254.254.0/24）同时存在 | 引擎补丁与覆盖网解耦（补丁只看 enable_engine_patch），不阻塞本方案。叠加行为在批次 4 验收中专项观察（≥4 人场景天然覆盖）；若发现覆盖网在 SoGame 场景引入路由/发现异常，再评估配置层收敛（v0.4.0 无独立"关覆盖网"开关，属 injciv6 侧后续项） |
| 2 | **Defender/杀软报毒**：注入器天然触发 | 已有 §4.5 哨兵文案 + 知情提示；不做签名（自家工具无证书），如实告知 |
| 3 | **签名漂移维护责任**：文明6 版本更新后 `*_NOMATCH` | 降级安全（写错位置风险为零）；更新路径明确：重编 injciv6 → 替换 bin/civ6 → 更新 manifest。RVA 断言表随 v0.4.0 记录进 SoGame 文档（DX12: `0x80FD10`/`0xC74A11`，DX11: `0x80EC90`/`0xC66551`） |
| 4 | injciv6 仓库与 SoGame 的版本联动 | bin/civ6 产物记录对应 injciv6 commit（`e005aa7`）；后续升级沿 manifest.go 版本注释追踪 |
| 5 | 批次 0 合并冲突量未知 | 分叉点很老，App.jsx 双侧大改；预计冲突少于上次大合并（无 tap/diagnose 交叉），仍按逐文件人工决策流程 |

## 9. 明确不做

- **不**在 Go 中重写 AOB 扫描/写入引擎（§3 已决策）；
- **不**做自动注入（检测到游戏进程即静默注入）——杀软弹窗与提权交互决定了自动化的打扰成本，保持显式按钮；
- **不**在本期做"换房主热更新"action（v0.4.0 能力，待真实需求）；
- **不**把补丁状态混入通用诊断面板（§5）；
- **不**分发 x86 运行时产物。
