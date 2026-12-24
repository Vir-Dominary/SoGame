/*
 * SPDX-License-Identifier: AGPL-3.0-or-later
 * Copyright (C) 2026 SoGame Contributors
 *
 * This file is part of SoGame.
 *
 * SoGame is free software: you can redistribute it and/or modify
 * it under the terms of the GNU Affero General Public License as published by
 * the Free Software Foundation, either version 3 of the License, or
 * (at your option) any later version.
 *
 * SoGame is distributed in the hope that it will be useful,
 * but WITHOUT ANY WARRANTY; without even the implied warranty of
 * MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
 * GNU Affero General Public License for more details.
 *
 * You should have received a copy of the GNU Affero General Public License
 * along with SoGame. If not, see <https://www.gnu.org/licenses/>.
 */

import { useState, useEffect, useRef, useCallback } from 'react'
import {
  GetState,
  GetErrorMessage,
  GetNodesWithLatency,
  GenerateInvite,
  ConnectWithInvite,
  ConnectAsHost,
  Disconnect,
  OpenLogs,
  GetAboutInfo,
  GetConnectionDetails,
  ListPlugins,
  GetPluginStatus,
  GetPluginDebugInfo,
  PluginAction,
  GetPluginAutoConsent,
  SetPluginAutoConsent,
  Civ6IPv6StartHost,
  Civ6IPv6Join,
  Civ6IPv6Leave,
  Civ6IPv6Status,
  Civ6IPv6Capable,
  GetMode,
  SetMode,
  GetExpressSettings,
  SaveExpressSettings,
  ExpressGetState,
  ExpressCreateRoom,
  ExpressJoinRoom,
  ExpressDisconnect,
  ExpressReconnect,
  ExpressLeaveRoom,
  ExpressRevealRoomCode,
  ExpressPrepareDaemon,
  CheckUpdate,
  PerformUpdate,
  DetectNATType,
  PingHost,
  RunDiagnostics,
  ExecuteFix,
  CheckTapDriverUpgrade,
  UpgradeTapDriver,
  DismissTapUpgrade,
} from '../wailsjs/go/app/App'
import { BrowserOpenURL, ClipboardSetText, EventsOn } from '../wailsjs/runtime/runtime'

const STATES = {
  disconnected: { label: '未连接', color: 'var(--text-weak)', ring: 'var(--border)' },
  connecting:   { label: '连接中', color: 'var(--text)', ring: 'var(--border-hover)' },
  connected:    { label: '已连接', color: 'var(--accent)', ring: 'var(--accent)' },
  failed:       { label: '连接失败', color: 'var(--danger)', ring: 'var(--danger)' },
}

function App() {
  const [theme, setTheme] = useState(() => localStorage.getItem('sogame-theme') || 'dark')
  const [status, setStatus] = useState('disconnected')
  const [errorMsg, setErrorMsg] = useState('')
  const [showSettings, setShowSettings] = useState(false)
  // tabMode: 加入房间 / 创建房间
  const [tabMode, setTabMode] = useState('join')
  // appMode: classic（经典 n2n+tap）/ express（极速 NetBird+WireGuard）
  const [appMode, setAppMode] = useState('classic')

  // 经典模式状态
  const [inviteCode, setInviteCode] = useState('')
  const [generatedCode, setGeneratedCode] = useState('')
  const [copied, setCopied] = useState(false)
  const [nodes, setNodes] = useState([])
  const [selectedNode, setSelectedNode] = useState('')

  // 极速模式状态
  const [expressNickname, setExpressNickname] = useState('')
  const [expressRoomApiUrl, setExpressRoomApiUrl] = useState('')
  const [settingsSaved, setSettingsSaved] = useState(false)
  const [expressRoomCode, setExpressRoomCode] = useState('')
  const [expressState, setExpressState] = useState(null)
  const [expressBusy, setExpressBusy] = useState(false)
  const [expressRoomCodeRevealed, setExpressRoomCodeRevealed] = useState('')
  const [expressCopied, setExpressCopied] = useState(false)
  const [expressInRoom, setExpressInRoom] = useState(false)
  const [leaveConfirmOpen, setLeaveConfirmOpen] = useState(false)
  const [expressNotice, setExpressNotice] = useState('')
  const expressNoticeTimerRef = useRef(null)
  const prevBusyCommandRef = useRef('')

  const [hoverDisconnect, setHoverDisconnect] = useState(false)
  const [connectionTime, setConnectionTime] = useState(null)
  const [elapsed, setElapsed] = useState('')
  const [aboutInfo, setAboutInfo] = useState(null)
  const [latencyLoading, setLatencyLoading] = useState(false)
  const [connDetails, setConnDetails] = useState(null)
  const [ipCopied, setIpCopied] = useState(false)
  const [showSponsor, setShowSponsor] = useState(false)
  const [plugins, setPlugins] = useState([])
  const [pluginStatuses, setPluginStatuses] = useState({})
  const [pluginDebug, setPluginDebug] = useState(null)
  const [actionLoading, setActionLoading] = useState({})
  // 插件动作互斥真值（ref 镜像）：轮询 setInterval 闭包捕获的 state 是
  // 创建时刻的旧快照——防重入判定若读 state 会失效；ref 跨渲染同步可依赖。
  const actionLoadingRef = useRef({})
  // 插件自动执行授权缓存（pluginID → bool，来源后端 config；同意后立即生效）
  const pluginConsentRef = useRef({})
  // 本次会话是否已弹过自动注入授权确认（去重，防止轮询反复打扰）
  const consentAskedRef = useRef({})
  // 文明6 IPv6 直连（方案 A 第三入口）："文明六专属链路"选项卡（与
  // 经典/极速同排）。civ6Available = 插件在装（false 时选项卡不渲染——
  // 功能不存在）；ipv6Capable = 本机有公网 IPv6（false 时置灰 + 悬停
  // 提示——功能存在但网络环境不支持）。
  const [civ6Available, setCiv6Available] = useState(false)
  const [ipv6Capable, setIpv6Capable] = useState(false)
  const [ipv6TabSelected, setIpv6TabSelected] = useState(false)
  const [ipv6Status, setIpv6Status] = useState(null)
  const [ipv6HostCode, setIpv6HostCode] = useState('')   // 房主：生成的分享码
  const [ipv6JoinCode, setIpv6JoinCode] = useState('')   // 客机：粘贴的分享码
  const [ipv6Busy, setIpv6Busy] = useState('')
  const [ipv6Copied, setIpv6Copied] = useState(false)
  const [modeSwitching, setModeSwitching] = useState(false)
  const [updateInfo, setUpdateInfo] = useState(null)
  const [updateProgress, setUpdateProgress] = useState(0)
  const [updating, setUpdating] = useState(false)
  const [updateModalOpen, setUpdateModalOpen] = useState(false)
  const [natResult, setNatResult] = useState(null)
  const [natDetecting, setNatDetecting] = useState(false)
  const [loadingAction, setLoadingAction] = useState(null)
  // ping 工具：key 为目标 IP（已剥 CIDR），value 为 {loading} / {rttMs} / {fail}
  const [pingResults, setPingResults] = useState({})
  // 经典模式 ping 工具的输入框（n2n 无成员名单，需手动输入对方虚拟 IP）
  const [classicPingIp, setClassicPingIp] = useState('')
  // TAP 驱动升级（版本检测提示条）
  const [tapUpgrade, setTapUpgrade] = useState(null)
  const [tapUpgrading, setTapUpgrading] = useState(false)
  const [tapUpgradeStatus, setTapUpgradeStatus] = useState('')
  const pollRef = useRef(null)
  const timerRef = useRef(null)
  const latencyRef = useRef(null)
  const pluginPollRef = useRef(null)
  const expressPollRef = useRef(null)
  const selectedNodeRef = useRef('')
  const appModeRef = useRef('classic')

  // 保持 ref 与 state 同步
  useEffect(() => {
    selectedNodeRef.current = selectedNode
  }, [selectedNode])

  useEffect(() => {
    appModeRef.current = appMode
  }, [appMode])

  useEffect(() => {
    GetMode().then(info => {
      if (info) {
        setAppMode(info.current || 'classic')
        setExpressNickname(info.nickname || '')
      }
    }).catch(e => console.error('GetMode failed:', e))

    GetExpressSettings().then(s => {
      if (s) setExpressRoomApiUrl(s.roomApiUrl || '')
    }).catch(e => console.error('GetExpressSettings failed:', e))

    loadNodesWithLatency()
    GetState().then(s => {
      if (s && s !== 'disconnected') setStatus(s)
    }).catch(e => console.error('GetState failed:', e))

    GetAboutInfo().then(info => setAboutInfo(info)).catch(e => console.error('GetAboutInfo failed:', e))

    // 首次启动时检测 TAP 驱动版本，若存在旧版本则弹出升级提示
    CheckTapDriverUpgrade().then(info => {
      if (info && info.needsUpgrade) {
        setTapUpgrade(info)
      }
    }).catch(e => console.error('CheckTapDriverUpgrade failed:', e))

    // 文明6 插件探测（IPv6 直连卡片显隐）+ IPv6 会话状态拉取 +
    // 本机公网 IPv6 能力探测（选项卡置灰判定，异步无阻塞）。
    ListPlugins().then(list => {
      const has = (list || []).some(p => p.id === 'civ6.injciv6')
      setCiv6Available(has)
      if (has) {
        Civ6IPv6Status().then(s => setIpv6Status(s)).catch(() => {})
        Civ6IPv6Capable().then(ok => setIpv6Capable(ok === true)).catch(() => setIpv6Capable(false))
      }
    }).catch(() => {})

    // EventsOn 返回取消函数：必须在 cleanup 中注销，否则 StrictMode
    // 双执行 effect 会叠加监听器（回调重复触发）。
    const eventOffs = [
      EventsOn('nodeLatencyUpdated', (data) => {
        if (data && data.length > 0) {
          setNodes(data)
          setLatencyLoading(false)
          // 如果当前选中的节点不可用，自动切换到延迟最低的可用节点
          const current = data.find(n => n.name === selectedNodeRef.current)
          if (!current || current.latency < 0) {
            const best = data.find(n => n.latency >= 0)
            if (best) setSelectedNode(best.name)
          }
        }
      }),

      EventsOn('express:state-changed', (state) => {
        if (state) {
          setExpressState(state)
          setExpressBusy(!!state.busyCommand)
          setExpressInRoom(isExpressInRoom(state.state))
        }
      }),

      EventsOn('updateProgress', (percent) => {
        setUpdateProgress(percent)
      }),

      EventsOn('natDetectionComplete', (result) => {
        if (result) {
          setNatResult(result)
          setNatDetecting(false)
        }
      }),
    ]

    return () => {
      eventOffs.forEach(off => { if (typeof off === 'function') off() })
      if (pollRef.current) clearInterval(pollRef.current)
      if (timerRef.current) clearInterval(timerRef.current)
      if (latencyRef.current) clearInterval(latencyRef.current)
      if (pluginPollRef.current) clearInterval(pluginPollRef.current)
      if (expressPollRef.current) clearInterval(expressPollRef.current)
    }
  }, [])

  useEffect(() => {
    if (status === 'connected' && !timerRef.current) {
      setConnectionTime(Date.now())
      timerRef.current = setInterval(() => {
        setConnectionTime(t => {
          if (!t) return t
          const diff = Math.floor((Date.now() - t) / 1000)
          const m = Math.floor(diff / 60)
          const s = diff % 60
          const h = Math.floor(m / 60)
          if (h > 0) {
            setElapsed(`${h}:${String(m % 60).padStart(2, '0')}:${String(s).padStart(2, '0')}`)
          } else {
            setElapsed(`${String(m).padStart(2, '0')}:${String(s).padStart(2, '0')}`)
          }
          return t
        })
      }, 1000)
      // 连接成功后获取连接详情（IP 地址）
      GetConnectionDetails().then(d => setConnDetails(d)).catch(e => console.error('GetConnectionDetails failed:', e))
    }
    if (status !== 'connected') {
      if (timerRef.current) {
        clearInterval(timerRef.current)
        timerRef.current = null
      }
      setConnectionTime(null)
      setElapsed('')
      setConnDetails(null)
    }
  }, [status])

  // 连接成功后加载插件列表，并定期刷新插件状态 + 驱动自动注入。
  // IPv6 直连会话激活时同样驱动（不经房间连接——Status 对 IPv6 会话
  // 返回 auto_inject 标记，游戏启动后 5s 内自动注入）。极速模式连接中
  //（expressInRoom：已连接或 P2P/中继）同样驱动插件轮询与自动注入
  //（方案 1：极速模式插件会话接入）。
  useEffect(() => {
    const ipv6Active = ipv6Status && ipv6Status.active
    if (status === 'connected' || expressInRoom || ipv6Active) {
      loadPlugins()
      // 每 5 秒刷新插件状态（检测游戏进程变化、注入状态等）。
      // 同一节拍驱动自动注入：AutoTrigger 标记出现即按授权状态执行。
      pluginPollRef.current = setInterval(async () => {
        try {
          const list = await ListPlugins()
          if (list && list.length > 0) {
            const statuses = {}
            for (const p of list) {
              try {
                statuses[p.id] = await GetPluginStatus(p.id)
              } catch (_) {}
            }
            setPluginStatuses(statuses)
            // 自动注入判定（已授权静默执行；未授权首次弹确认）
            for (const p of list) {
              if (statuses[p.id]) maybeAutoInjectPlugin(p.id, statuses[p.id])
            }
          }
          // IPv6 会话状态同步（卡片显示）
          try { setIpv6Status(await Civ6IPv6Status()) } catch (_) {}
          // 刷新调试信息
          try {
            const debug = await GetPluginDebugInfo()
            setPluginDebug(debug)
          } catch (_) {}
        } catch (_) {}
      }, 5000)
    } else {
      setPlugins([])
      setPluginStatuses({})
      if (pluginPollRef.current) {
        clearInterval(pluginPollRef.current)
        pluginPollRef.current = null
      }
    }
  }, [status, expressInRoom, ipv6Status && ipv6Status.active])

  // IPv6 会话激活时自动选中"文明六专属链路"选项卡（会话进行中锁定
  // 该链路视图，经典/极速选项卡随之禁用——对齐连接中的模式锁定行为）。
  useEffect(() => {
    if (ipv6Status && ipv6Status.active) {
      setIpv6TabSelected(true)
    }
  }, [ipv6Status && ipv6Status.active])

  // 选项卡切换 handler：文明六专属链路是纯前端视图态（不经后端
  // SetMode——IPv6 直连不建立虚拟网）；切回经典/极速时若模式不同
  // 则走既有模式切换（same-mode guard 在 handleSwitchMode 内）。
  const ipv6SessionActive = !!(ipv6Status && ipv6Status.active)
  const selectClassicTab = () => {
    if (ipv6SessionActive) return
    setIpv6TabSelected(false)
    if (appMode !== 'classic') handleSwitchMode('classic')
  }
  const selectExpressTab = () => {
    if (ipv6SessionActive) return
    setIpv6TabSelected(false)
    if (appMode !== 'express') handleSwitchMode('express')
  }

  const loadPlugins = async () => {
    try {
      const list = await ListPlugins()
      setPlugins(list || [])
      const statuses = {}
      for (const p of (list || [])) {
        try {
          statuses[p.id] = await GetPluginStatus(p.id)
          // 同步授权缓存（config.yaml 持久化，跨会话有效）
          pluginConsentRef.current[p.id] = await GetPluginAutoConsent(p.id)
        } catch (_) {}
      }
      setPluginStatuses(statuses)
      // 加载调试信息
      try {
        const debug = await GetPluginDebugInfo()
        setPluginDebug(debug)
      } catch (_) {}
    } catch (_) {}
  }

  // maybeAutoInjectPlugin：插件自动执行入口（5s 轮询驱动）。
  // 判定链：status 带 auto_inject 标记（后端 AutoTrigger：房间连接+
  // 游戏进程在跑+未注入）→ 授权检查 → 已授权直接注入 / 未授权弹
  // 一次性确认（会话去重，同意=持久授权）。
  const maybeAutoInjectPlugin = async (pluginId, status) => {
    if (!status || !status.details || status.details.auto_inject !== '1') return
    if (actionLoadingRef.current[pluginId]) return // 执行中防重入（ref 真值）
    if (status.state !== 'ready') return

    if (!pluginConsentRef.current[pluginId]) {
      // 本次会话只问一次；拒绝后不再打扰（下次启动房间再问）。
      if (consentAskedRef.current[pluginId]) return
      consentAskedRef.current[pluginId] = true
      const agreed = window.confirm(
        '检测到文明6 已启动且房间已连接。\n\n' +
        '是否授权 SoGame 在今后进入房间时自动完成注入？\n' +
        '（向游戏进程加载辅助 DLL 并打 2 字节热补丁，修复原版联机缺陷：' +
        '4 人以上加入卡死、玩家掉线后整局卡死；不修改游戏磁盘文件，' +
        '解除注入自动还原）\n\n' +
        '· 同意：本次及以后自动注入，无需手动操作\n' +
        '· 取消：保持手动（面板按钮仍可用）'
      )
      if (!agreed) return
      pluginConsentRef.current[pluginId] = true
      try { await SetPluginAutoConsent(pluginId, true) } catch (_) {}
      // 同意即覆盖此前的"单次知情"标记，后续不再弹手动确认
      localStorage.setItem(`sogame-inject-consent-${pluginId}`, '1')
    }
    // 已授权（或刚授权）→ 自动执行，与手动按钮同一后端路径
    // （activate 不再弹知情：授权 confirm 即知情载体；quiet=不打断游戏）。
    try {
      localStorage.setItem(`sogame-inject-consent-${pluginId}`, '1')
      await handlePluginAction(pluginId, 'activate', { skipConsent: true, quiet: true })
    } catch (e) {
      console.error('auto inject failed:', e)
    }
  }

  // 文明6 IPv6 直连（方案 A）：会话操作。注入由既有自动注入轮询完成
  //（AutoTrigger 对 IPv6 会话的判定不含房间连接条件）。
  const handleIPv6StartHost = async () => {
    setIpv6Busy('host')
    setErrorMsg('')
    try {
      await Civ6IPv6StartHost() // 分享码经状态轮询展示（ipv6Status.shareCode）
      const s = await Civ6IPv6Status()
      setIpv6Status(s)
    } catch (e) {
      setErrorMsg(String(e))
    } finally {
      setIpv6Busy('')
    }
  }

  const handleIPv6Join = async () => {
    setIpv6Busy('join')
    setErrorMsg('')
    try {
      await Civ6IPv6Join(ipv6JoinCode.trim())
      setIpv6JoinCode('')
      const s = await Civ6IPv6Status()
      setIpv6Status(s)
    } catch (e) {
      setErrorMsg(String(e))
    } finally {
      setIpv6Busy('')
    }
  }

  const handleIPv6Leave = async () => {
    setIpv6Busy('leave')
    try {
      await Civ6IPv6Leave()
      const s = await Civ6IPv6Status()
      setIpv6Status(s)
      setIpv6HostCode('')
    } catch (e) {
      setErrorMsg(String(e))
    } finally {
      setIpv6Busy('')
    }
  }

  const handleIPv6CopyCode = async () => {
    try {
      const s = await Civ6IPv6Status()
      if (s && s.shareCode) {
        await ClipboardSetText(s.shareCode)
        setIpv6Copied(true)
        setTimeout(() => setIpv6Copied(false), 2000)
      }
    } catch (e) { console.error('copy ipv6 share code failed:', e) }
  }

  const handlePluginAction = async (pluginId, actionId, opts = {}) => {
    // 知情确认（首次手动）：本项目首次引入"修改第三方进程内存"类别——注入将
    // 向文明6 进程加载辅助 DLL 并打 2 字节引擎热补丁（修复原版同样存在的
    // 4 人加入卡死/掉线卡死引擎缺陷）；解除注入自动还原，不改磁盘文件。
    // 自动路径传 skipConsent：授权 confirm（见 maybeAutoInjectPlugin）已覆盖知情。
    const consentKey = `sogame-inject-consent-${pluginId}`
    if (actionId === 'activate' && !opts.skipConsent && !localStorage.getItem(consentKey)) {
      const agreed = window.confirm(
        '即将注入文明6：向游戏进程加载辅助 DLL，并在游戏引擎内打 2 字节热补丁，' +
        '用于修复游戏原版存在的联机缺陷（4 人以上加入卡死、玩家掉线后整局卡死）。\n\n' +
        '· 不修改游戏磁盘文件；解除注入后引擎字节自动还原\n' +
        '· 注入器可能被 Windows Defender 误报，若被拦截请暂时关闭实时防护\n\n是否继续？'
      )
      if (!agreed) return
      localStorage.setItem(consentKey, '1')
    }
    if (actionLoadingRef.current[pluginId]) return // 双触发防重入（自动轮询 + 手动按钮并发；ref 真值）
    actionLoadingRef.current[pluginId] = actionId
    setActionLoading(prev => ({ ...prev, [pluginId]: actionId }))
    try {
      await PluginAction(pluginId, actionId)
      setErrorMsg('')
      // 操作后刷新该插件状态
      const s = await GetPluginStatus(pluginId)
      setPluginStatuses(prev => ({ ...prev, [pluginId]: s }))
    } catch (e) {
      // 自动路径的失败不打断用户（可能正在游戏里）：只刷新状态，
      // 人话哨兵经 Details.last_error 由面板展示；手动路径才弹错误条。
      if (!opts.quiet) setErrorMsg(String(e))
      // 失败时也刷新状态（后端可能已自动重置）
      try {
        const s = await GetPluginStatus(pluginId)
        setPluginStatuses(prev => ({ ...prev, [pluginId]: s }))
      } catch (_) {}
    } finally {
      actionLoadingRef.current[pluginId] = null
      setActionLoading(prev => ({ ...prev, [pluginId]: null }))
    }
  }

  const startPolling = useCallback((interval = 500, stopOnConnected = true) => {
    if (pollRef.current) clearInterval(pollRef.current)
    pollRef.current = setInterval(async () => {
      try {
        const s = await GetState()
        setStatus(s)
        if (s === 'failed') {
          const msg = await GetErrorMessage()
          setErrorMsg(msg)
        }
        if (s === 'disconnected' || s === 'failed') {
          clearInterval(pollRef.current)
          pollRef.current = null
        }
        if (stopOnConnected && s === 'connected') {
          clearInterval(pollRef.current)
          startPolling(3000, false)
        }
      } catch (e) { console.error('GetState polling failed:', e) }
    }, interval)
  }, [])

  const loadNodesWithLatency = async () => {
    setLoadingAction('latency')
    setLatencyLoading(true)
    try {
      const n = await GetNodesWithLatency()
      setNodes(n || [])
      if (n && n.length > 0 && !selectedNode) {
        setSelectedNode(n[0].name)
      }
    } catch (e) {
      console.error('loadNodesWithLatency failed:', e)
    } finally {
      // loadingAction 必须在此复位：事件回调 nodeLatencyUpdated 只复位
      // latencyLoading（后台测速完成标志）；loadingAction 若不复位，
      // 挂载时的首次调用会让测速按钮永久停在"测速中..."并禁用。
      setLoadingAction(null)
    }
  }

  // 每 60 秒自动刷新延迟（仅经典模式需要）
  useEffect(() => {
    if (appMode !== 'classic') return
    if (latencyRef.current) clearInterval(latencyRef.current)
    latencyRef.current = setInterval(() => {
      loadNodesWithLatency()
    }, 60000)
    return () => {
      if (latencyRef.current) clearInterval(latencyRef.current)
    }
  }, [appMode])

  // 房间内主机 ping（两模式共用）：极速模式 ping 成员虚拟 IP，
  // 经典模式 ping 手动输入的对端 TAP IP。目标 IP 容忍 CIDR 后缀。
  const handlePingHost = async (rawIp) => {
    const key = String(rawIp || '').split('/')[0].trim()
    if (!key) return
    setPingResults(p => ({ ...p, [key]: { loading: true } }))
    try {
      const r = await PingHost(key)
      setPingResults(p => ({ ...p, [key]: r.reachable ? { rttMs: r.rttMs } : { fail: r.error || '不可达' } }))
    } catch (e) {
      setPingResults(p => ({ ...p, [key]: { fail: String(e) } }))
    }
  }

  const pingResultClass = (rttMs) => rttMs < 50 ? 'fast' : rttMs < 150 ? 'medium' : 'slow'

  // ========== 联机诊断（docs/DIAGNOSTICS_DESIGN.md） ==========
  const [diagOpen, setDiagOpen] = useState(false)
  const [diagRunning, setDiagRunning] = useState(false)
  const [diagItems, setDiagItems] = useState([])
  const [diagSummary, setDiagSummary] = useState('')
  const [diagMeta, setDiagMeta] = useState('')
  const [diagText, setDiagText] = useState('')
  const [diagCopied, setDiagCopied] = useState(false)
  const [diagFixing, setDiagFixing] = useState(false)
  const [diagAutoShown, setDiagAutoShown] = useState(false)
  // 连接失败 2 次自动触发诊断（2026-12-02 拍板；成功即清零）。
  const connectFailuresRef = useRef(0)

  // 诊断进度事件：逐项流式追加（App 挂载时订阅一次）。
  useEffect(() => {
    const unsubscribe = EventsOn('diagProgress', (item) => {
      if (item && item.id) setDiagItems(prev => {
        const index = prev.findIndex(x => x.id === item.id)
        if (index >= 0) { const next = [...prev]; next[index] = item; return next }
        return [...prev, item]
      })
    })
    return () => { if (unsubscribe) unsubscribe() }
  }, [])

  // diagTargetIPs 依据当前模式组装诊断目标：
  // 极速 = 房间成员虚拟 IP；经典 = ping 工具输入框里的对端 IP（可空）。
  const diagTargetIPs = () => {
    if (appMode === 'express') {
      return (expressState && expressState.peers || []).map(p => String(p.netbirdIp || '').split('/')[0]).filter(Boolean)
    }
    const ip = (classicPingIp || '').split('/')[0].trim()
    return ip ? [ip] : []
  }

  const runDiagnostics = async () => {
    if (diagRunning) return
    setDiagRunning(true)
    setDiagOpen(true)
    setDiagItems([])
    setDiagSummary('')
    setDiagText('')
    try {
      const report = await RunDiagnostics(diagTargetIPs())
      setDiagItems(report.items || [])
      setDiagSummary(report.summary || '')
      setDiagMeta(report.meta || '')
      setDiagText(report.text || '')
    } catch (e) {
      setDiagSummary('诊断执行失败：' + String(e))
    } finally {
      setDiagRunning(false)
    }
  }

  // 失败 2 次自动触发（每轮会话只自动弹一次，避免打扰）。
  const noteConnectFailure = () => {
    connectFailuresRef.current += 1
    if (connectFailuresRef.current >= 2 && !diagAutoShown) {
      setDiagAutoShown(true)
      runDiagnostics()
    }
  }
  const noteConnectSuccess = () => { connectFailuresRef.current = 0 }

  const handleDiagFix = async (item) => {
    if (!item || !item.fixAction || diagFixing) return
    const labels = { 'reconnect': '重新执行连接流程', 'rebuild-firewall': '重建防火墙规则' }
    // 确认弹窗：一键修复永远伴随用户确认（docs §8.5）。
    if (!window.confirm(`即将执行：${labels[item.fixAction] || item.fixAction}。是否继续？`)) return
    setDiagFixing(true)
    try {
      await ExecuteFix(item.fixAction)
      // 修复后自动复检（闭环：修复 → 复检 → 展示效果）。
      await runDiagnostics()
    } catch (e) {
      window.alert('修复失败：' + String(e))
    } finally {
      setDiagFixing(false)
    }
  }

  const handleDiagCopy = async () => {
    try {
      await ClipboardSetText(diagText)
      setDiagCopied(true)
      setTimeout(() => setDiagCopied(false), 2000)
    } catch (e) { console.error('copy diag report failed:', e) }
  }

  const diagVerdictSymbol = (verdict) => {
    switch (verdict) {
      case 'PASS': return '✓'
      case 'WARN': return '!'
      case 'FAIL': return '✕'
      default: return '○'
    }
  }
  const diagVerdictClass = (verdict) => {
    switch (verdict) {
      case 'PASS': return 'pass'
      case 'WARN': return 'warn'
      case 'FAIL': return 'fail'
      default: return 'skip'
    }
  }

  // 极速模式：定时刷新状态
  useEffect(() => {
    if (appMode !== 'express') {
      if (expressPollRef.current) { clearInterval(expressPollRef.current); expressPollRef.current = null }
      return
    }
    ExpressGetState().then(s => {
      if (s) { setExpressState(s); setExpressBusy(!!s.busyCommand); setExpressInRoom(isExpressInRoom(s.state)) }
    }).catch(() => {})
    expressPollRef.current = setInterval(async () => {
      try {
        const s = await ExpressGetState()
        if (s) { setExpressState(s); setExpressBusy(!!s.busyCommand); setExpressInRoom(isExpressInRoom(s.state)) }
      } catch (e) { /* ignore */ }
    }, 3000)
    return () => {
      if (expressPollRef.current) { clearInterval(expressPollRef.current); expressPollRef.current = null }
    }
  }, [appMode])

  // ========== 极速模式：NetBird 房间操作 ==========
  const handleExpressCreate = async () => {
    setLoadingAction('express-create')
    setErrorMsg('')
    try {
      const state = await ExpressCreateRoom(expressNickname)
      setExpressState(state)
      setExpressBusy(false)
      setExpressInRoom(isExpressInRoom(state && state.state))
      noteConnectSuccess()
    } catch (e) {
      setErrorMsg(String(e))
      noteConnectFailure()
    } finally {
      setLoadingAction(null)
    }
  }

  const handleExpressJoin = async () => {
    if (!expressRoomCode.trim()) { setErrorMsg('请输入房间码'); return }
    if (!expressNickname.trim()) { setErrorMsg('请输入昵称'); return }
    // 格式预校验（与 Go 侧 normalizeRoomCode 同规则）：格式错误重试永远
    // 无效，提前拦截避免误导性的"操作未完成/稍后重试"。
    if (!/^[A-Za-z0-9]{4}-[A-Za-z0-9]{4}-[A-Za-z0-9]{4}$/.test(expressRoomCode.trim())) {
      setErrorMsg('房间码格式不正确，应为 XXXX-XXXX-XXXX（12 位字母数字）'); return
    }
    setLoadingAction('express-join')
    setErrorMsg('')
    try {
      const state = await ExpressJoinRoom(expressRoomCode.trim(), expressNickname)
      setExpressState(state)
      setExpressBusy(false)
      setExpressInRoom(isExpressInRoom(state && state.state))
      noteConnectSuccess()
    } catch (e) {
      setErrorMsg(String(e))
      noteConnectFailure()
    } finally {
      setLoadingAction(null)
    }
  }

  const handleExpressCopyCode = async () => {
    try {
      await ClipboardSetText(expressRoomCodeRevealed)
      setExpressCopied(true)
      setTimeout(() => setExpressCopied(false), 2000)
    } catch (e) { setErrorMsg(String(e)) }
  }

  // 完整房间码只经 ExpressRevealRoomCode 按需获取（后端状态快照不再下发明文）。
  useEffect(() => {
    if (expressInRoom && !expressBusy && !expressRoomCodeRevealed) {
      ExpressRevealRoomCode().then(code => { if (code) setExpressRoomCodeRevealed(code) }).catch(e => {
        console.error('express reveal failed:', e)
      })
    } else if (!expressInRoom) {
      setExpressRoomCodeRevealed('')
      setExpressCopied(false)
    }
  }, [expressInRoom, expressRoomCodeRevealed, expressBusy])

  const handleExpressResume = async () => {
    setLoadingAction('express-reconnect')
    setErrorMsg('')
    try {
      const state = await ExpressReconnect()
      setExpressState(state)
      setExpressBusy(!!(state && state.busyCommand))
      setExpressInRoom(isExpressInRoom(state && state.state))
    } catch (e) {
      setErrorMsg(String(e))
    } finally {
      setLoadingAction(null)
    }
  }

  const handleExpressDisconnect = async () => {
    setLoadingAction('express-disconnect')
    try {
      const state = await ExpressDisconnect()
      setExpressState(state)
    } catch (e) { setErrorMsg(String(e)) }
    finally { setLoadingAction(null) }
  }

  const doExpressLeave = async () => {
    setLeaveConfirmOpen(false)
    setLoadingAction('express-leave')
    try {
      const state = await ExpressLeaveRoom()
      setExpressState(state)
      setExpressInRoom(false)
      setExpressRoomCodeRevealed('')
    } catch (e) { setErrorMsg(String(e)) }
    finally { setLoadingAction(null) }
  }

  const handleExpressLeave = async () => {
    // 房主离开即解散:先确认,再执行(成员会被强制断开)
    if (expressState && expressState.isOwner) {
      setLeaveConfirmOpen(true)
      return
    }
    await doExpressLeave()
  }

  // 一次性提示（数秒后自动消失），用于"极速模式已就绪"等反馈
  const showExpressNotice = useCallback((msg) => {
    setExpressNotice(msg)
    if (expressNoticeTimerRef.current) clearTimeout(expressNoticeTimerRef.current)
    expressNoticeTimerRef.current = setTimeout(() => setExpressNotice(''), 5000)
  }, [])

  // "立即准备"按钮：主动触发极速模式组件自动就绪（含一次管理员授权）。
  // 守护进程是一体化内建依赖，用户无需感知其概念。
  const handleExpressPrepare = async () => {
    setLoadingAction('express-prepare')
    setExpressBusy(true)
    try {
      const state = await ExpressPrepareDaemon()
      setExpressState(state)
      setErrorMsg('')
      if (state && state.service && state.service.installed && !state.service.daemonNeedsSetup) {
        showExpressNotice('极速模式已就绪')
      }
    } catch (e) { setErrorMsg(String(e)) }
    finally { setLoadingAction(null); setExpressBusy(false) }
  }

  // 兜底：轮询观察到 daemon-setup 就绪流程结束时，提示已就绪
  useEffect(() => {
    const busy = expressState ? expressState.busyCommand : ''
    const prev = prevBusyCommandRef.current
    prevBusyCommandRef.current = busy
    if (prev === 'daemon-setup' && busy === '' && expressState && expressState.service && expressState.service.installed && !expressState.service.daemonNeedsSetup) {
      showExpressNotice('极速模式已就绪')
    }
  }, [expressState, showExpressNotice])

  // ========== 经典模式：生成 / 加入 ==========
  const handleGenerate = async () => {
    const node = nodes.find(n => n.name === selectedNode)
    const supernode = node ? node.address : ''
    try {
      const code = await GenerateInvite(supernode)
      setGeneratedCode(code)
      setCopied(false)
    } catch (e) {
      setErrorMsg(String(e))
    }
  }

  const handleCopy = () => {
    if (generatedCode) {
      ClipboardSetText(generatedCode).catch(e => console.error('clipboard write failed:', e))
      setCopied(true)
      setTimeout(() => setCopied(false), 2000)
    }
  }

  // ========== 统一连接 / 断开按钮 ==========
  const handleConnect = async () => {
    if (status === 'connected' || status === 'connecting') {
      // 断开 (仅经典模式)
      try {
        await Disconnect()
        setStatus('disconnected')
        setErrorMsg('')
      } catch (e) {
        setErrorMsg(String(e))
      }
      return
    }

    if (appMode === 'classic') {
      const code = tabMode === 'create' ? generatedCode : inviteCode.trim()
      if (!code) {
        setErrorMsg(tabMode === 'create' ? '请先生成房间链接' : '请输入房间链接')
        return
      }
      setStatus('connecting')
      setErrorMsg('')
      try {
        // 创建房间以房主身份连接，加入房间以加入者身份连接——
        // 房主身份经后端写入 plugin.Session（isHost/hostIP），
        // 文明6 插件据此决定 HOST/CLIENT 注入角色。
        if (tabMode === 'create') {
          await ConnectAsHost(code)
        } else {
          await ConnectWithInvite(code)
        }
        startPolling()
        noteConnectSuccess()
      } catch (e) {
        setStatus('failed')
        setErrorMsg(String(e))
        noteConnectFailure()
      }
    } else {
      // 极速模式
      if (tabMode === 'create') {
        await handleExpressCreate()
      } else {
        await handleExpressJoin()
      }
    }
  }

  const handleSwitchMode = async (newMode) => {
    if (newMode === appMode || modeSwitching) return
    setModeSwitching(true)
    try {
      await SetMode(newMode)
      setAppMode(newMode)
      // 切换模式后重置状态
      setStatus('disconnected')
      setErrorMsg('')
      setGeneratedCode('')
      setExpressRoomCodeRevealed('')
      setExpressInRoom(false)
    } catch (e) {
      setErrorMsg(String(e))
    } finally {
      setModeSwitching(false)
    }
  }

  const handleCheckUpdate = async () => {
    setLoadingAction('update')
    try {
      const info = await CheckUpdate()
      setUpdateInfo(info)
      setUpdateModalOpen(true)
    } catch (e) {
      setUpdateInfo({ error: '无法检查更新，请访问官网 virdy.cn 获取最新版本' })
      setUpdateModalOpen(true)
    } finally {
      setLoadingAction(null)
    }
  }

  const handleDetectNAT = async () => {
    setLoadingAction('nat-detect')
    setNatDetecting(true)
    try {
      const result = await DetectNATType()
      setNatResult(result)
      setNatDetecting(false)
    } catch (e) {
      setNatDetecting(false)
      console.error('NAT detection failed:', e)
    } finally {
      setLoadingAction(null)
    }
  }

  const handlePerformUpdate = async () => {
    if (!updateInfo || !updateInfo.downloadUrl) return
    setUpdating(true)
    setUpdateProgress(0)
    try {
      await PerformUpdate(updateInfo.downloadUrl, updateInfo.sha256)
    } catch (e) {
      setErrorMsg(String(e))
      setUpdating(false)
    }
  }

  const handleOpenLogs = async () => {
    try { await OpenLogs() } catch (e) { console.error('OpenLogs failed:', e) }
  }

  const handleCopyIP = () => {
    if (connDetails && connDetails.virtualIP) {
      ClipboardSetText(connDetails.virtualIP).catch(e => console.error('clipboard write failed:', e))
      setIpCopied(true)
      setTimeout(() => setIpCopied(false), 2000)
    }
  }

  const toggleTheme = () => {
    const next = theme === 'dark' ? 'light' : 'dark'
    setTheme(next)
    localStorage.setItem('sogame-theme', next)
  }

  const handleUpgradeTap = async () => {
    setTapUpgrading(true)
    setTapUpgradeStatus('正在升级 TAP 驱动，请稍候...')
    try {
      await UpgradeTapDriver()
      setTapUpgradeStatus('升级成功，新网卡已就绪')
      // 升级成功后立即重新加载关于信息，刷新 TAP 版本显示，
      // 避免用户需要重启程序才能看到更新后的版本号。
      // 后端 UpgradeTapDriver 已等待 PnP 初始化并完成 EnsureSoGameAdapter，
      // 此时 CheckTapDriverStatus 能查询到新驱动版本。
      GetAboutInfo()
        .then(info => setAboutInfo(info))
        .catch(e => console.error('GetAboutInfo refresh after upgrade failed:', e))
      setTimeout(() => {
        setTapUpgrade(null)
        setTapUpgradeStatus('')
      }, 1500)
    } catch (e) {
      setTapUpgradeStatus(`升级失败: ${e}`)
    } finally {
      setTapUpgrading(false)
    }
  }

  const handleIgnoreTapUpgrade = () => {
    setTapUpgrade(null)
    setTapUpgradeStatus('')
  }

  const handleDismissTapUpgrade = async () => {
    try {
      await DismissTapUpgrade()
      setTapUpgrade(null)
      setTapUpgradeStatus('')
    } catch (e) {
      console.error('DismissTapUpgrade failed:', e)
    }
  }

  const st = STATES[status] || STATES.disconnected
  const isConnected = status === 'connected'
  const isConnecting = status === 'connecting'
  const isDisabled = isConnecting || modeSwitching

  // 极速模式：是否处于已加入房间的视图（错误态不算房间内，回到表单可重试）
  const isExpressInRoom = (state) => !!state && state !== 'NoRoom' && state !== 'RecoverableError'

  const natTypeLabel = (type) => {
    switch (type) {
      case 'Open': return '开放网络'
      case 'FullCone': return 'Full/Restricted Cone (NAT 1-2)'
      case 'Symmetric': return 'Symmetric (NAT 4)'
      case 'UDPBlocked': return 'UDP 被阻止'
      default: return '未知'
    }
  }

  // 极速模式状态的中文显示
  const expressStateLabel = (state, busy) => {
    if (busy) return '处理中...'
    switch (state) {
      case 'ConnectedP2P': return '已连接 · 直连'
      case 'ConnectedRelay': return '已连接 · 中继'
      case 'Enrolling': return '创建中...'
      case 'ConnectingPeer': return '连接中...'
      case 'Reconnecting': return '重连中...'
      case 'WaitingForPeer': return '等待其他玩家加入'
      case 'ControlPlaneConnected': return '未连接'
      case 'RecoverableError': return '出错'
      case 'NoRoom': return '未加入房间'
      default: return state
    }
  }

  // 极速模式 - 创建房间的按钮可用性
  const expressCreateDisabled = isDisabled || !expressNickname.trim()
  // 极速模式 - 加入房间的按钮可用性
  const expressJoinDisabled = isDisabled || !expressRoomCode.trim() || !expressNickname.trim()
  // 经典模式 - 创建房间的按钮可用性
  const classicCreateDisabled = isDisabled || !generatedCode
  const classicJoinDisabled = isDisabled || !inviteCode.trim()

  // 当前 power-btn 是否可用
  let powerDisabled = isDisabled
  if (!isConnected && !isConnecting) {
    if (appMode === 'classic') {
      powerDisabled = tabMode === 'create' ? classicCreateDisabled : classicJoinDisabled
    } else {
      powerDisabled = tabMode === 'create' ? expressCreateDisabled : expressJoinDisabled
    }
  }

  return (
    <div className="app" data-theme={theme}>
      {tapUpgrade && (
        <div className="tap-upgrade-overlay">
          <div className="tap-upgrade-modal">
            <div className="tap-upgrade-icon">
              <svg width="20" height="20" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
                <path d="M21 15v4a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2v-4"/>
                <polyline points="17 8 12 3 7 8"/>
                <line x1="12" y1="3" x2="12" y2="15"/>
              </svg>
            </div>
            <div className="tap-upgrade-title">TAP 驱动升级可用</div>
            <p className="tap-upgrade-desc">
              检测到系统中安装的 TAP-Windows 驱动版本较低，升级后可提升网络稳定性和兼容性。升级过程中会短暂断开网络，请勿关闭程序。
            </p>
            <div className="tap-upgrade-versions">
              <div className="tap-upgrade-ver-block">
                <span className="tap-upgrade-ver-label">当前版本</span>
                <span className="tap-upgrade-ver-value old">{tapUpgrade.installedVersion || '未知'}</span>
              </div>
              <span className="tap-upgrade-arrow">→</span>
              <div className="tap-upgrade-ver-block">
                <span className="tap-upgrade-ver-label">最新版本</span>
                <span className="tap-upgrade-ver-value new">{tapUpgrade.bundledVersion}</span>
              </div>
            </div>
            <div className="tap-upgrade-actions">
              <button
                className="tap-upgrade-btn-primary"
                onClick={handleUpgradeTap}
                disabled={tapUpgrading}
              >
                {tapUpgrading ? '升级中...' : '立即升级'}
              </button>
              <button
                className="tap-upgrade-btn-secondary"
                onClick={handleIgnoreTapUpgrade}
                disabled={tapUpgrading}
              >
                本次忽略
              </button>
              <button
                className="tap-upgrade-btn-text"
                onClick={handleDismissTapUpgrade}
                disabled={tapUpgrading}
              >
                不再提示
              </button>
            </div>
            {tapUpgradeStatus && (
              <div className={`tap-upgrade-status ${tapUpgradeStatus.includes('失败') ? 'error' : tapUpgradeStatus.includes('成功') ? 'success' : ''}`}>
                {tapUpgradeStatus}
              </div>
            )}
          </div>
        </div>
      )}
      <div className="app-inner">
        <div className="header">
          <div className="logo">
            <svg width="28" height="28" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round" strokeLinejoin="round">
              <path d="M12 22s8-4 8-10V5l-8-3-8 3v7c0 6 8 10 8 10z"/>
            </svg>
          </div>
          <span className="brand">SoGame</span>
        </div>

        <div className="main-area">
          {/* 联机模式切换：经典 / 极速 / 文明六专属链路（civ6 插件在装时显示；
              无公网 IPv6 环境置灰 + 悬停提示） */}
          <div className="app-mode-tabs">
            <button
              className={`app-mode-tab ${!ipv6TabSelected && appMode === 'classic' ? 'active' : ''}`}
              onClick={selectClassicTab}
              disabled={modeSwitching || isConnected || isConnecting || expressInRoom || ipv6SessionActive}
              title="n2n + TAP 网卡"
            >
              经典模式
            </button>
            <button
              className={`app-mode-tab ${!ipv6TabSelected && appMode === 'express' ? 'active' : ''}`}
              onClick={selectExpressTab}
              disabled={modeSwitching || isConnected || isConnecting || expressInRoom || ipv6SessionActive}
              title="极速模式"
            >
              极速模式
            </button>
            {civ6Available && (
              <button
                className={`app-mode-tab ${ipv6TabSelected ? 'active' : ''}`}
                onClick={() => setIpv6TabSelected(true)}
                disabled={!ipv6Capable || isConnected || isConnecting || expressInRoom}
                title={!ipv6Capable
                  ? '您当前的网络环境不支持此链路，请更换网络或使用经典/极速模式'
                  : '文明6 IPv6 直连（需双方均有公网 IPv6）'}
              >
                文明六专属链路
              </button>
            )}
          </div>

          {/* ========== 公共 UI：模式选项卡（经典/极速共用） ========== */}
          {!expressInRoom && !isConnected && !isConnecting && !ipv6TabSelected && (
            <div className="mode-tabs">
              <button className={`mode-tab ${tabMode === 'join' ? 'active' : ''}`} onClick={() => { setTabMode('join'); setErrorMsg('') }}>加入房间</button>
              <button className={`mode-tab ${tabMode === 'create' ? 'active' : ''}`} onClick={() => { setTabMode('create'); setErrorMsg('') }}>创建房间</button>
            </div>
          )}

          {/* ========== 经典模式：加入/创建房间 ========== */}
          {!expressInRoom && !ipv6TabSelected && appMode === 'classic' && !isConnected && !isConnecting && (
            <>
              {tabMode === 'join' && (
                <div className="invite-section"><div className="field"><label>房间链接</label>
                  <input type="text" value={inviteCode} onChange={e => { setInviteCode(e.target.value); setErrorMsg('') }} placeholder="粘贴房间链接" maxLength={4096} />
                </div></div>
              )}
              {tabMode === 'create' && (
                <div className="invite-section">
                  <div className="field">
                    <div className="field-header"><label>中心节点</label><button className="refresh-latency-btn" onClick={loadNodesWithLatency} disabled={latencyLoading || loadingAction === 'latency'}>{loadingAction === 'latency' ? '测速中...' : '测速'}</button></div>
                    <div className="node-chips">
                      {nodes.map(n => (
                        <button key={n.name} className={`node-chip ${selectedNode===n.name?'active':''} ${n.latency<0 && n.latency!==-2?'unavailable':''}`} onClick={()=>setSelectedNode(n.name)} disabled={n.latency<0 && n.latency!==-2}>
                          <span className="node-name">{n.name.replace(/公用节点——/, '').replace(/临时节点——/, '')}</span>
                          <span className={`node-latency ${n.latency===-2?'measuring':n.latency<0?'unavailable':n.latency<50?'fast':n.latency<150?'medium':'slow'}`}>{n.latency===-2?'测量中':n.latency<0?'不可用':`${n.latency}ms`}</span>
                        </button>
                      ))}
                    </div>
                  </div>
                  <button className="generate-btn" onClick={handleGenerate}>生成房间链接</button>
                  {generatedCode && (<div className="code-result"><div className="code-label">房间链接</div><div className="code-box"><span className="code-text">{generatedCode}</span><button className="copy-btn" onClick={handleCopy}>{copied?'✓':'复制'}</button></div></div>)}
                </div>
              )}
              <button className={`power-btn ${status}`} onClick={handleConnect} disabled={powerDisabled}>
                <div className="btn-ring" style={{ borderColor: st.ring }}><div className="btn-inner"><svg width="24" height="24" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" strokeLinejoin="round"><polygon points="5 3 19 12 5 21 5 3"/></svg></div></div>
              </button>
            </>
          )}

          {/* ========== 极速模式：加入/创建房间 ========== */}
          {!expressInRoom && !ipv6TabSelected && appMode === 'express' && !isConnected && !isConnecting && (
            <div className="invite-section">
              <div className="field"><label>昵称</label><input type="text" value={expressNickname} onChange={e => { setExpressNickname(e.target.value); setErrorMsg('') }} placeholder="您的昵称" maxLength={32} /></div>
              {tabMode === 'join' && (<div className="field"><label>房间码</label><input type="text" value={expressRoomCode} onChange={e => { setExpressRoomCode(e.target.value.toUpperCase()); setErrorMsg('') }} placeholder="XXXX-XXXX-XXXX" maxLength={14} /></div>)}
              <button className={`generate-btn ${(loadingAction === 'express-create' || loadingAction === 'express-join') ? 'loading-bar' : ''}`} onClick={tabMode === 'create' ? handleExpressCreate : handleExpressJoin} disabled={expressBusy || loadingAction === 'express-create' || loadingAction === 'express-join'}>{loadingAction === 'express-create' || loadingAction === 'express-join' ? (tabMode === 'create' ? '创建中...' : '加入中...') : (tabMode === 'create' ? '创建房间' : '加入房间')}</button>
              {expressState && expressState.daemonPreparing && (<div className="express-installing">正在准备极速模式，首次约需 30 秒…</div>)}
              {expressState && expressState.service && expressState.service.daemonNeedsSetup && !expressState.daemonPreparing && (<div className="express-hint">极速模式需要安装网络组件。 <button className="repair-btn" onClick={handleExpressPrepare} disabled={expressBusy || loadingAction === 'express-prepare'}>{loadingAction === 'express-prepare' ? '处理中...' : '立即准备'}</button></div>)}
              {expressNotice && (<div className="express-notice">{expressNotice}</div>)}
              {expressState && expressState.error && (<div className="error-bar">{expressState.error.message}</div>)}
            </div>
          )}

          {/* ========== 极速模式：已加入房间 ========== */}
          {expressInRoom && expressState && (
            <div className="invite-section">
              <div className="status-indicator"><span className="status-dot" style={{ background: expressState.connectedPath==='p2p'?'var(--accent)':expressState.connectedPath==='relay'?'var(--text-secondary)':'var(--text-weak)' }}/><span>{expressStateLabel(expressState.state, expressBusy)}</span></div>
              {expressState.error && (<div className="error-bar">{expressState.error.message}</div>)}
              {expressState.relayBlocked && (<div className="express-hint warn">当前网络状态不佳，无法支持 P2P 直连，延迟可能较高</div>)}
              {expressState.localIp && (<div className="conn-ip-row"><span className="conn-ip-label">本机 IP</span><span className="conn-ip-value">{expressState.localIp}</span></div>)}
              <div className="express-peers">
                <div className="express-peers-header"><span>房间成员</span><span className="express-peers-count">{(expressState.peers || []).length + 1} 人</span></div>
                {(expressState.peers || []).length > 0 ? (
                  <div className="express-peers-list">
                    {(expressState.peers || []).map((peer,i) => {
                      const peerIp = (peer.netbirdIp || '').split('/')[0]
                      const ping = pingResults[peerIp]
                      return (<div key={peer.id||i} className="express-peer-item">
                        <span className={`express-peer-dot ${peer.connected?'connected':'disconnected'}`}/>
                        <span className="express-peer-name">{peer.name||'未知'}</span>
                        <span className="express-peer-ip">{peer.netbirdIp||''}</span>
                        {peer.connected && peer.path==='p2p' && <span className="express-peer-path">直连</span>}
                        {peer.connected && peer.path==='relay' && <span className="express-peer-path">中继</span>}
                        {peerIp && (<>
                          <button className="peer-ping-btn" onClick={() => handlePingHost(peerIp)} disabled={ping?.loading}>{ping?.loading ? '…' : 'Ping'}</button>
                          {ping?.rttMs !== undefined && <span className={`node-latency ${pingResultClass(ping.rttMs)}`}>{ping.rttMs}ms</span>}
                          {ping?.fail && <span className="node-latency unavailable">{ping.fail}</span>}
                        </>)}
                      </div>)
                    })}
                  </div>
                ) : (<div className="express-peers-empty">等待其他成员加入…</div>)}
              </div>
              {expressRoomCodeRevealed && (<div className="code-result"><div className="code-label">房间码</div><div className="code-box"><span className="code-text">{expressRoomCodeRevealed}</span><button className="copy-btn" onClick={handleExpressCopyCode}>{expressCopied?'已复制':'复制'}</button></div></div>)}
              <div className="express-actions">
                <button className="express-leave-btn" onClick={runDiagnostics} disabled={diagRunning}>诊断</button>
                {(expressState && expressState.disconnected) ? (
                  <button className="express-leave-btn secondary" onClick={handleExpressResume} disabled={expressBusy || loadingAction === 'express-reconnect'}>{loadingAction === 'express-reconnect' ? '处理中...' : '重新连接'}</button>
                ) : (
                  <button className="express-leave-btn secondary" onClick={handleExpressDisconnect} disabled={expressBusy || loadingAction === 'express-disconnect'}>{loadingAction === 'express-disconnect' ? '处理中...' : '断开'}</button>
                )}
                <button className="express-leave-btn danger" onClick={handleExpressLeave} disabled={expressBusy || loadingAction === 'express-leave'}>{loadingAction === 'express-leave' ? '处理中...' : (expressState && expressState.isOwner ? '解散房间' : '离开房间')}</button>
              </div>
            </div>
          )}

          {/* ========== 经典模式：已连接 ========== */}
          {appMode === 'classic' && (isConnected || isConnecting) && (
            <>
              <button className={`power-btn ${status}`} onClick={handleConnect} disabled={isDisabled} onMouseEnter={()=>setHoverDisconnect(true)} onMouseLeave={()=>setHoverDisconnect(false)}>
                <div className="btn-ring" style={{borderColor:st.ring}}><div className="btn-inner">{isConnecting?(<div className="spinner"/>):hoverDisconnect?(<svg width="24" height="24" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.5" strokeLinecap="round"><line x1="18" y1="6" x2="6" y2="18"/><line x1="6" y1="6" x2="18" y2="18"/></svg>):(<svg width="24" height="24" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" strokeLinejoin="round"><polyline points="20 6 9 17 4 12"/></svg>)}</div></div>
              </button>
              <div className="status-block"><div className="status-indicator"><span className="status-dot" style={{background:st.color, boxShadow:`0 0 10px ${st.color}`}}/><span className="status-label" style={{color:st.color}}>{st.label}</span></div>{isConnected && elapsed && (<div className="elapsed">{elapsed}</div>)}</div>
              {isConnected && connDetails && (<div className="conn-info"><div className="conn-ip-row"><span className="conn-ip-label">本机 IP</span><div className="conn-ip-value-group"><span className="conn-ip-value">{connDetails.virtualIP}</span><button className="conn-copy-btn" onClick={handleCopyIP}>{ipCopied?'已复制':'复制'}</button></div></div><p className="conn-desc">您已成功接入局域网，可以开始游戏了</p></div>)}
              {isConnected && (
                <div className="ping-tool">
                  <div className="ping-tool-header">Ping 房间内主机</div>
                  <div className="ping-tool-row">
                    <input type="text" value={classicPingIp} onChange={e => { setClassicPingIp(e.target.value.trim()); setErrorMsg('') }} placeholder="对方虚拟 IP，如 10.10.10.2" maxLength={15} />
                    <button className="peer-ping-btn" onClick={() => handlePingHost(classicPingIp)} disabled={!classicPingIp.trim() || pingResults[classicPingIp]?.loading}>
                      {pingResults[classicPingIp]?.loading ? '…' : 'Ping'}
                    </button>
                  </div>
                  {pingResults[classicPingIp]?.rttMs !== undefined && (<div className={`ping-tool-result ${pingResultClass(pingResults[classicPingIp].rttMs)}`}>{classicPingIp} 可达 · {pingResults[classicPingIp].rttMs}ms</div>)}
                  {pingResults[classicPingIp]?.fail && (<div className="ping-tool-result fail">{classicPingIp} {pingResults[classicPingIp].fail}</div>)}
                  <p className="ping-tool-hint">经典模式没有房间成员名单：向房友询问其虚拟 IP（游戏内通常可见），在此检测连通性与延迟</p>
                  <div className="ping-tool-actions">
                    <button className="peer-ping-btn diag-launch-btn" onClick={runDiagnostics} disabled={diagRunning}>{diagRunning ? '诊断中…' : '一键诊断'}</button>
                  </div>
                </div>
              )}

              {/* 游戏插件面板（文明6 注入等）：已连接房间且插件就绪时显示 */}
              {isConnected && plugins.length > 0 && (
                <div className="plugin-panel">
                  {plugins.map(p => {
                    const ps = pluginStatuses[p.id]
                    const actions = ps?.actions || []
                    const loading = actionLoading[p.id]
                    return (
                      <div key={p.id} className="plugin-card">
                        <div className="plugin-info">
                          <span className="plugin-name">{p.name}</span>
                          {ps && <span className="plugin-status-text">{ps.message}</span>}
                        </div>
                        <div className="plugin-actions">
                          {actions.map(a => (
                            <button
                              key={a.id}
                              className={`plugin-action-btn ${!a.enabled || loading ? 'disabled' : ''}`}
                              disabled={!a.enabled || !!loading}
                              onClick={() => handlePluginAction(p.id, a.id)}
                            >
                              {loading === a.id ? '...' : a.label}
                            </button>
                          ))}
                        </div>
                      </div>
                    )
                  })}
                  {pluginDebug && (
                    <div className="plugin-debug-info">
                      <span>状态: {pluginDebug.state}</span>
                      <span>身份: {pluginDebug.isHost ? '房主' : '加入者'}</span>
                      <span>房主IP: {pluginDebug.hostIP || '(空)'}</span>
                      <span>我的IP: {pluginDebug.myIP || '(空)'}</span>
                    </div>
                  )}
                </div>
              )}
            </>
          )}

          {/* 文明六专属链路选项卡内容（IPv6 直连）：公网直连免虚拟网，
              延迟最优；需双方均有公网 IPv6。选中选项卡时作为模式内容区渲染。 */}
          {ipv6TabSelected && civ6Available && (
            <div className="ipv6-card">
              <div className="ipv6-header">
                <span className="ipv6-title">文明6 · IPv6 直连</span>
                <span className="ipv6-badge">免虚拟网 · 延迟最优</span>
              </div>
              {!(ipv6Status && ipv6Status.active) ? (
                <div className="ipv6-idle">
                  <div className="ipv6-actions">
                    <button
                      className="ipv6-btn primary"
                      onClick={handleIPv6StartHost}
                      disabled={ipv6Busy === 'host'}
                    >
                      {ipv6Busy === 'host' ? '创建中…' : '创建房间（我是房主）'}
                    </button>
                    <div className="ipv6-join-row">
                      <input
                        type="text"
                        value={ipv6JoinCode}
                        onChange={e => { setIpv6JoinCode(e.target.value.toUpperCase()); setErrorMsg('') }}
                        placeholder="粘贴房主的 SGv6- 分享码"
                      />
                      <button
                        className="ipv6-btn"
                        onClick={handleIPv6Join}
                        disabled={ipv6Busy === 'join' || !ipv6JoinCode.trim()}
                      >
                        {ipv6Busy === 'join' ? '加入中…' : '加入房间'}
                      </button>
                    </div>
                  </div>
                  <p className="ipv6-hint">需要双方都有公网 IPv6（大多数家庭宽带已支持）；房主创建后把分享码发给朋友即可</p>
                </div>
              ) : (
                <div className="ipv6-session">
                  <div className="ipv6-status-line">
                    {ipv6Status.isHost ? '房主会话' : `已连接房主 ${ipv6Status.hostAddr}`}
                    {ipv6Status.injected
                      ? (ipv6Status.patchMsg ? ` · ${ipv6Status.patchMsg}` : ' · 已注入')
                      : ' · 等待游戏启动后自动注入'}
                  </div>
                  {ipv6Status.isHost && ipv6Status.shareCode && (
                    <div className="ipv6-share-row">
                      <code className="ipv6-code">{ipv6Status.shareCode}</code>
                      <button className="ipv6-btn" onClick={handleIPv6CopyCode}>
                        {ipv6Copied ? '已复制' : '复制分享码'}
                      </button>
                    </div>
                  )}
                  <button className="ipv6-btn leave" onClick={handleIPv6Leave} disabled={ipv6Busy === 'leave'}>
                    {ipv6Busy === 'leave' ? '结束中…' : '结束会话'}
                  </button>
                </div>
              )}
            </div>
          )}

          {!expressInRoom && !isConnected && !isConnecting && !ipv6TabSelected && (
            <div className="nat-card">
              {natDetecting ? (
                <div className="nat-detecting">
                  <div className="spinner-sm"></div>
                  <span>正在检测 NAT 类型…</span>
                </div>
              ) : natResult ? (
                <div className="nat-result">
                  <div className="nat-header">
                    <span className={`nat-type ${natResult.type}`}>{natTypeLabel(natResult.type)}</span>
                    <button className="nat-redetect-btn" onClick={handleDetectNAT} disabled={loadingAction === 'nat-detect'}>重新检测</button>
                  </div>
                  {natResult.publicIp && (
                    <div className="nat-ip-row">
                      <span className="nat-label">公网地址</span>
                      <span className="nat-value">{natResult.publicIp}:{natResult.publicPort}</span>
                    </div>
                  )}
                  {natResult.suggestion && (
                    <div className="nat-suggestion">{natResult.suggestion}</div>
                  )}
                  {natResult.error && (
                    <div className="nat-error">{natResult.error}</div>
                  )}
                </div>
              ) : (
                <div className="nat-idle">
                  <span className="nat-label">网络环境检测</span>
                  <button className="nat-detect-btn" onClick={handleDetectNAT} disabled={loadingAction === 'nat-detect'}>检测</button>
                </div>
              )}
            </div>
          )}

          {errorMsg && (
            <div className="error-bar">{errorMsg}</div>
          )}
        </div>

        <div className="footer">
          <button className="settings-toggle" onClick={handleCheckUpdate} disabled={loadingAction === 'update'}>
            {loadingAction === 'update' ? (
              <>
                <svg className="icon-spin" width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round"><polyline points="23 4 23 10 17 10"/><polyline points="1 20 1 14 7 14"/><path d="M3.51 9a9 9 0 0 1 14.85-3.36L23 10M1 14l4.64 4.36A9 9 0 0 0 20.49 15"/></svg>
                <span>检查中...</span>
              </>
            ) : (
              <>
                <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round"><polyline points="23 4 23 10 17 10"/><polyline points="1 20 1 14 7 14"/><path d="M3.51 9a9 9 0 0 1 14.85-3.36L23 10M1 14l4.64 4.36A9 9 0 0 0 20.49 15"/></svg>
                <span>更新</span>
                {updateInfo && updateInfo.hasUpdate && <span className="update-badge"></span>}
              </>
            )}
          </button>
          <button className="theme-toggle" onClick={toggleTheme}>
            {theme === 'dark' ? (
              <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round"><circle cx="12" cy="12" r="5"/><line x1="12" y1="1" x2="12" y2="3"/><line x1="12" y1="21" x2="12" y2="23"/><line x1="4.22" y1="4.22" x2="5.64" y2="5.64"/><line x1="18.36" y1="18.36" x2="19.78" y2="19.78"/><line x1="1" y1="12" x2="3" y2="12"/><line x1="21" y1="12" x2="23" y2="12"/><line x1="4.22" y1="19.78" x2="5.64" y2="18.36"/><line x1="18.36" y1="5.64" x2="19.78" y2="4.22"/></svg>
            ) : (
              <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round"><path d="M21 12.79A9 9 0 1 1 11.21 3 7 7 0 0 0 21 12.79z"/></svg>
            )}
            <span>{theme === 'dark' ? '浅色' : '深色'}</span>
          </button>
          <button className="settings-toggle" onClick={() => setShowSettings(!showSettings)}>
            <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
              <circle cx="12" cy="12" r="3"/><path d="M19.4 15a1.65 1.65 0 00.33 1.82l.06.06a2 2 0 010 2.83 2 2 0 01-2.83 0l-.06-.06a1.65 1.65 0 00-1.82-.33 1.65 1.65 0 00-1 1.51V21a2 2 0 01-4 0v-.09A1.65 1.65 0 009 19.4a1.65 1.65 0 00-1.82.33l-.06.06a2 2 0 01-2.83-2.83l.06-.06A1.65 1.65 0 004.68 15a1.65 1.65 0 00-1.51-1H3a2 2 0 010-4h.09A1.65 1.65 0 004.6 9a1.65 1.65 0 00-.33-1.82l-.06-.06a2 2 0 012.83-2.83l.06.06A1.65 1.65 0 009 4.68a1.65 1.65 0 001-1.51V3a2 2 0 014 0v.09a1.65 1.65 0 001 1.51 1.65 1.65 0 001.82-.33l.06-.06a2 2 0 012.83 2.83l-.06.06A1.65 1.65 0 0019.4 9a1.65 1.65 0 001.51 1H21a2 2 0 010 4h-.09a1.65 1.65 0 00-1.51 1z"/>
            </svg>
            <span>{showSettings ? '收起' : '日志'}</span>
          </button>
          <button className="settings-toggle" onClick={() => setShowSponsor(!showSponsor)}>
            <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
              <path d="M20.84 4.61a5.5 5.5 0 00-7.78 0L12 5.67l-1.06-1.06a5.5 5.5 0 00-7.78 7.78l1.06 1.06L12 21.23l7.78-7.78 1.06-1.06a5.5 5.5 0 000-7.78z"/>
            </svg>
            <span>赞助</span>
          </button>
        </div>

        {updateModalOpen && updateInfo && (
          <div className="modal-overlay">
            <div className="modal-dialog">
              {updateInfo.error ? (
                <>
                  <div className="modal-title">检查更新失败</div>
                  <div className="modal-text">{updateInfo.error}</div>
                  <div className="modal-actions">
                    <button className="modal-btn" onClick={() => setUpdateModalOpen(false)}>关闭</button>
                    <button className="modal-btn primary" onClick={() => { BrowserOpenURL('https://virdy.cn') }}>访问官网</button>
                  </div>
                </>
              ) : updateInfo.hasUpdate ? (
                <>
                  <div className="modal-title">发现新版本</div>
                  <div className="modal-text">{'当前版本 ' + (updateInfo.currentVersion || '') + ' → 最新版本 ' + (updateInfo.latestVersion || '')}</div>
                  {updateInfo.releaseNotes && <div className="update-notes">{updateInfo.releaseNotes}</div>}
                  {updating ? (
                    <div className="update-progress-section">
                      <div className="update-progress-bar"><div className="update-progress-fill" style={{width: updateProgress + '%'}}></div></div>
                      <div className="update-progress-text">{updateProgress}%</div>
                    </div>
                  ) : (
                    <div className="modal-actions">
                      <button className="modal-btn" onClick={() => setUpdateModalOpen(false)}>稍后</button>
                      <button className="modal-btn primary" onClick={handlePerformUpdate}>立即更新</button>
                    </div>
                  )}
                </>
              ) : (
                <>
                  <div className="modal-title">已是最新版本</div>
                  <div className="modal-text">{'当前版本 ' + (updateInfo.currentVersion || '') + ' 已是最新'}</div>
                  <div className="modal-actions">
                    <button className="modal-btn primary" onClick={() => setUpdateModalOpen(false)}>确定</button>
                  </div>
                </>
              )}
            </div>
          </div>
        )}

        {leaveConfirmOpen && (
          <div className="modal-overlay">
            <div className="modal-dialog">
              <div className="modal-title">解散房间</div>
              <div className="modal-text">你是房主，解散后所有成员都会被断开。确定要解散房间吗？</div>
              <div className="modal-actions">
                <button
                  className="modal-btn"
                  onClick={() => setLeaveConfirmOpen(false)}
                  disabled={loadingAction === 'express-leave'}
                >
                  取消
                </button>
                <button
                  className="modal-btn danger"
                  onClick={doExpressLeave}
                  disabled={expressBusy || loadingAction === 'express-leave'}
                >
                  {loadingAction === 'express-leave' ? '处理中...' : '解散'}
                </button>
              </div>
            </div>
          </div>
        )}

        {showSettings && (
          <div className="settings-panel">
            <div className="settings-inner">
              <div className="field">
                <label>运行日志</label>
                <button className="log-btn" onClick={handleOpenLogs}>
                  打开日志
                </button>
              </div>
              {appMode === 'express' && (
                <div className="field">
                  <label>Room API 地址（高级）</label>
                  <input
                    type="text"
                    value={expressRoomApiUrl}
                    onChange={e => { setExpressRoomApiUrl(e.target.value); setSettingsSaved(false) }}
                    placeholder="https://legengen.top"
                    maxLength={256}
                  />
                  <button
                    className="log-btn"
                    style={{ marginTop: 6 }}
                    disabled={!expressNickname.trim()}
                    onClick={async () => {
                      try {
                        await SaveExpressSettings(expressRoomApiUrl.trim(), expressNickname.trim())
                        setSettingsSaved(true)
                        setTimeout(() => setSettingsSaved(false), 2500)
                      } catch (e) { setErrorMsg(String(e)) }
                    }}
                  >
                    {settingsSaved ? '已保存' : '保存设置'}
                  </button>
                </div>
              )}
            </div>
          </div>
        )}

        {aboutInfo && (
          <div className="info-panel">
            <div className="info-inner">
              <div className="info-header">
                <span className="info-title">关于 {aboutInfo.appName}</span>
                <span className="info-version">v{aboutInfo.appVersion}</span>
              </div>
              <div className="info-body">
                <div className="info-row">
                  <span className="info-label">作者</span>
                  <span className="info-value">{aboutInfo.appAuthor}</span>
                </div>
                <div className="info-row">
                  <span className="info-label">GitHub</span>
                  <a className="info-link" href="#" onClick={(e) => { e.preventDefault(); BrowserOpenURL(aboutInfo.appURL) }}>{aboutInfo.appURL}</a>
                </div>
                <div className="info-row">
                  <span className="info-label">Bilibili</span>
                  <a className="info-link" href="#" onClick={(e) => { e.preventDefault(); BrowserOpenURL(aboutInfo.bilibiliURL) }}>{aboutInfo.bilibiliURL}</a>
                </div>
                <div className="info-row">
                  <span className="info-label">引擎</span>
                  <span className="info-value">
                    {appMode === 'express' ? ('Powered by wireguard') : (
                      <>
                        Powered by n2n
                        {aboutInfo.n2nFound && aboutInfo.n2nVersion && (
                          <span className="engine-version-badge">
                            v{aboutInfo.n2nVersion}
                            {aboutInfo.n2nNeedsUpgrade ? (
                              <span className="engine-version-tag tag-upgrade">需升级</span>
                            ) : (
                              <span className="engine-version-tag tag-latest">最新</span>
                            )}
                          </span>
                        )}
                        {!aboutInfo.n2nFound && (
                          <span className="engine-version-badge">
                            <span className="engine-version-tag tag-missing">未找到</span>
                          </span>
                        )}
                      </>
                    )}
                  </span>
                </div>
                <div className="info-row">
                  <span className="info-label">网卡</span>
                  <span className="info-value">
                    TAP-Windows Adapter V9
                    {aboutInfo.tapAdapterFound && aboutInfo.tapVersion && (
                      <span className="engine-version-badge">
                        v{aboutInfo.tapVersion}
                        {aboutInfo.tapNeedsUpgrade ? (
                          <span className="engine-version-tag tag-upgrade">需升级</span>
                        ) : (
                          <span className="engine-version-tag tag-latest">最新</span>
                        )}
                      </span>
                    )}
                    {!aboutInfo.tapAdapterFound && (
                      <span className="engine-version-badge">
                        <span className="engine-version-tag tag-missing">未安装</span>
                      </span>
                    )}
                  </span>
                </div>
                <p className="info-tip">如果使用中遇到任何问题，欢迎联系作者解决</p>
                <div className="info-row">
                  <span className="info-label">QQ群</span>
                  <span className="info-value">1105343393</span>
                </div>
              </div>
            </div>
          </div>
        )}

        {showSponsor && aboutInfo && (
          <div className="modal-overlay" onClick={() => setShowSponsor(false)}>
            <div className="modal-dialog" onClick={(e) => e.stopPropagation()}>
              <div className="modal-header">
                <span className="modal-title">支持开发</span>
                <button className="modal-close" onClick={() => setShowSponsor(false)}>
                  <svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round"><line x1="18" y1="6" x2="6" y2="18"/><line x1="6" y1="6" x2="18" y2="18"/></svg>
                </button>
              </div>
              <div className="modal-body">
                <p className="sponsor-text">如果这个项目帮助你和朋友顺利联机，欢迎支持该项目</p>
                <div className="sponsor-usage">
                  <span className="sponsor-usage-label">赞助费用将用于：</span>
                  <ul className="sponsor-list">
                    <li>节点服务器</li>
                    <li>网络带宽</li>
                    <li>域名与基础设施</li>
                    <li>后续开发</li>
                  </ul>
                </div>
                <div className="modal-actions">
                  <button className="modal-btn" onClick={() => setShowSponsor(false)}>关闭</button>
                  <button className="modal-btn primary" onClick={() => { BrowserOpenURL(aboutInfo.sponsorURL) }}>赞助支持</button>
                </div>
              </div>
            </div>
          </div>
        )}

        {/* ========== 联机诊断面板（docs/DIAGNOSTICS_DESIGN.md：四态符号 + 一键修复 + 复制报告） ========== */}
        {diagOpen && (
          <div className="modal-overlay" onClick={() => { if (!diagRunning) setDiagOpen(false) }}>
            <div className="modal-dialog diag-dialog" onClick={(e) => e.stopPropagation()}>
              <div className="modal-header">
                <span className="modal-title">联机诊断{diagRunning ? '（检测中…）' : ''}</span>
                <button className="modal-close" onClick={() => { if (!diagRunning) setDiagOpen(false) }}>
                  <svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round"><line x1="18" y1="6" x2="6" y2="18"/><line x1="6" y1="6" x2="18" y2="18"/></svg>
                </button>
              </div>
              <div className="modal-body diag-body">
                {diagMeta && <div className="diag-meta">{diagMeta}</div>}
                {diagItems.length === 0 && (<div className="diag-empty">{diagRunning ? '正在检查，请稍候…' : '暂无结果'}</div>)}
                {diagItems.map(item => (
                  <div key={item.id} className={`diag-item verdict-${diagVerdictClass(item.verdict)}`}>
                    <div className="diag-item-head">
                      <span className={`diag-symbol ${diagVerdictClass(item.verdict)}`}>{diagVerdictSymbol(item.verdict)}</span>
                      <span className="diag-title">{item.title}</span>
                      {item.fixAction && item.verdict !== 'PASS' && (
                        <button className="diag-fix-btn" onClick={() => handleDiagFix(item)} disabled={diagFixing}>
                          {diagFixing ? '修复中…' : '一键修复'}
                        </button>
                      )}
                    </div>
                    <div className="diag-detail">{item.detail}</div>
                    {item.evidence && <div className="diag-evidence">{item.evidence}</div>}
                    {item.fixSuggestion && item.verdict !== 'PASS' && <div className="diag-fix">{item.fixSuggestion}</div>}
                  </div>
                ))}
                {!diagRunning && diagItems.length > 0 && (
                  <div className="diag-summary">
                    <span className="diag-summary-label">结论</span>
                    {diagSummary}
                  </div>
                )}
              </div>
              {!diagRunning && (
                <div className="modal-actions diag-actions">
                  <button className="modal-btn" onClick={() => setDiagOpen(false)}>关闭</button>
                  <button className="modal-btn" onClick={runDiagnostics}>重新诊断</button>
                  <button className="modal-btn primary" onClick={handleDiagCopy} disabled={!diagText}>{diagCopied ? '已复制' : '复制报告'}</button>
                </div>
              )}
            </div>
          </div>
        )}
      </div>
    </div>
  )
}

export default App