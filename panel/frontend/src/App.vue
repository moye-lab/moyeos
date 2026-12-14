<script setup lang="ts">
import { onBeforeUnmount, onMounted, ref } from 'vue'
import iconCenter from './assets/icons/moyeos-center.png'
import iconMihomo from './assets/icons/moyeos-mihomo-manager.png'
import iconDocker from './assets/icons/moyeos-docker-manager.png'
import iconAdguard from './assets/icons/moyeos-adguard-manager.png'
import iconWireguard from './assets/icons/moyeos-wireguard-manager.png'
import iconBrowser from './assets/icons/moyeos-browser.png'
import iconTerminal from './assets/icons/moyeos-terminal.png'
import iconFiles from './assets/icons/moyeos-files.png'
// 商店卡片真实图标：按 id 映射自有图标资产（与桌面同一套，
// Docker 鲸鱼/Mihomo 猫/AdGuard 盾/WireGuard 六边形），不改
// catalog.json 免重签；无映射的条目回退字母头像。
const storeIcons: Record<string, string> = {
  'moyeos-center': iconCenter,
  'moyeos-mihomo-manager': iconMihomo,
  'moyeos-docker-manager': iconDocker,
  'moyeos-adguard-manager': iconAdguard,
  'moyeos-wireguard-manager': iconWireguard,
  'apt-firefox-esr': iconBrowser,
  'apt-file-roller': iconFiles,
  'apt-mousepad': iconTerminal,
  'docker-adguardhome': iconAdguard,
}
function storeIcon(i: StoreItem): string | null {
  if (storeIcons[i.id]) return storeIcons[i.id]
  if (i.kind === 'docker') return iconDocker
  return null
}

interface NetworkState {
  initialized: boolean; interfaces_configured: boolean; wan_assigned: boolean
  lan_assigned: boolean; dhcp_enabled: boolean; dnsmasq_generated: boolean
  nftables_generated: boolean; generated_files_verified: boolean; reasons: string[]
  mode: string; management_ip?: string; gateway?: string; bypass_interface?: string
  dns_mode?: string; dns_service: string; nat_configured: boolean; forwarding_configured: boolean
}
interface Health {
  status: string; name: string; version: string; setup_required: boolean
  account_setup_done: boolean; network_initialized: boolean; network: NetworkState; time: string
}
interface SystemInfo {
  name: string; version: string; hostname: string; os_name: string
  os_version: string; kernel: string; arch: string; uptime_seconds: number
}
interface Usage { total_bytes: number; used_bytes: number; available_bytes: number; used_percent: number }
interface Resources { cpu_percent: number; memory: Usage; disk: Usage & { mount: string } }
interface InterfaceInfo {
  name: string; up: boolean; mac: string; ips: string[]; rx_bytes: number; tx_bytes: number
  role: string; owner: string
}
interface NetdStatus {
  version: string; setup_done: boolean; account_setup_done: boolean
  network_initialized: boolean; network: NetworkState
  config_version: number; uptime_seconds: number
  pending_apply?: PendingApply
  apply_in_progress?: boolean
}
interface UpgradablePackage { name: string; candidate: string; current?: string; arch?: string }
interface UpdateStatus {
  version: string; checked_at?: string; upgradable: number
  packages: UpgradablePackage[]; reboot_required: boolean; note?: string
}

type PageId =
  | 'overview' | 'interfaces' | 'wanlan' | 'dhcp' | 'dns' | 'firewall' | 'nat'
  | 'portforward' | 'routing' | 'vlan' | 'bridge' | 'devices' | 'traffic'
  | 'diagnostics' | 'apps' | 'system'

const pages: { id: PageId; label: string; planned: string }[] = [
  { id: 'overview', label: '系统概览', planned: '' },
  { id: 'interfaces', label: '网络接口', planned: '' },
  { id: 'wanlan', label: 'WAN/LAN', planned: '' },
  { id: 'dhcp', label: 'DHCP', planned: '' },
  { id: 'dns', label: 'DNS', planned: '' },
  { id: 'firewall', label: '防火墙', planned: '' },
  { id: 'nat', label: 'NAT', planned: '' },
  { id: 'portforward', label: '端口转发', planned: '' },
  { id: 'routing', label: '路由管理', planned: '' },
  { id: 'vlan', label: 'VLAN', planned: '' },
  { id: 'bridge', label: '网桥', planned: '' },
  { id: 'devices', label: '在线设备', planned: '' },
  { id: 'traffic', label: '流量监控', planned: '' },
  { id: 'diagnostics', label: '网络诊断', planned: '' },
  { id: 'apps', label: '应用商店', planned: '' },
  { id: 'system', label: '系统管理', planned: '' },
]

const view = ref<'loading' | 'setup' | 'network-wizard' | 'login' | 'center'>('loading')
const wizardSkipped = ref(false)
const wizardMsg = ref('')
const page = ref<PageId>(new URLSearchParams(location.search).get('page') === 'apps' ? 'apps' : 'overview')
const connected = ref(false)
const lastError = ref('')
const health = ref<Health | null>(null)
const info = ref<SystemInfo | null>(null)
const resources = ref<Resources | null>(null)
const interfaces = ref<InterfaceInfo[]>([])
const netd = ref<NetdStatus | null>(null)
const netdError = ref('')
const password = ref('')
const confirm = ref('')
const authError = ref('')
const setupNote = ref('')
let timer: number | undefined

class ApiError extends Error {
  status: number
  code: string
  constructor(status: number, message: string, code = '') {
    super(message); this.status = status; this.code = code
  }
}

const localToken = (() => {
  const q = new URLSearchParams(location.search).get('local_token')
  if (q) sessionStorage.setItem('moyeos_local_token', q)
  return q || sessionStorage.getItem('moyeos_local_token') || ''
})()
async function fetchJSON<T>(path: string, init?: RequestInit): Promise<T> {
  const headers = new Headers(init?.headers)
  if (localToken) headers.set('X-MoyeOS-Local-Token', localToken)
  const res = await fetch(path, { ...init, headers })
  const body = await res.json().catch(() => ({}))
  if (!res.ok) {
    const msg = (body as any)?.error?.message ?? `${path} 返回 ${res.status}`
    throw new ApiError(res.status, msg, (body as any)?.error?.code ?? '')
  }
  return body as T
}

// 慢机器上一次 refresh 可能跑好几秒（TCG 实测）：3 秒定时器若再叠
// 一个，后完成的那个会把人从向导里踢回 Center / 重置向导步骤。
// 重入直接跳过；在向导里时 refresh 也不许改 view。
let refreshing = false
async function refresh() {
  if (refreshing) return
  refreshing = true
  try {
    health.value = await fetchJSON<Health>('/api/v1/health')
    connected.value = true
    if (health.value.setup_required) { view.value = 'setup'; return }
    const [i, r, n] = await Promise.all([
      fetchJSON<SystemInfo>('/api/v1/system/info'),
      fetchJSON<Resources>('/api/v1/system/resources'),
      fetchJSON<{ interfaces: InterfaceInfo[] }>('/api/v1/network/interfaces'),
    ])
    info.value = i; resources.value = r; interfaces.value = n.interfaces
    for (const [k, v] of [['cpu', r.cpu_percent], ['mem', r.memory.used_percent], ['disk', r.disk.used_percent]] as const) {
      hist.value[k] = [...hist.value[k].slice(-59), v]
    }
    const now = Date.now()
    trafficRows.value = n.interfaces.map(iface => {
      const prev = prevCounters.get(iface.name)
      const dt = prev ? Math.max(0.001, (now - prev.t) / 1000) : 0
      const row = {
        name: iface.name, rx: iface.rx_bytes, tx: iface.tx_bytes,
        rxRate: prev && dt ? Math.max(0, (iface.rx_bytes - prev.rx) / dt) : 0,
        txRate: prev && dt ? Math.max(0, (iface.tx_bytes - prev.tx) / dt) : 0,
      }
      prevCounters.set(iface.name, { rx: iface.rx_bytes, tx: iface.tx_bytes, t: now })
      return row
    })
    if (view.value !== 'network-wizard') view.value = 'center'
    lastError.value = ''
    try {
      netd.value = await fetchJSON<NetdStatus>('/api/v1/netd/status')
      netdError.value = ''
    } catch (e) {
      netd.value = null
      netdError.value = e instanceof Error ? e.message : String(e)
    }
    // 账号已创建但网络未初始化：进入 WAN/LAN 向导（可跳过，
    // 跳过仅本次会话；绝不把账号完成当作路由已初始化）。
    // 有待确认窗口时绝不把人塞进向导：先在 Center 顶部处理确认/回滚。
    if (view.value !== 'network-wizard' && netd.value && !netd.value.network_initialized && !netd.value.pending_apply && !wizardSkipped.value) {
      await prepareWizard()
    }
    // 桌面左栏「应用中心」/未安装 Manager 留的便签（回环 intent）：
    // 在 Center 里就跳到那一页；向导中途不抢。
    if (view.value === 'center') {
      try {
        const it = await fetchJSON<{ page: string }>('/api/v1/desktop/intent')
        if (it.page) openPage(it.page as PageId)
      } catch { /* intent 是锦上添花，取不到不影响 Center */ }
      ensureStoreLoaded()
    }
  } catch (e) {
    if (e instanceof ApiError && e.status === 401) { view.value = 'login'; return }
    if (e instanceof ApiError && e.status === 409) { view.value = 'setup'; return }
    connected.value = false
    lastError.value = e instanceof Error ? e.message : String(e)
  } finally {
    refreshing = false
  }
}

async function submitSetup() {
  authError.value = ''
  try {
    const res = await fetchJSON<any>('/api/v1/setup', {
      method: 'POST', headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ password: password.value, confirm: confirm.value }),
    })
    if (!res.system_password_set) {
      setupNote.value = '管理员密码已创建，但系统账号密码设置失败（netd 未响应），请检查 moyeos-netd 服务。'
    }
    // 账号初始化完成不等于网络初始化完成；下一步是 WAN/LAN 向导。
    wizardSkipped.value = false
    if (!res.network_initialized) {
      setupNote.value = (setupNote.value ? setupNote.value + ' ' : '') +
        '账号已创建，网络尚未初始化：请在向导中选择网络模式（单网卡也能做旁路由）。'
    }
    password.value = ''; confirm.value = ''
    await refresh()
  } catch (e) {
    authError.value = e instanceof Error ? e.message : String(e)
  }
}

async function submitLogin() {
  authError.value = ''
  try {
    await fetchJSON('/api/v1/login', {
      method: 'POST', headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ password: password.value }),
    })
    password.value = ''
    await refresh()
  } catch (e) {
    authError.value = e instanceof Error ? e.message : String(e)
  }
}

async function logout() {
  await fetchJSON('/api/v1/logout', { method: 'POST' }).catch(() => undefined)
  view.value = 'login'
}

function formatRate(bps: number): string {
  if (bps < 1024) return bps.toFixed(0) + ' B/s'
  if (bps < 1024 * 1024) return (bps / 1024).toFixed(1) + ' KB/s'
  return (bps / 1024 / 1024).toFixed(1) + ' MB/s'
}
function formatBytes(bytes: number): string {
  if (!Number.isFinite(bytes) || bytes < 0) return '-'
  const units = ['B', 'KB', 'MB', 'GB', 'TB']
  let value = bytes; let unit = 0
  while (value >= 1024 && unit < units.length - 1) { value /= 1024; unit++ }
  return `${value.toFixed(unit === 0 ? 0 : 2)} ${units[unit]}`
}

function formatUptime(seconds: number): string {
  const d = Math.floor(seconds / 86400)
  const h = Math.floor((seconds % 86400) / 3600)
  const m = Math.floor((seconds % 3600) / 60)
  if (d > 0) return `${d} 天 ${h} 小时 ${m} 分钟`
  if (h > 0) return `${h} 小时 ${m} 分钟`
  return `${m} 分钟`
}


interface PortForward { name: string; proto: string; wan_port: number; lan_ip: string; lan_port: number; enabled: boolean }
interface FirewallRule { name: string; direction: string; action: string; proto?: string; src_ip?: string; dst_port?: number; enabled: boolean }
interface StaticRoute { destination: string; gateway: string; interface?: string }
interface VlanCfg { parent: string; id: number; address?: string }
interface BridgeCfg { name: string; members: string[]; address?: string }
interface NetConfig {
  version: number
  mode?: string
  bypass?: { interface: string; address: string; gateway: string; dns_mode: string }
  interfaces: { name: string; role: string; ipv4: { mode: string; address?: string; gateway?: string; dns?: string[] } }[]
  dhcp: { enabled: boolean; pool_start?: string; pool_end?: string; lease_seconds?: number }
  dns: { upstreams?: string[] }
  nat_enabled: boolean
  firewall_enabled: boolean
  port_forwards?: PortForward[]
  firewall_rules?: FirewallRule[]
  static_routes?: StaticRoute[]
  ipv6: { enabled: boolean; lan_prefix?: string; ra_enabled: boolean }
  vlans?: VlanCfg[]
  bridges?: BridgeCfg[]
  failover: { enabled: boolean; check_target?: string }
}
interface Device { ip: string; mac: string; hostname?: string; source: string; expires?: number }
interface AppEntry {
  manifest: { id: string; name: string; version: string; description?: string; permissions?: string[] }
  program_path: string
  installed_at: string
  preinstalled?: boolean
}
const netConfig = ref<NetConfig | null>(null)
const wanName = ref('')
const lanName = ref('')
const lanAddress = ref('192.168.50.1/24')
const poolStart = ref('192.168.50.100')
const poolEnd = ref('192.168.50.200')
const upstreamDns = ref('223.5.5.5')
const netMsg = ref('')
const netBusy = ref(false)
const apps = ref<AppEntry[]>([])
const appMsg = ref('')
const wan2Name = ref('')
const failoverEnabled = ref(false)
const ipv6Enabled = ref(false)
const ipv6Prefix = ref('fd00:50::/64')
const portForwards = ref<PortForward[]>([])
const fwRules = ref<FirewallRule[]>([])
const staticRoutes = ref<StaticRoute[]>([])
const vlans = ref<VlanCfg[]>([])
const bridges = ref<BridgeCfg[]>([])
const devices = ref<Device[]>([])
const devicesMsg = ref('')
const firewallText = ref('')
const diagKind = ref('ping')
const diagTarget = ref('223.5.5.5')
const diagOut = ref('')
const diagBusy = ref(false)
const newPf = ref<PortForward>({ name: '', proto: 'tcp', wan_port: 8080, lan_ip: '', lan_port: 80, enabled: true })
const newFw = ref<FirewallRule>({ name: '', direction: 'input', action: 'accept', proto: 'tcp', src_ip: '', dst_port: 0, enabled: true })
const newRoute = ref<StaticRoute>({ destination: '', gateway: '', interface: '' })
const newVlan = ref<VlanCfg>({ parent: '', id: 10, address: '' })
const newBridge = ref({ name: 'br0', members: '', address: '' })
const trafficRows = ref<{ name: string; rxRate: number; txRate: number; rx: number; tx: number }[]>([])
let prevCounters = new Map<string, { rx: number; tx: number; t: number }>()
const hist = ref<{ cpu: number[]; mem: number[]; disk: number[] }>({ cpu: [], mem: [], disk: [] })
// sparkline：真实采样历史（3 秒一点、留 60 点=3 分钟）。按实际
// 范围缩放——内存/磁盘常年近恒定，0-100 画出来必然是平线；
// 卡片脚注标注范围，缩放不冒充波动幅度。
function sparkPts(vals: number[]): [number, number][] {
  if (vals.length < 2) return []
  const lo0 = Math.min(...vals), hi0 = Math.max(...vals)
  const pad = Math.max(2, (hi0 - lo0) * 0.3)
  const lo = Math.max(0, lo0 - pad), hi = Math.min(100, hi0 + pad)
  return vals.map((v, i) => [(i / (vals.length - 1)) * 100,
    33 - ((v - lo) / Math.max(1, hi - lo)) * 30])
}
function spark(vals: number[]): string {
  return sparkPts(vals).map(p => `${p[0].toFixed(1)},${p[1].toFixed(1)}`).join(' ')
}
function sparkArea(vals: number[]): string {
  const pts = sparkPts(vals)
  if (!pts.length) return ''
  return `0,36 ${spark(vals)} 100,36`
}
function sparkLastY(vals: number[]): number {
  const pts = sparkPts(vals)
  return pts.length ? pts[pts.length - 1][1] : 18
}
function sparkRange(vals: number[]): string {
  if (vals.length < 2) return '采样中…'
  return `3 分钟 ${Math.min(...vals).toFixed(0)}–${Math.max(...vals).toFixed(0)}%`
}
function totalRate() {
  return trafficRows.value.reduce((a, r) => ({ rx: a.rx + r.rxRate, tx: a.tx + r.txRate }), { rx: 0, tx: 0 })
}

async function loadNetConfig() {
  try {
    const cfg = await fetchJSON<NetConfig>('/api/v1/network/config')
    netConfig.value = cfg
    const wan = cfg.interfaces.find(i => i.role === 'wan')
    const wan2 = cfg.interfaces.find(i => i.role === 'wan2')
    const lan = cfg.interfaces.find(i => i.role === 'lan')
    if (wan) wanName.value = wan.name
    wan2Name.value = wan2?.name ?? ''
    failoverEnabled.value = !!cfg.failover?.enabled
    ipv6Enabled.value = !!cfg.ipv6?.enabled
    if (cfg.ipv6?.lan_prefix) ipv6Prefix.value = cfg.ipv6.lan_prefix
    portForwards.value = cfg.port_forwards ?? []
    fwRules.value = cfg.firewall_rules ?? []
    staticRoutes.value = cfg.static_routes ?? []
    vlans.value = cfg.vlans ?? []
    bridges.value = cfg.bridges ?? []
    if (lan) { lanName.value = lan.name; if (lan.ipv4.address) lanAddress.value = lan.ipv4.address }
    if (cfg.dhcp.pool_start) poolStart.value = cfg.dhcp.pool_start
    if (cfg.dhcp.pool_end) poolEnd.value = cfg.dhcp.pool_end
    if (cfg.dns.upstreams?.length) upstreamDns.value = cfg.dns.upstreams.join(', ')
  } catch (e) {
    netMsg.value = e instanceof Error ? e.message : String(e)
  }
}

async function loadApps() {
  try {
    const res = await fetchJSON<{ apps: AppEntry[] }>('/api/v1/apps')
    apps.value = res.apps
  } catch (e) {
    appMsg.value = e instanceof Error ? e.message : String(e)
  }
}

interface StoreItem { id: string; kind: string; name: string; desc: string; version: string; size: string; source?: string; category: string; warning?: string; ports?: string[]; installed: boolean; installed_version?: string }
// 来源标签（诚实标注）：后端按 kind 下发 source；旧后端/旧目录
// 没给时前端按 kind 推导，文案与后端 internal/store 一致。
const storeSourceByKind: Record<string, string> = {
  bundle: '系统预置 · 离线秒装',
  apt: '在线下载 · Debian仓库',
  docker: '在线下载 · Docker镜像',
  binary: '在线下载 · 二进制',
}
function storeItemSource(i: StoreItem): string {
  return i.source || storeSourceByKind[i.kind] || ''
}
const storeItems = ref<StoreItem[]>([])
const storeCats = ref<string[]>([])
const storeCat = ref('全部')
const storeQuery = ref('')
const storeIndexState = ref('')
// 目录实际来源/同步信息（后端 catalog 响应；字段缺失时按 index_state 推导，
// 不把没同步过的内置目录说成在线目录）。
const storeSource = ref('')
const storeSyncedAt = ref('')
const storeCatalogVersion = ref('')
const storeRefreshing = ref(false)
const storeBusy = ref('')
const storeState = ref<'idle' | 'loading' | 'ready' | 'error'>('idle')
const storeError = ref('')
const storeWarning = ref('')
function storeSourceLabel(): string {
  if (storeState.value === 'loading' && !storeSource.value && !storeIndexState.value) return '正在获取目录…'
  const s = storeSource.value.toLowerCase()
  if (s.includes('gitea')) return '在线目录 · Gitea'
  if (s.includes('github')) return '在线目录 · GitHub'
  if (s.includes('cache')) return '缓存目录'
  if (s.includes('bundled') || s.includes('builtin') || s.includes('built-in')) return '内置目录'
  if (s.includes('online') || s.includes('remote') || s === 'verified') return '在线目录'
  if (s) return storeSource.value
  // 无 source 字段（旧后端）：按索引状态推导实际在用的目录。
  const st = storeIndexState.value
  if (st === 'verified') return '在线目录'
  if (st === 'cached-offline') return '缓存目录'
  if (st.endsWith('-bundled')) return '内置目录'
  return st || '未获取'
}
function storeSyncLabel(): string {
  const raw = storeSyncedAt.value
  if (!raw || raw === '0') return '未同步'
  const n = Number(raw)
  const d = Number.isFinite(n) && n > 0 ? new Date(n < 1e12 ? n * 1000 : n) : new Date(raw)
  return Number.isNaN(d.getTime()) ? raw : d.toLocaleString('zh-CN', { hour12: false })
}
async function loadStore(refresh = false) {
  if (storeState.value === 'loading') return
  storeState.value = 'loading'; storeError.value = ''
  if (refresh) storeRefreshing.value = true
  try {
    const res = await fetchJSON<any>('/api/v1/store/catalog' + (refresh ? '?refresh=1' : ''))
    storeItems.value = Array.isArray(res.items) ? res.items : []
    storeCats.value = Array.isArray(res.categories) ? res.categories : []
    storeIndexState.value = res.index_state ?? ''
    storeSource.value = String(res.source ?? res.index_source ?? res.catalog_source ?? res.provider ?? '')
    storeSyncedAt.value = String(res.synced_at ?? res.last_sync_at ?? res.last_synced_at ?? res.last_sync ?? res.fetched_at ?? res.updated_at ?? '')
    storeCatalogVersion.value = String(res.catalog_version ?? res.index_version ?? '')
    storeWarning.value = res.warning ?? ''
    if (storeItems.value.length === 0) {
      storeState.value = 'error'
      storeError.value = '目录返回为空（内置目录不应为空），请检查 moyeos-panel / moyeos-netd 服务后重试。'
      return
    }
    storeState.value = 'ready'
  } catch (e) {
    storeState.value = 'error'
    storeError.value = e instanceof Error ? e.message : String(e)
  } finally {
    storeRefreshing.value = false
  }
}
// 直达入口（?page=apps，moyeos-store 独立窗口）不经过 openPage，
// 登录前也加载不了：进入 Center 后若当前页是商店且还没加载过，补加载。
function ensureStoreLoaded() {
  if (page.value === 'apps' && storeState.value === 'idle') {
    void loadApps(); void loadStore()
  }
}
function storeFiltered() {
  return storeItems.value.filter(i =>
    (storeCat.value === '全部' || i.category === storeCat.value) &&
    (i.name + i.desc + i.id + storeItemSource(i)).toLowerCase().includes(storeQuery.value.toLowerCase()))
}
async function storeOp(op: string, item: StoreItem) {
  if (op === 'uninstall' && !window.confirm(`卸载 ${item.name}？数据默认保留。`)) return
  storeBusy.value = item.id; appMsg.value = `${item.name} ${op === 'install' ? '安装' : op === 'upgrade' ? '升级' : '卸载'}中…`
  try {
    const job = await fetchJSON<any>(`/api/v1/store/${op}`, { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ id: item.id }) })
    for (let i = 0; i < 600; i++) {
      await new Promise(r => setTimeout(r, 2000))
      const j = await fetchJSON<any>(`/api/v1/store/job?id=${job.id}`)
      if (j.state === 'done') { appMsg.value = `${item.name} 操作完成，桌面图标将自动刷新。`; break }
      if (j.state === 'failed') { appMsg.value = `失败：${j.error}`; break }
    }
    await loadStore(); await loadApps()
  } catch (e) { appMsg.value = e instanceof Error ? e.message : String(e) }
  storeBusy.value = ''
}
function buildConfig(): NetConfig {
  const ifaces: NetConfig['interfaces'] = [
    { name: wanName.value, role: 'wan', ipv4: { mode: 'dhcp' } },
    { name: lanName.value, role: 'lan', ipv4: { mode: 'static', address: lanAddress.value } },
  ]
  if (wan2Name.value) ifaces.push({ name: wan2Name.value, role: 'wan2', ipv4: { mode: 'dhcp' } })
  return {
    version: 1,
    interfaces: ifaces,
    dhcp: { enabled: true, pool_start: poolStart.value, pool_end: poolEnd.value, lease_seconds: 86400 },
    dns: { upstreams: upstreamDns.value.split(/[\s,]+/).filter(Boolean) },
    nat_enabled: true,
    firewall_enabled: true,
    port_forwards: portForwards.value,
    firewall_rules: fwRules.value,
    static_routes: staticRoutes.value,
    ipv6: { enabled: ipv6Enabled.value, lan_prefix: ipv6Prefix.value, ra_enabled: ipv6Enabled.value },
    vlans: vlans.value,
    bridges: bridges.value,
    failover: { enabled: failoverEnabled.value, check_target: '223.5.5.5' },
  }
}

async function loadDevices() {
  try {
    const res = await fetchJSON<{ devices: Device[] }>('/api/v1/network/devices')
    devices.value = res.devices
    devicesMsg.value = ''
  } catch (e) {
    devicesMsg.value = e instanceof Error ? e.message : String(e)
  }
}

async function loadFirewall() {
  try {
    const res = await fetchJSON<{ rules: string; error?: string }>('/api/v1/network/firewall')
    firewallText.value = res.rules || `（无规则：${res.error ?? 'nft 表不存在，尚未应用网络配置'}）`
  } catch (e) {
    firewallText.value = e instanceof Error ? e.message : String(e)
  }
}

async function runDiagnose() {
  diagBusy.value = true
  diagOut.value = '诊断中…'
  try {
    const res = await fetchJSON<{ ok: boolean; output: string }>('/api/v1/network/diagnose', {
      method: 'POST', headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ kind: diagKind.value, target: diagTarget.value }),
    })
    diagOut.value = `${res.ok ? '成功' : '失败'}\n${res.output}`
  } catch (e) {
    diagOut.value = e instanceof Error ? e.message : String(e)
  } finally {
    diagBusy.value = false
  }
}

function addPortForward() {
  if (!newPf.value.name || !newPf.value.lan_ip) return
  portForwards.value.push({ ...newPf.value, wan_port: Number(newPf.value.wan_port), lan_port: Number(newPf.value.lan_port) })
  newPf.value = { name: '', proto: 'tcp', wan_port: 8080, lan_ip: '', lan_port: 80, enabled: true }
}
function addFwRule() {
  if (!newFw.value.name) return
  fwRules.value.push({ ...newFw.value, dst_port: Number(newFw.value.dst_port) || undefined })
  newFw.value = { name: '', direction: 'input', action: 'accept', proto: 'tcp', src_ip: '', dst_port: 0, enabled: true }
}
function addRoute() {
  if (!newRoute.value.destination || !newRoute.value.gateway) return
  staticRoutes.value.push({ ...newRoute.value })
  newRoute.value = { destination: '', gateway: '', interface: '' }
}
function addVlan() {
  if (!newVlan.value.parent) return
  vlans.value.push({ ...newVlan.value, id: Number(newVlan.value.id) })
  newVlan.value = { parent: '', id: 10, address: '' }
}
function addBridge() {
  const members = newBridge.value.members.split(/[\s,]+/).filter(Boolean)
  if (!newBridge.value.name || !members.length) return
  bridges.value.push({ name: newBridge.value.name, members, address: newBridge.value.address })
  newBridge.value = { name: 'br0', members: '', address: '' }
}

// 慢机器恢复提示（阶段 3 Part C 实测：apply 超过 Panel 600 秒等待、
// netd 其实做完了，UI 却报失败）。still_running 不是失败：轮询
// netd 的 apply_in_progress 到做完，再按真实状态下结论。期间绝不
// 自动重试 apply（配置可能已落盘，重发只会互相踩）。
async function recoverSlowApply(setMsg: (m: string) => void): Promise<boolean> {
  const t0 = Date.now()
  while (Date.now() - t0 < 15 * 60 * 1000) {
    setMsg(`机器太慢，配置可能还在应用中（已等 ${Math.round((Date.now() - t0) / 1000)} 秒）…` +
      '不要重复点应用、不要断电；做完后这里会按真实状态告诉你结果。')
    await new Promise(r => setTimeout(r, 5000))
    try {
      const st = await fetchJSON<NetdStatus>('/api/v1/netd/status')
      netd.value = st
      if (!st.apply_in_progress) {
        await loadNetConfig().catch(() => undefined)
        setMsg(st.pending_apply
          ? '应用已做完，正在 180 秒确认窗口里：请在页面顶部确认保留或恢复旧配置。'
          : st.network_initialized
            ? `应用已做完（机器慢，等久了点）：当前${modeLabel[st.network.mode] ?? st.network.mode}模式，网络已初始化。`
            : `应用已做完，但网络尚未初始化：${humanReasons(st.network.reasons)}。` +
              '可能健康检查没过已自动回滚——以当前状态为准，详情看系统管理日志。')
        return !!st.network_initialized
      }
    } catch { /* 地址切换/服务重启中，继续等 */ }
  }
  setMsg('等了 15 分钟还没确认到结果：不要断电，过会儿刷新页面看当前状态，或看系统管理日志。')
  return false
}
function isStillRunning(e: unknown): boolean {
  return e instanceof ApiError && e.code === 'still_running'
}

async function applyNetwork(): Promise<boolean> {
  const m = currentMode()
  if (m === 'bypass' || m === 'desktop') {
    netMsg.value = `当前是${modeLabel[m]}模式：这一页是主路由设置，直接应用会把整台机器改成主路由。` +
      '要改模式请到系统概览点「切换网络模式」，走预检和确认流程。'
    return false
  }
  netBusy.value = true
  netMsg.value = '正在应用（校验→备份→下发→落盘回读校验→健康检查，失败自动回滚）…'
  try {
    const res = await fetchJSON<any>('/api/v1/network/apply', {
      method: 'POST', headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(buildConfig()),
    })
    await loadNetConfig()
    try { netd.value = await fetchJSON<NetdStatus>('/api/v1/netd/status') } catch { /* 状态复核失败不掩盖应用结果 */ }
    if (res.applied_to_network && res.config_persisted && res.persist_verified && res.network_initialized) {
      netMsg.value = `应用成功且已落盘校验，网络已初始化：${res.note}（健康检查 ${res.health ?? '-'}）`
      return true
    }
    const reasons = (res.network?.reasons ?? []).join(', ') || '未知'
    netMsg.value = `配置已应用但网络尚未初始化（applied=${!!res.applied_to_network}，` +
      `落盘=${!!res.config_persisted}，回读校验=${!!res.persist_verified}）：${reasons}。${res.note ?? ''}`
    return false
  } catch (e) {
    if (isStillRunning(e)) return await recoverSlowApply(m => { netMsg.value = m })
    netMsg.value = `应用没有生效：${humanError(e).text}（详情：${humanError(e).detail}）`
    return false
  } finally {
    netBusy.value = false
  }
}


function skipWizard() {
  wizardSkipped.value = true
  view.value = 'center'
}

async function openWizard() {
  wizardSkipped.value = false
  await prepareWizard()
}

// 可分配为 WAN/LAN 的接口：排除 lo、Docker 接口与 Wi-Fi
// （所有权划分见 docs/network-ownership.md）。
function assignableInterfaces() {
  return interfaces.value.filter(i =>
    i.name !== 'lo' && i.owner !== 'Docker' && !i.name.startsWith('wl'))
}

async function rollbackNetwork() {
  netBusy.value = true
  try {
    const res = await fetchJSON<any>('/api/v1/network/rollback', { method: 'POST' })
    netMsg.value = res.config_persisted && res.persist_verified
      ? `已回滚并落盘校验（网络初始化=${!!res.network_initialized}）：${res.note}`
      : `回滚结果未通过落盘校验：${res.note}`
    await loadNetConfig()
  } catch (e) {
    netMsg.value = `回滚失败：${e instanceof Error ? e.message : String(e)}`
  } finally {
    netBusy.value = false
  }
}

async function installApp(bundleId: string) {
  appMsg.value = ''
  try {
    await fetchJSON('/api/v1/apps/install', {
      method: 'POST', headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ bundle_id: bundleId }),
    })
    appMsg.value = `已安装 ${bundleId}，桌面与菜单入口已生成。`
    await loadApps()
  } catch (e) {
    appMsg.value = e instanceof Error ? e.message : String(e)
  }
}

async function uninstallApp(id: string) {
  appMsg.value = ''
  try {
    await fetchJSON('/api/v1/apps/uninstall', {
      method: 'POST', headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ id }),
    })
    appMsg.value = `已卸载 ${id}（配置与数据保留）。`
    await loadApps()
  } catch (e) {
    appMsg.value = e instanceof Error ? e.message : String(e)
  }
}

// ---- Phase 7 系统管理：更新 / 备份恢复 / 日志（真实 API） ----
const updateStatus = ref<UpdateStatus | null>(null)
const updateMsg = ref('')
const updateBusy = ref(false)
const updateOutput = ref('')
const backupMsg = ref('')
const backupBusy = ref(false)
const logUnit = ref('moyeos-netd')
const logLines = ref(100)
const logText = ref('')
const logBusy = ref(false)
const logUnits = ['moyeos-netd', 'moyeos-panel', 'moyeos-dnsmasq', 'moyeos-nftables',
  'systemd-networkd', 'NetworkManager', 'docker', 'ssh', 'lightdm']

async function loadUpdateStatus() {
  try {
    updateStatus.value = await fetchJSON<UpdateStatus>('/api/v1/system/update')
  } catch (e) {
    updateMsg.value = e instanceof Error ? e.message : String(e)
  }
}
async function checkUpdate() {
  updateBusy.value = true; updateMsg.value = '正在检查更新（apt-get update）…'
  try {
    updateStatus.value = await fetchJSON<UpdateStatus>('/api/v1/system/update/check', { method: 'POST' })
    updateMsg.value = updateStatus.value.upgradable
      ? `有 ${updateStatus.value.upgradable} 个包可升级。` : '已是最新（无可升级包）。'
  } catch (e) {
    updateMsg.value = `检查失败：${e instanceof Error ? e.message : String(e)}`
  } finally { updateBusy.value = false }
}
async function applyUpdate() {
  if (!window.confirm('确定现在升级系统软件包？升级期间不要断电，完成后可能需要重启。')) return
  updateBusy.value = true; updateMsg.value = '正在升级（apt-get upgrade），可能需要数分钟…'
  updateOutput.value = ''
  try {
    const res = await fetchJSON<any>('/api/v1/system/update/apply', { method: 'POST' })
    updateOutput.value = res.output_tail ?? ''
    updateMsg.value = res.ok
      ? `升级完成，剩余可升级 ${res.upgradable} 个。${res.reboot_required ? '需要重启生效。' : ''}`
      : '升级未完全成功，请看下方输出。'
    await loadUpdateStatus()
  } catch (e) {
    updateMsg.value = `升级失败：${e instanceof Error ? e.message : String(e)}`
  } finally { updateBusy.value = false }
}
async function restoreBackupFile(ev: Event) {
  const input = ev.target as HTMLInputElement
  const file = input.files?.[0]
  input.value = ''
  if (!file) return
  if (!window.confirm(`确定用 ${file.name} 恢复？当前网络配置会先备份，可回滚；管理员密码不变。`)) return
  backupBusy.value = true; backupMsg.value = '正在恢复备份…'
  try {
    const text = await file.text()
    const res = await fetchJSON<any>('/api/v1/system/backup/restore', {
      method: 'POST', headers: { 'Content-Type': 'application/json' }, body: text,
    })
    backupMsg.value = `${res.note} 已重装应用：${(res.apps_installed ?? []).join(', ') || '无'}；` +
      `跳过：${(res.apps_skipped ?? []).join(', ') || '无'}`
    await loadNetConfig()
  } catch (e) {
    backupMsg.value = `恢复失败：${e instanceof Error ? e.message : String(e)}`
  } finally { backupBusy.value = false }
}
async function loadLogs() {
  logBusy.value = true
  try {
    const res = await fetchJSON<{ log: string }>(
      `/api/v1/system/logs?unit=${encodeURIComponent(logUnit.value)}&lines=${logLines.value}`)
    logText.value = res.log || '（无日志输出）'
  } catch (e) {
    logText.value = e instanceof Error ? e.message : String(e)
  } finally { logBusy.value = false }
}

const remote = ref<Record<string, any>>({})
const remoteMsg = ref('')
async function loadRemote() {
  try { remote.value = await fetchJSON('/api/v1/system/remote') }
  catch (e) { remoteMsg.value = e instanceof Error ? e.message : String(e) }
  try {
    const ah = await fetchJSON<any>('/api/v1/settings/allowed-hosts')
    allowedHostsText.value = (ah.hosts ?? []).join('\n')
    allowedHostsEnv.value = ah.env_hosts ?? []
  } catch { /* 设置读取失败不拦远程页 */ }
}
// Host 白名单（隧道域名）：保存即生效，不用再手写 systemd 配置。
const allowedHostsText = ref('')
const allowedHostsEnv = ref<string[]>([])
const allowedHostsMsg = ref('')
async function saveAllowedHosts() {
  const hosts = allowedHostsText.value.split(/[\n,]/).map(x => x.trim()).filter(Boolean)
  try {
    const res = await fetchJSON<any>('/api/v1/settings/allowed-hosts', { method: 'PUT', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ hosts }) })
    allowedHostsText.value = (res.hosts ?? []).join('\n')
    allowedHostsMsg.value = '已保存，立即生效。用这些域名打开本页面即可（仍须登录；经隧道时请同时开启 Cloudflare Access）。'
  } catch (e) { allowedHostsMsg.value = e instanceof Error ? e.message : String(e) }
}
async function toggleRemote(service: string, enabled: boolean) {
  if (enabled && !window.confirm(`开启 ${service} 远程访问？仅建议在局域网内使用，切勿暴露到公网/WAN。`)) return
  try {
    await fetchJSON('/api/v1/system/remote/toggle', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ service, enabled }) })
    remoteMsg.value = `${service} 已${enabled ? '开启' : '关闭'}`
    await loadRemote()
  } catch (e) { remoteMsg.value = e instanceof Error ? e.message : String(e) }
}


// ---- 1.0.2 三种网络模式：向导 / 预检 / 180 秒确认窗口 / 状态 ----
// 同一份前端供 Tauri Center 与局域网浏览器（来源判定在服务端：
// 远程改可达性强制 guarded+二次确认，前端只按服务端回的
// guarded_required 走流程，不自己猜自己在哪）。

type ModeId = 'router' | 'bypass' | 'desktop'
interface PendingApply {
  id: string; phase: string; deadline_unix: number; seconds_remaining: number
  old_mode: string; new_mode: string
  old_management_ip?: string; new_management_ip?: string; last_error?: string
}
interface PreflightCheck { name: string; status: string; detail: string }
interface PreflightWrap {
  preflight: {
    mode: string; checks: PreflightCheck[]; blocking: boolean
    current_management_ip?: string; new_management_ip?: string
    management_ip_changes: boolean
  }
  remote: boolean; guarded_required: boolean; current_mode: string
}
interface Detected {
  interfaces: { name: string; kind: string; up: boolean; mac: string; ipv4: string[]; gateway?: string }[]
  wired_count: number; wifi_count: number
  default_gateway?: string; default_interface?: string
  dns_servers: string[]; recommended_mode: string; remote: boolean; note: string
}

const modeLabel: Record<string, string> = {
  router: '主路由', bypass: '旁路由', desktop: '桌面网络', '': '尚未选择',
}
const reasonText: Record<string, string> = {
  mode_unselected: '还没有选择网络模式（主路由 / 旁路由 / 桌面网络）',
  interfaces_empty: '还没有分配任何网络接口',
  wan_unassigned: '还没有指定 WAN（上行）接口',
  lan_unassigned: '还没有指定 LAN（内网）接口',
  dhcp_disabled: '主路由模式需要开启 DHCP 才能给内网设备发地址',
  bypass_interface_missing: '旁路由配置缺接口或地址',
  bypass_dhcp_must_be_off: '旁路由不能开 DHCP（地址仍由主路由发）',
  networkd_wan_not_generated: 'WAN 接口配置还没下发到系统',
  networkd_lan_not_generated: 'LAN 接口配置还没下发到系统',
  networkd_bypass_not_generated: '旁路由接口配置还没下发到系统',
  nm_unmanaged_not_generated: '接口归属（NetworkManager 不抢口）还没下发',
  dnsmasq_not_generated: 'DHCP/DNS 服务配置还没下发',
  nftables_not_generated: '防火墙/NAT 规则还没下发',
  generated_files_mismatch: '系统里的网络文件与保存的配置不一致（可能被手改过，或应用没走完）',
  stale_routing_files: '桌面模式下还残留旧的路由配置文件，需要重新应用一次清理',
  config_load_failed: '保存的网络配置读不出来（损坏或版本不兼容），原文件未被覆盖',
  netd_unavailable: '网络核心 netd 没有响应',
}
function humanReasons(reasons: string[] | undefined): string {
  if (!reasons?.length) return '-'
  return reasons.map(r => reasonText[r] ?? r).join('；')
}
const errorText: Record<string, string> = {
  pending_confirmation: '有一份网络配置正在 180 秒确认窗口里，先确认保留或回滚它，再做其他修改。',
  pending_id_mismatch: '确认编号对不上（可能已经超时自动恢复，或窗口已被处理），请刷新看当前状态。',
  guarded_apply_required: '这次修改可能改变管理入口，远程不能直接应用：请走预检 + 二次确认 + 180 秒确认窗口。',
  second_confirmation_required: '远程应用前必须二次确认旧/新管理地址与自动恢复后果。',
  netd_unavailable: '网络核心 netd 没有响应，配置没有被修改。',
  validation_failed: '配置校验没通过，没有下发。',
  still_running: '机器太慢，配置可能还在应用中——不要重复点应用、不要断电，正在自动确认结果。',
}
function humanError(e: unknown): { text: string; detail: string } {
  if (e instanceof ApiError) {
    return { text: errorText[e.code] ?? e.message, detail: `${e.code || e.status}：${e.message}` }
  }
  const m = e instanceof Error ? e.message : String(e)
  return { text: m, detail: m }
}

const detected = ref<Detected | null>(null)
const wizardStep = ref<'mode' | 'form' | 'preview' | 'done' | 'reconnect'>('mode')
const wizardMode = ref<ModeId>('bypass')
const wizardError = ref<{ text: string; detail: string } | null>(null)
const bypassIface = ref('')
const bypassAddress = ref('')
const bypassGateway = ref('')
const bypassDnsMode = ref<'moyeos' | 'upstream'>('moyeos')
const preflightWrap = ref<PreflightWrap | null>(null)
const secondConfirmed = ref(false)
const appliedConfig = ref<NetConfig | null>(null)
const localPending = ref<PendingApply | null>(null)
const pendingMsg = ref('')
const nowMs = ref(Date.now())
const downgradeInfo = ref<any>(null)
const downgradeMsg = ref('')

function currentMode(): string { return netd.value?.network.mode ?? '' }
function pendingApply(): PendingApply | null {
  return netd.value?.pending_apply ?? localPending.value
}
function pendingSecondsLeft(): number {
  const p = pendingApply()
  if (!p) return 0
  if (p.deadline_unix) return Math.max(0, p.deadline_unix - Math.floor(nowMs.value / 1000))
  return Math.max(0, p.seconds_remaining)
}
function wiredDetected() { return (detected.value?.interfaces ?? []).filter(i => i.kind === 'wired') }

async function loadDetected() {
  try {
    detected.value = await fetchJSON<Detected>('/api/v1/network/detected')
  } catch { detected.value = null }
}

function prefillBypass() {
  // 已有旁路由配置优先（改配置场景），否则用检测值预填。
  if (netConfig.value?.bypass) {
    const b = netConfig.value.bypass
    bypassIface.value = b.interface; bypassAddress.value = b.address
    bypassGateway.value = b.gateway
    bypassDnsMode.value = b.dns_mode === 'upstream' ? 'upstream' : 'moyeos'
    return
  }
  const d = detected.value
  if (!d) return
  const wired = wiredDetected()
  const pick = wired.find(i => i.name === d.default_interface) ?? wired[0]
  if (!pick) return
  bypassIface.value = pick.name
  if (pick.ipv4.length) bypassAddress.value = pick.ipv4[0]
  bypassGateway.value = pick.gateway ?? d.default_gateway ?? ''
  if (d.dns_servers.length && !netConfig.value?.dns.upstreams?.length) {
    upstreamDns.value = d.dns_servers.filter(s => s.includes('.')).join(', ') || upstreamDns.value
  }
}

async function prepareWizard() {
  wizardMsg.value = ''
  wizardError.value = null
  preflightWrap.value = null
  secondConfirmed.value = false
  await loadNetConfig()
  await loadDetected()
  prefillBypass()
  const cur = currentMode()
  wizardMode.value = (cur === 'router' || cur === 'bypass' || cur === 'desktop')
    ? cur
    : ((detected.value?.recommended_mode as ModeId) ?? 'bypass')
  wizardStep.value = 'mode'
  view.value = 'network-wizard'
}

function modeCardNote(m: ModeId): string {
  const d = detected.value
  if (!d) return ''
  if (m === 'router' && d.wired_count < 2) {
    return `这台机器现在只有 ${d.wired_count} 个有线口，做主路由需要两个口：加一张 USB 网卡是最简单的路；交换机支持 VLAN 的话也可以单线复用。插上后回来选这里即可，现在先用旁路由不耽误。`
  }
  if (m === 'bypass' && d.wired_count === 0) {
    return '没检测到有线口：旁路由要用有线口接进现有局域网（Wi-Fi 归桌面连接管理，不能当旁路由口）。'
  }
  if (m === 'desktop' && d.wired_count === 0 && d.wifi_count > 0) {
    return '这台机器只有 Wi-Fi，先当普通电脑用最合适；以后接上有线随时能切旁路由/主路由。'
  }
  return ''
}
function modeSelectable(m: ModeId): boolean {
  const d = detected.value
  if (!d) return true
  if (m === 'router') return d.wired_count >= 2
  if (m === 'bypass') return d.wired_count >= 1
  return true
}

function buildModeConfig(): NetConfig {
  if (wizardMode.value === 'router') return { ...buildConfig(), mode: 'router' }
  // 旁路由/桌面不携带主路由功能（netd 校验会拒绝静默忽略，
  // 预览页会明说哪些现有设置将被移除）。
  const base: NetConfig = {
    version: 1,
    mode: wizardMode.value,
    interfaces: [],
    dhcp: { enabled: false, lease_seconds: 86400 },
    dns: { upstreams: upstreamDns.value.split(/[\s,]+/).filter(Boolean) },
    nat_enabled: true,
    firewall_enabled: true,
    ipv6: { enabled: false, ra_enabled: false },
    failover: { enabled: false },
  }
  if (wizardMode.value === 'bypass') {
    base.bypass = {
      interface: bypassIface.value, address: bypassAddress.value.trim(),
      gateway: bypassGateway.value.trim(), dns_mode: bypassDnsMode.value,
    }
  }
  return base
}

function removedFeatures(): string[] {
  if (wizardMode.value === 'router' || !netConfig.value) return []
  const c = netConfig.value
  const out: string[] = []
  if (c.port_forwards?.length) out.push(`端口转发 ${c.port_forwards.length} 条`)
  if (c.firewall_rules?.length) out.push(`自定义防火墙规则 ${c.firewall_rules.length} 条`)
  if (c.static_routes?.length) out.push(`静态路由 ${c.static_routes.length} 条`)
  if (c.vlans?.length) out.push(`VLAN ${c.vlans.length} 个`)
  if (c.bridges?.length) out.push(`网桥 ${c.bridges.length} 个`)
  if (c.ipv6?.enabled) out.push('LAN IPv6 路由（RA/SLAAC）')
  if (c.failover?.enabled) out.push('多 WAN 故障切换')
  if (c.dhcp?.enabled) out.push('MoyeOS 的 DHCP 服务')
  return out
}

function impactLines(): string[] {
  const cur = currentMode()
  const lines: string[] = []
  if (cur && cur !== wizardMode.value) {
    lines.push(`模式从「${modeLabel[cur]}」切换到「${modeLabel[wizardMode.value]}」：整份网络配置替换，失败自动回到切换前。`)
  }
  if (wizardMode.value === 'bypass') {
    lines.push(`接口 ${bypassIface.value} 改归 MoyeOS 网络核心管理，固定地址 ${bypassAddress.value}，默认网关指向主路由 ${bypassGateway.value}。`)
    lines.push('不提供 DHCP：家里设备仍从主路由拿地址，只有手动把网关改成 MoyeOS 的设备才经它上网。')
    lines.push(bypassDnsMode.value === 'moyeos'
      ? 'DNS 由 MoyeOS 提供（纯 DNS 服务），客户端 DNS 填 MoyeOS 地址。'
      : 'DNS 仍用主路由，MoyeOS 不在 DNS 路径里；本机自己的解析也指向主路由。')
    lines.push('IPv6 不经旁路由：设备的 IPv6 仍直达主路由，这是已知限制，不是故障。')
    lines.push('应用瞬间这台机器的网络会断几秒（换管理者+固定地址）。')
  } else if (wizardMode.value === 'desktop') {
    lines.push('清掉 MoyeOS 下发的路由/DHCP/DNS/NAT/防火墙与转发（只清自己的，Docker 与手改的不碰），有线+Wi-Fi 交回 NetworkManager 按普通电脑拿地址。')
    lines.push('管理地址会变成主路由 DHCP 发的地址（可能和现在不同），应用后请从主路由设备列表或本机桌面找新地址。')
    lines.push('Docker 在运行时 IP 转发会保持开启（容器网络需要），状态页会如实标注来源。')
  } else {
    lines.push(`WAN ${wanName.value} 上行、LAN ${lanName.value} 内网（${lanAddress.value}），DHCP/DNS/NAT/防火墙由 MoyeOS 提供。`)
    lines.push('LAN 侧设备要接到 LAN 口（或它下面的交换机），管理地址是 LAN 地址。')
  }
  const removed = removedFeatures()
  if (removed.length) {
    lines.push(`现有设置将被移除（${modeLabel[wizardMode.value]}不支持，不会悄悄保留）：${removed.join('、')}。切回主路由需要重新填，建议先在系统管理里下载一份备份。`)
  }
  return lines
}

async function goPreview() {
  wizardError.value = null
  netBusy.value = true
  try {
    preflightWrap.value = await fetchJSON<PreflightWrap>('/api/v1/network/preflight', {
      method: 'POST', headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ config: buildModeConfig() }),
    })
    secondConfirmed.value = false
    wizardStep.value = 'preview'
  } catch (e) {
    wizardError.value = humanError(e)
  } finally { netBusy.value = false }
}

const checkLabel: Record<string, string> = {
  validation: '配置校验', interface: '接口', address_conflict: '地址冲突（ARP）',
  gateway: '网关可达性', management_ip: '管理地址',
}
// 中文解读只解释口径，不改写结论：netd 原文在下方逐字显示，
// unknown 绝不翻成「不存在」、无应答绝不翻成「空闲」（08 §5）。
function checkGloss(c: PreflightCheck): string {
  if (c.name === 'address_conflict' && c.status === 'warning')
    return '目标地址没人应答：大概率没人用，但对方关机或不回 ARP 也会这样，系统证明不了「空闲」。'
  if (c.name === 'address_conflict' && c.status === 'error')
    return '这个地址已经有别的设备在用了，换一个地址再来。'
  if (c.name === 'gateway' && c.status === 'unknown')
    return '网关 ARP 无应答且 ping 不通：很多主路由本来就不回 ping，这不等于网关不存在。确认主路由地址填对了可以继续，健康检查和确认窗口是后两道网。'
  if (c.name === 'management_ip' && c.status === 'warning')
    return '管理地址会变：远程应用必须走 180 秒确认窗口（下方说明）。'
  if (c.name === 'interface' && c.status === 'error')
    return '选的接口在这台机器上不存在（网卡可能被拔了或改名了）。'
  if (c.name === 'validation' && c.status === 'error')
    return '配置本身不合法，原文在下面；常见的是网关不在同一网段、地址写成了网络/广播地址。'
  return ''
}
const checkStatus: Record<string, string> = {
  ok: '正常', warning: '提醒', unknown: '无法确定', error: '必须处理',
}

async function applyWizardConfig() {
  const wrap = preflightWrap.value
  if (!wrap || wrap.preflight.blocking) return
  const cfg = buildModeConfig()
  wizardError.value = null
  netBusy.value = true
  try {
    let res: any
    if (wrap.guarded_required) {
      res = await fetchJSON<any>('/api/v1/network/apply-guarded', {
        method: 'POST', headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ config: cfg, second_confirmation: secondConfirmed.value }),
      })
    } else {
      res = await fetchJSON<any>('/api/v1/network/apply', {
        method: 'POST', headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(cfg),
      })
    }
    appliedConfig.value = cfg
    if (res.pending_apply) localPending.value = res.pending_apply
    wizardMsg.value = res.note ?? ''
    try { netd.value = await fetchJSON<NetdStatus>('/api/v1/netd/status') } catch { /* 状态复核失败不掩盖应用结果 */ }
    await loadNetConfig()
    wizardStep.value = 'done'
  } catch (e) {
    if (isStillRunning(e)) {
      // 慢机器：不是失败。轮询到做完；guarded 时确认横幅会自己出现。
      appliedConfig.value = cfg
      wizardStep.value = 'done'
      await recoverSlowApply(m => { wizardMsg.value = m })
    } else if (!(e instanceof ApiError) && wrap.guarded_required) {
      // 请求发出去后连接断了：多半是地址已经切换、旧地址没了。
      // 这正是确认窗口存在的场景——明说新地址与 180 秒，不报"失败"。
      appliedConfig.value = cfg
      wizardStep.value = 'reconnect'
    } else {
      wizardError.value = humanError(e)
    }
  } finally { netBusy.value = false }
}

async function pendingAction(kind: 'confirm' | 'rollback') {
  const p = pendingApply()
  if (!p) return
  pendingMsg.value = ''
  try {
    const res = await fetchJSON<any>(`/api/v1/network/pending/${kind}`, {
      method: 'POST', headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ id: p.id }),
    })
    localPending.value = null
    pendingMsg.value = kind === 'confirm'
      ? '已确认保留新配置，自动恢复取消。'
      : `已立即恢复旧配置${p.old_management_ip ? `（管理地址 ${p.old_management_ip}）` : ''}，如页面断开请用旧地址打开。`
    if (res?.note) pendingMsg.value += ` ${res.note}`
    try { netd.value = await fetchJSON<NetdStatus>('/api/v1/netd/status') } catch { /* 回滚后地址可能已变 */ }
  } catch (e) {
    pendingMsg.value = humanError(e).text
  }
}

function clientInstructions(): { title: string; rows: [string, string][]; notes: string[] } {
  const cfg = appliedConfig.value
  const m = cfg?.mode ?? wizardMode.value
  if (m === 'bypass' && cfg?.bypass) {
    const ip = cfg.bypass.address.split('/')[0]
    const dns = cfg.bypass.dns_mode === 'moyeos' ? ip : cfg.bypass.gateway
    return {
      title: '想经 MoyeOS 上网的设备，这样填',
      rows: [
        ['网关 / 路由器', ip],
        ['DNS', dns],
        ['IP 地址', `保持主路由自动发的，或手动填 ${cfg.bypass.address} 同网段里没人用的地址`],
        ['MoyeOS 管理页', `http://${ip}:8090`],
      ],
      notes: [
        '没改网关的设备不受任何影响，照旧直连主路由。主路由的 DHCP 没有被动过。',
        cfg.bypass.dns_mode === 'moyeos'
          ? 'DNS 填 MoyeOS：解析和流量走同一条路。'
          : 'DNS 填主路由：MoyeOS 不在 DNS 路径里。',
        'IPv6 不经旁路由：设备的 IPv6 仍直达主路由。需要 IPv6 也受控的话，在主路由关掉 IPv6 或改用双网卡主路由。',
        '建议在主路由里把 MoyeOS 的地址排除在 DHCP 地址池外（或做静态绑定），免得以后发给别的设备撞地址。',
      ],
    }
  }
  if (m === 'desktop') {
    return {
      title: '桌面网络模式',
      rows: [['管理页', '本机桌面 Center，或主路由 DHCP 发给它的地址 :8090']],
      notes: ['这台机器现在是普通电脑：不发地址、不转发。以后想做旁路由/主路由，在系统概览里点「切换网络模式」即可。'],
    }
  }
  const lan = cfg?.interfaces.find(i => i.role === 'lan')?.ipv4.address?.split('/')[0] ?? ''
  return {
    title: '内网设备这样接',
    rows: [
      ['接法', '接到 LAN 口或它下面的交换机，地址自动获取（DHCP）'],
      ['网关 / DNS', lan || '-'],
      ['MoyeOS 管理页', lan ? `http://${lan}:8090` : '-'],
    ],
    notes: ['WAN 口接上行（光猫/上级路由），不要把内网设备接回 WAN 侧。'],
  }
}

async function checkDowngrade() {
  downgradeMsg.value = ''
  try {
    const res = await fetchJSON<any>('/api/v1/network/prepare-downgrade', {
      method: 'POST', headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ confirm: false }),
    })
    downgradeInfo.value = res.downgrade
  } catch (e) { downgradeMsg.value = humanError(e).text }
}
async function runDowngrade() {
  if (!window.confirm('执行降级准备？旁路由/桌面模式会恢复 1.0.1 能懂的旧网络配置并下发，管理地址可能改变。')) return
  try {
    const res = await fetchJSON<any>('/api/v1/network/prepare-downgrade', {
      method: 'POST', headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ confirm: true }),
    })
    downgradeInfo.value = res.downgrade
    downgradeMsg.value = res.downgrade.note ?? '降级准备完成。'
    await loadNetConfig()
  } catch (e) { downgradeMsg.value = humanError(e).text }
}


function openPage(id: PageId) {
  page.value = id
  if (['wanlan', 'dhcp', 'dns', 'firewall', 'nat', 'portforward', 'routing', 'vlan', 'bridge'].includes(id)) void loadNetConfig()
  if (id === 'firewall') void loadFirewall()
  if (id === 'devices') void loadDevices()
  if (id === 'apps') { void loadApps(); void loadStore() }
  if (id === 'overview') void loadDevices()
  if (id === 'system') { void loadUpdateStatus(); void loadLogs(); void loadRemote() }
}

onMounted(() => {
  void refresh()
  timer = window.setInterval(() => { if (view.value === 'center') void refresh() }, 3000)
  window.setInterval(() => { nowMs.value = Date.now() }, 1000)
})
onBeforeUnmount(() => { if (timer !== undefined) window.clearInterval(timer) })
</script>

<template>
  <main v-if="view === 'loading'" class="auth-page">
    <h1>MoyeOS</h1>
    <p class="detail">正在连接后端…</p>
    <p v-if="lastError" class="error">连接失败：{{ lastError }}</p>
  </main>

  <main v-else-if="view === 'setup'" class="auth-page">
    <h1>MoyeOS 首次初始化（第 1 步：账号）</h1>
    <p class="detail">
      本系统没有默认密码。请设置管理员密码（至少 8 位）：
      它同时作为系统账号 <code>moye</code> 的登录密码。
      账号创建后桌面自动登录将关闭，下次开机用此密码登录。
      <strong>账号创建完成不等于网络已初始化</strong>：下一步向导选
      主路由 / 旁路由 / 桌面网络并应用配置后，网络才生效。
    </p>
    <label>管理员密码<input v-model="password" type="password" autocomplete="new-password" /></label>
    <label>再次输入<input v-model="confirm" type="password" autocomplete="new-password"
      @keyup.enter="submitSetup" /></label>
    <p v-if="authError" class="error">{{ authError }}</p>
    <button class="primary" @click="submitSetup">创建账号，下一步配置网络</button>
  </main>

  <main v-else-if="view === 'network-wizard'" class="auth-page wizard">
    <h1>{{ netd?.network_initialized ? '网络模式' : '首次初始化（第 2 步：网络）' }}</h1>

    <!-- 待确认横幅：向导里也显示（应用后留在本页的场景） -->
    <section v-if="pendingApply()" class="pending-banner">
      <h3>新配置待确认 · 还剩 {{ pendingSecondsLeft() }} 秒</h3>
      <p>你能看到这一页，说明新地址是通的。<strong>点「确认保留」才算数</strong>；
        不点的话 {{ pendingSecondsLeft() }} 秒后会自动恢复旧配置
        <span v-if="pendingApply()?.old_management_ip">（管理地址 {{ pendingApply()?.old_management_ip }}）</span>，
        这是防锁死的保护，不是故障。</p>
      <p class="detail" v-if="pendingApply()?.last_error">上次恢复尝试：{{ pendingApply()?.last_error }}</p>
      <div class="row-actions">
        <button class="primary" @click="pendingAction('confirm')">确认保留新配置</button>
        <button class="ghost" @click="pendingAction('rollback')">立即恢复旧配置</button>
      </div>
      <p v-if="pendingMsg" class="detail">{{ pendingMsg }}</p>
    </section>
    <p v-else-if="pendingMsg" class="detail">{{ pendingMsg }}</p>

    <template v-if="wizardStep === 'mode'">
      <p class="detail" v-if="netd && !netd.network_initialized">
        账号已完成，<strong>网络还没初始化</strong>：{{ humanReasons(netd.network.reasons) }}。
        先选这台机器在家里扮演什么角色，选错了以后随时能切。</p>
      <p class="detail" v-else-if="netd">
        当前是<strong>{{ modeLabel[currentMode()] }}</strong>模式
        <span v-if="netd.network.management_ip">，管理地址 {{ netd.network.management_ip }}</span>。
        切换会整份替换网络配置，应用前有预检和影响预览，失败自动回到现在。</p>
      <p class="detail" v-if="detected">
        检测到 {{ detected.wired_count }} 个有线口、{{ detected.wifi_count }} 个 Wi-Fi
        <span v-if="detected.default_gateway">，当前网关 {{ detected.default_gateway }}</span>。</p>

      <button class="mode-card" :class="{ selected: wizardMode === 'router' }"
        :disabled="!modeSelectable('router')" @click="wizardMode = 'router'">
        <strong>主路由</strong>
        <span v-if="detected?.recommended_mode === 'router'" class="badge">推荐</span>
        <span v-if="currentMode() === 'router'" class="badge">当前</span>
        <p>它就是家里的路由器：WAN 接光猫、LAN 接所有设备，地址、DNS、NAT、防火墙全归它。需要两个有线口。</p>
        <p class="mono detail">光猫 ── WAN │ MoyeOS │ LAN ── 交换机 ── 全部设备</p>
        <p class="detail" v-if="modeCardNote('router')">{{ modeCardNote('router') }}</p>
      </button>
      <button class="mode-card" :class="{ selected: wizardMode === 'bypass' }"
        :disabled="!modeSelectable('bypass')" @click="wizardMode = 'bypass'">
        <strong>旁路由</strong>
        <span v-if="detected?.recommended_mode === 'bypass'" class="badge">推荐</span>
        <span v-if="currentMode() === 'bypass'" class="badge">当前</span>
        <p>现有主路由不动，它挂在局域网里当「可选网关」：哪台设备把网关改成它，哪台就经它上网。单网卡就够，家里其他设备零影响。</p>
        <p class="mono detail">主路由 ── 局域网 ──┬── MoyeOS（单口）<br />&nbsp;&nbsp;&nbsp;&nbsp;&nbsp;&nbsp;&nbsp;&nbsp;&nbsp;&nbsp;&nbsp;&nbsp;&nbsp;&nbsp;&nbsp;&nbsp;&nbsp;└── 改了网关的设备</p>
        <p class="detail" v-if="modeCardNote('bypass')">{{ modeCardNote('bypass') }}</p>
      </button>
      <button class="mode-card" :class="{ selected: wizardMode === 'desktop' }"
        @click="wizardMode = 'desktop'">
        <strong>桌面网络</strong>
        <span v-if="detected?.recommended_mode === 'desktop'" class="badge">推荐</span>
        <span v-if="currentMode() === 'desktop'" class="badge">当前</span>
        <p>就当一台普通电脑：有线和 Wi-Fi 正常拿地址上网，不发地址、不转发。应用和桌面照常用。</p>
        <p class="detail" v-if="modeCardNote('desktop')">{{ modeCardNote('desktop') }}</p>
      </button>
      <button class="primary" :disabled="!modeSelectable(wizardMode)" @click="wizardStep = 'form'">
        下一步：配置{{ modeLabel[wizardMode] }}</button>
      <button class="ghost" @click="skipWizard">稍后配置，进入 Center</button>
    </template>

    <template v-else-if="wizardStep === 'form'">
      <h2>配置{{ modeLabel[wizardMode] }}</h2>
      <template v-if="wizardMode === 'bypass'">
        <p class="detail" v-if="detected">{{ detected.note }}</p>
        <label>有线接口（接进现有局域网的那个口）
          <select v-model="bypassIface">
            <option value="" disabled>请选择</option>
            <option v-for="i in wiredDetected()" :key="i.name" :value="i.name">
              {{ i.name }}{{ i.up ? '' : '（未启用）' }} {{ i.mac }}{{ i.ipv4.length ? ' · 现 ' + i.ipv4[0] : '' }}
            </option>
          </select>
        </label>
        <label>MoyeOS 固定地址（CIDR，如 192.168.31.2/24）
          <input v-model="bypassAddress" placeholder="192.168.31.2/24" /></label>
        <p class="detail">预填的是它现在的地址。更稳妥的是选主路由 DHCP 地址池之外的地址
          （比如池子是 .100-.200 就用 .2），免得以后主路由把这个地址发给别的设备。</p>
        <label>主路由地址（网关）<input v-model="bypassGateway" placeholder="192.168.31.1" /></label>
        <label>DNS 由谁提供
          <select v-model="bypassDnsMode">
            <option value="moyeos">MoyeOS（推荐：解析与流量同路）</option>
            <option value="upstream">主路由（MoyeOS 不碰 DNS）</option>
          </select>
        </label>
        <label v-if="bypassDnsMode === 'moyeos'">DNS 上游（逗号分隔）<input v-model="upstreamDns" /></label>
        <p class="detail">不提供 DHCP、不改主路由任何设置。IPv6 不经旁路由（已知限制，预览页还会再说）。</p>
      </template>
      <template v-else-if="wizardMode === 'router'">
        <label>WAN 接口（DHCP 上行，归 systemd-networkd）
          <select v-model="wanName">
            <option value="" disabled>请选择</option>
            <option v-for="i in assignableInterfaces()" :key="i.name" :value="i.name">
              {{ i.name }}{{ i.up ? '' : '（未启用）' }} {{ i.mac }}
            </option>
          </select>
        </label>
        <label>LAN 接口（内网，归 systemd-networkd）
          <select v-model="lanName">
            <option value="" disabled>请选择</option>
            <option v-for="i in assignableInterfaces()" :key="i.name" :value="i.name">
              {{ i.name }}{{ i.up ? '' : '（未启用）' }} {{ i.mac }}
            </option>
          </select>
        </label>
        <label>LAN 地址（CIDR）<input v-model="lanAddress" /></label>
        <label>DHCP 地址池起始<input v-model="poolStart" /></label>
        <label>DHCP 地址池结束<input v-model="poolEnd" /></label>
        <label>DNS 上游（逗号分隔）<input v-model="upstreamDns" /></label>
        <p class="detail">Wi-Fi 与未分配接口归 NetworkManager，docker0/veth*/br-* 归 Docker，不在此分配。</p>
      </template>
      <template v-else>
        <p class="detail">桌面网络不用填任何地址：有线和 Wi-Fi 交回 NetworkManager，
          像普通电脑一样从主路由拿地址。下一步预览会说清将清掉什么。</p>
      </template>
      <p v-if="wizardError" class="error">{{ wizardError.text }}
        <details><summary>诊断详情</summary><span class="mono">{{ wizardError.detail }}</span></details></p>
      <div class="row-actions">
        <button class="ghost" @click="wizardStep = 'mode'">上一步</button>
        <button class="primary" :disabled="netBusy
          || (wizardMode === 'bypass' && (!bypassIface || !bypassAddress || !bypassGateway))
          || (wizardMode === 'router' && (!wanName || !lanName || wanName === lanName))"
          @click="goPreview">{{ netBusy ? '正在预检…' : '预检并预览' }}</button>
      </div>
    </template>

    <template v-else-if="wizardStep === 'preview' && preflightWrap">
      <h2>应用前确认：{{ modeLabel[wizardMode] }}</h2>
      <section class="panel">
        <h3>预检结果</h3>
        <ul class="checks">
          <li v-for="(c, i) in preflightWrap.preflight.checks" :key="i" :class="'check-' + c.status">
            <strong>{{ checkLabel[c.name] ?? c.name }} · {{ checkStatus[c.status] ?? c.status }}</strong>
            <p class="detail" v-if="checkGloss(c)">{{ checkGloss(c) }}</p>
            <p class="detail mono">{{ c.detail }}</p>
          </li>
        </ul>
        <p class="detail">「无法确定 / 提醒」不是通过也不是失败：比如主路由不回 ping、
          或目标地址没人应答（对方可能关机），系统证明不了就不编。看完再决定；
          只有「必须处理」会拦住应用，应用后还有健康检查和自动回滚兜底。</p>
      </section>
      <section class="panel">
        <h3>会发生什么</h3>
        <ul><li v-for="(l, i) in impactLines()" :key="i" class="detail">{{ l }}</li></ul>
        <dl class="info">
          <div><dt>现在的管理地址</dt><dd>{{ preflightWrap.preflight.current_management_ip || '（无固定地址，DHCP 决定）' }}</dd></div>
          <div><dt>应用后的管理地址</dt><dd>{{ preflightWrap.preflight.new_management_ip || '（DHCP 决定，见上方说明）' }}</dd></div>
        </dl>
      </section>
      <section v-if="preflightWrap.guarded_required" class="pending-banner">
        <h3>你是远程连接的，这次修改带 180 秒确认窗口</h3>
        <p>应用后请在 <strong>180 秒内</strong>打开
          <strong v-if="preflightWrap.preflight.new_management_ip">
            http://{{ preflightWrap.preflight.new_management_ip }}:8090</strong>
          <span v-else>新管理地址</span>
          并点「确认保留」。超时没确认、浏览器关了、面板重启，都不影响：
          机器会自动恢复旧配置
          <span v-if="preflightWrap.preflight.current_management_ip">
            （{{ preflightWrap.preflight.current_management_ip }}）</span>，不会把你锁在门外。
          这 180 秒里不要停 moyeos-netd 服务、不要断电。</p>
        <label class="inline">
          <input type="checkbox" v-model="secondConfirmed" />
          我看清了旧/新管理地址，知道 180 秒内要经新地址确认、否则自动恢复
        </label>
      </section>
      <p class="detail" v-else-if="preflightWrap.remote">
        这次修改不动管理地址和路由，远程直接应用即可（失败仍自动回滚）。</p>
      <p class="detail" v-else>你在本机桌面操作，屏幕还在，直接应用（失败自动回滚）。</p>
      <p v-if="wizardError" class="error">{{ wizardError.text }}
        <details><summary>诊断详情</summary><span class="mono">{{ wizardError.detail }}</span></details></p>
      <div class="row-actions">
        <button class="ghost" :disabled="netBusy" @click="wizardStep = 'form'">回去改</button>
        <button class="primary"
          :disabled="netBusy || preflightWrap.preflight.blocking
            || (preflightWrap.guarded_required && !secondConfirmed)"
          @click="applyWizardConfig">
          {{ preflightWrap.preflight.blocking ? '预检有必须处理的问题' : netBusy ? '正在应用…' : '应用配置' }}
        </button>
      </div>
    </template>

    <template v-else-if="wizardStep === 'reconnect'">
      <h2>连接已断开——大概率是地址切换成功了</h2>
      <p>应用请求发出去后旧地址就没了，所以这一页收不到回音，这在意料之中。
        请<strong>现在</strong>打开新地址并点「确认保留」，180 秒窗口从应用那一刻开始算：</p>
      <p class="big" v-if="preflightWrap?.preflight.new_management_ip">
        <a :href="`http://${preflightWrap.preflight.new_management_ip}:8090`">
          http://{{ preflightWrap.preflight.new_management_ip }}:8090</a></p>
      <p class="detail">如果新地址打不开，什么都不用做：180 秒后机器会自动恢复旧配置
        <span v-if="preflightWrap?.preflight.current_management_ip">
          （http://{{ preflightWrap.preflight.current_management_ip }}:8090）</span>，
        到时刷新这一页即可。别在窗口里断电或停 netd。</p>
    </template>

    <template v-else-if="wizardStep === 'done'">
      <h2>{{ modeLabel[wizardMode] }}已应用{{ pendingApply() ? '（等你确认）' : '' }}</h2>
      <p class="detail" v-if="wizardMsg">{{ wizardMsg }}</p>
      <p class="detail" v-if="netd && !netd.network_initialized">
        注意：网络核心报告还没完全初始化：{{ humanReasons(netd.network.reasons) }}。</p>
      <section class="panel client-card">
        <h3>{{ clientInstructions().title }}</h3>
        <dl class="info">
          <div v-for="row in clientInstructions().rows" :key="row[0]">
            <dt>{{ row[0] }}</dt><dd class="big-value">{{ row[1] }}</dd>
          </div>
        </dl>
        <ul><li v-for="(n, i) in clientInstructions().notes" :key="i" class="detail">{{ n }}</li></ul>
      </section>
      <button class="primary" @click="wizardSkipped = true; view = 'center'; page = 'overview'">
        进入 Center</button>
    </template>
  </main>

  <main v-else-if="view === 'login'" class="auth-page">
    <h1>MoyeOS Center</h1>
    <p class="detail">请输入管理员密码登录。</p>
    <label>密码<input v-model="password" type="password" autocomplete="current-password"
      @keyup.enter="submitLogin" /></label>
    <p v-if="authError" class="error">{{ authError }}</p>
    <button class="primary" @click="submitLogin">登录</button>
  </main>

  <div v-else class="layout">
    <aside class="sidenav">
      <div class="brand">
        <h1>MoyeOS</h1>
        <p>Center · v{{ health?.version ?? '-' }}</p>
      </div>
      <nav>
        <button :class="{ active: page === 'overview' }" @click="openPage('overview')">⌂ 首页</button>
        <button :class="{ active: page === 'interfaces' }" @click="openPage('interfaces')">▦ 系统信息</button>
        <button :class="{ active: ['wanlan','dhcp','dns','firewall','nat','portforward','routing','vlan','bridge','devices','traffic','diagnostics'].includes(page) }" @click="openPage('wanlan')">◎ 网络设置</button>
        <button :class="{ active: page === 'apps' }" @click="openPage('apps')">▞ 应用商店</button>
        <button :class="{ active: page === 'system' }" @click="openPage('system')">▣ 远程管理</button>
        <button @click="openPage('system')">↻ 更新升级</button>
        <button @click="openPage('overview')">ⓘ 关于我们</button>
      </nav>
      <nav class="subnav" v-if="['interfaces','wanlan','dhcp','dns','firewall','nat','portforward','routing','vlan','bridge','devices','traffic','diagnostics'].includes(page)">
        <button v-for="p in pages.filter(x => !['overview','apps','system'].includes(x.id))" :key="p.id"
          :class="{ active: page === p.id }" @click="openPage(p.id)">{{ p.label }}</button>
      </nav>
      <div class="side-foot">
        <span class="status" :class="{ ok: connected, bad: !connected }">
          <span class="dot" />{{ connected ? '后端已连接' : '后端未连接' }}
        </span>
        <button class="ghost" @click="logout">退出登录</button>
      </div>
    </aside>

    <main class="content">
      <section v-if="pendingApply()" class="pending-banner">
        <h3>新网络配置待确认 · 还剩 {{ pendingSecondsLeft() }} 秒</h3>
        <p>你能看到这一页，说明新地址是通的。<strong>点「确认保留」才算数</strong>；
          不点的话到点自动恢复旧配置
          <span v-if="pendingApply()?.old_management_ip">（管理地址 {{ pendingApply()?.old_management_ip }}）</span>。
          模式 {{ modeLabel[pendingApply()?.old_mode ?? ''] }} → {{ modeLabel[pendingApply()?.new_mode ?? ''] }}
          <span v-if="pendingApply()?.new_management_ip">，新管理地址 {{ pendingApply()?.new_management_ip }}</span>。</p>
        <p class="detail" v-if="pendingApply()?.last_error">上次恢复尝试：{{ pendingApply()?.last_error }}</p>
        <div class="row-actions">
          <button class="primary" @click="pendingAction('confirm')">确认保留新配置</button>
          <button class="ghost" @click="pendingAction('rollback')">立即恢复旧配置</button>
        </div>
        <p v-if="pendingMsg" class="detail">{{ pendingMsg }}</p>
      </section>
      <p v-else-if="pendingMsg" class="detail">{{ pendingMsg }}</p>
      <p v-if="(currentMode() === 'bypass' || currentMode() === 'desktop')
          && ['wanlan','dhcp','dns','nat','portforward','routing','vlan','bridge'].includes(page)"
        class="error">
        当前是{{ modeLabel[currentMode()] }}模式，这一页是主路由设置（只看不动，应用会被拦下）。
        改旁路由地址/网关/DNS 或切换模式，请到系统概览点「切换网络模式」。
      </p>
      <p v-if="setupNote" class="error">{{ setupNote }}</p>
      <p v-if="lastError" class="error">连接失败：{{ lastError }}（每 3 秒自动重试）</p>

      <template v-if="page === 'overview'">
        <section class="hero-home">
          <div class="hero-logo">M</div>
          <div class="hero-title"><h2>MoyeOS</h2><p>一台设备，多种可能</p></div>
          <span class="run-badge" :class="{ warn: !netd?.network_initialized }">
            ● {{ netd?.network_initialized ? '运行正常' : '待初始化' }} · {{ health?.version ?? '' }}</span>
        </section>
        <section class="home-cards">
          <article class="home-card"><div class="hc-icon">◎</div><div>
            <h3>上游网络</h3><p class="ok-text">{{ netd?.network.gateway ? '已连接' : '未配置' }}</p>
            <p class="detail">网关 {{ netd?.network.gateway || '-' }}</p></div></article>
          <article class="home-card"><div class="hc-icon">⌂</div><div>
            <h3>局域网</h3><p class="ok-text">{{ netd?.network_initialized ? '正常' : '未初始化' }}</p>
            <p class="detail">{{ netd?.network.management_ip || '-' }} · {{ modeLabel[currentMode()] }}</p></div></article>
          <article class="home-card"><div class="hc-icon">⇄</div><div>
            <h3>上下行流量</h3>
            <p>↑ {{ formatRate(totalRate().tx) }}</p><p>↓ {{ formatRate(totalRate().rx) }}</p></div></article>
          <article class="home-card spark">
            <div class="hc-head"><h3>CPU 使用率</h3>
              <p class="big">{{ resources ? resources.cpu_percent.toFixed(0) + '%' : '-' }}</p></div>
            <svg viewBox="0 0 100 36" preserveAspectRatio="none">
              <polygon :points="sparkArea(hist.cpu)" fill="#38bdf8" opacity="0.16"/>
              <polyline :points="spark(hist.cpu)" fill="none" stroke="#38bdf8" stroke-width="1.6" vector-effect="non-scaling-stroke"/>
              <circle cx="99" :cy="sparkLastY(hist.cpu)" r="1.8" fill="#38bdf8"/></svg>
            <p class="detail">{{ sparkRange(hist.cpu) }}</p></article>
          <article class="home-card spark">
            <div class="hc-head"><h3>内存使用率</h3>
              <p class="big">{{ resources ? resources.memory.used_percent.toFixed(0) + '%' : '-' }}</p></div>
            <svg viewBox="0 0 100 36" preserveAspectRatio="none">
              <polygon :points="sparkArea(hist.mem)" fill="#e879f9" opacity="0.14"/>
              <polyline :points="spark(hist.mem)" fill="none" stroke="#e879f9" stroke-width="1.6" vector-effect="non-scaling-stroke"/>
              <circle cx="99" :cy="sparkLastY(hist.mem)" r="1.8" fill="#e879f9"/></svg>
            <p class="detail" v-if="resources">已用 {{ formatBytes(resources.memory.used_bytes) }} / {{ formatBytes(resources.memory.total_bytes) }}（可用 {{ formatBytes(resources.memory.available_bytes) }}）· {{ sparkRange(hist.mem) }}</p></article>
          <article class="home-card spark">
            <div class="hc-head"><h3>磁盘使用率</h3>
              <p class="big">{{ resources ? resources.disk.used_percent.toFixed(0) + '%' : '-' }}</p></div>
            <svg viewBox="0 0 100 36" preserveAspectRatio="none">
              <polygon :points="sparkArea(hist.disk)" fill="#4ade80" opacity="0.14"/>
              <polyline :points="spark(hist.disk)" fill="none" stroke="#4ade80" stroke-width="1.6" vector-effect="non-scaling-stroke"/>
              <circle cx="99" :cy="sparkLastY(hist.disk)" r="1.8" fill="#4ade80"/></svg>
            <p class="detail" v-if="resources">已用 {{ formatBytes(resources.disk.used_bytes) }} / {{ formatBytes(resources.disk.total_bytes) }}· {{ sparkRange(hist.disk) }}</p></article>
        </section>
        <section class="panel devices-strip">
          <div><h3>在线设备</h3><p class="big">{{ devices.length }} 台</p></div>
          <button class="ghost" @click="openPage('devices')">查看详情 →</button>
        </section>
        <p v-if="netd && !netd.network_initialized" class="error">
          网络尚未初始化（账号已创建）：{{ humanReasons(netd.network.reasons) }}。
          <button class="ghost" @click="openWizard">选择网络模式</button>
          <details><summary>诊断详情</summary><span class="mono">{{ netd.network.reasons.join(', ') }}</span></details>
        </p>
        <p v-else-if="netdError" class="error">netd 不可用，网络状态未知：{{ netdError }}</p>
        <section class="panel" v-if="netd">
          <h3>网络模式：{{ modeLabel[currentMode()] }}
            <span class="detail">{{ netd.network_initialized ? '· 已初始化' : '· 未初始化' }}</span></h3>
          <dl class="info">
            <div><dt>管理地址</dt><dd>{{ netd.network.management_ip || 'DHCP 决定（无固定地址）' }}</dd></div>
            <div v-if="netd.network.gateway"><dt>网关（主路由）</dt><dd>{{ netd.network.gateway }}</dd></div>
            <div v-if="netd.network.bypass_interface"><dt>旁路由接口</dt><dd>{{ netd.network.bypass_interface }}（systemd-networkd）</dd></div>
            <div><dt>DHCP 服务</dt><dd>{{ netd.network.dhcp_enabled ? 'MoyeOS 提供' : currentMode() === 'bypass' ? '关（主路由发地址）' : '关' }}</dd></div>
            <div><dt>DNS</dt><dd>{{ { 'moyeos-dnsmasq': 'MoyeOS 提供', 'upstream-gateway': '主路由提供', 'networkmanager': 'NetworkManager / 主路由', 'none': '无' }[netd.network.dns_service] ?? netd.network.dns_service }}</dd></div>
            <div><dt>NAT</dt><dd>{{ netd.network.nat_configured ? '已下发（masquerade）' : '未下发' }}</dd></div>
            <div><dt>IP 转发</dt><dd>{{ netd.network.forwarding_configured ? 'MoyeOS 已下发' : 'MoyeOS 未下发（Docker 运行时可能自行开启）' }}</dd></div>
            <div v-if="currentMode() === 'bypass'"><dt>IPv6</dt><dd>不经旁路由（设备直达主路由，已知限制）</dd></div>
          </dl>
          <p class="detail" v-if="currentMode() === 'bypass' && netd.network.management_ip">
            想经它上网的设备：网关填 <strong>{{ netd.network.management_ip }}</strong>，
            DNS 填 <strong>{{ netd.network.dns_mode === 'upstream' ? netd.network.gateway : netd.network.management_ip }}</strong>。
            没改的设备不受影响。</p>
          <p class="detail">以上是配置与已下发文件的实际状态；「此刻网关通不通」不在初始化判定里
            （主路由重启一下不该报未初始化），要测连通性去网络诊断。</p>
          <button class="ghost" @click="openWizard">切换网络模式 / 改网络配置</button>
        </section>
        <section class="panel">
          <h3>系统信息</h3>
          <dl class="info" v-if="info">
            <div><dt>主机名</dt><dd>{{ info.hostname || '-' }}</dd></div>
            <div><dt>操作系统</dt><dd>{{ info.os_name }}{{ info.os_version ? `（${info.os_version}）` : '' }}</dd></div>
            <div><dt>内核</dt><dd>{{ info.kernel || '-' }}</dd></div>
            <div><dt>架构</dt><dd>{{ info.arch }}</dd></div>
            <div><dt>运行时间</dt><dd>{{ formatUptime(info.uptime_seconds) }}</dd></div>
          </dl>
          <p class="detail" v-else>等待后端数据…</p>
        </section>
      </template>

      <template v-else-if="page === 'interfaces'">
        <h2>网络接口</h2>
        <section class="panel">
          <div class="table-wrap" v-if="interfaces.length">
            <table>
              <thead><tr><th>名称</th><th>状态</th><th>角色</th><th>管理者</th><th>IP 地址</th><th>MAC</th><th>接收</th><th>发送</th></tr></thead>
              <tbody>
                <tr v-for="iface in interfaces" :key="iface.name">
                  <td>{{ iface.name }}</td>
                  <td>{{ iface.up ? '已启用' : '已禁用' }}</td>
                  <td>{{ iface.role }}</td>
                  <td>{{ iface.owner }}</td>
                  <td>{{ iface.ips.length ? iface.ips.join('，') : '-' }}</td>
                  <td class="mono">{{ iface.mac || '-' }}</td>
                  <td>{{ formatBytes(iface.rx_bytes) }}</td>
                  <td>{{ formatBytes(iface.tx_bytes) }}</td>
                </tr>
              </tbody>
            </table>
          </div>
          <p class="detail" v-else>等待后端数据…</p>
          <p class="detail">所有权：已分配 WAN/LAN 归 systemd-networkd（NetworkManager 中 unmanaged）；
            Wi-Fi/未分配归 NetworkManager；docker0/veth*/br-* 归 Docker；lo 归 kernel。
            角色在 WAN/LAN 页面配置并经 netd 下发，生成文件持久化在 /etc，重启生效。</p>
        </section>
      </template>


      <template v-else-if="page === 'wanlan' || page === 'dhcp' || page === 'dns'">
        <h2>{{ page === 'wanlan' ? 'WAN/LAN' : page === 'dhcp' ? 'DHCP' : 'DNS' }}</h2>
        <section class="panel">
          <p class="detail">路由接口由 systemd-networkd 管理，桌面连接仍归 NetworkManager；
            DHCP/DNS 由 dnsmasq 提供，NAT 与基础防火墙由 nftables 提供。
            应用失败会自动回滚到上一份配置。</p>
          <template v-if="page === 'wanlan'">
          <label>WAN 接口（DHCP 上行）
            <select v-model="wanName">
              <option value="" disabled>请选择</option>
              <option v-for="i in assignableInterfaces()" :key="i.name" :value="i.name">{{ i.name }}</option>
            </select>
          </label>
          <label>LAN 接口
            <select v-model="lanName">
              <option value="" disabled>请选择</option>
              <option v-for="i in assignableInterfaces()" :key="i.name" :value="i.name">{{ i.name }}</option>
            </select>
          </label>
          <label>LAN 地址（CIDR）<input v-model="lanAddress" /></label>
          <label>备用 WAN 接口（多 WAN，可空）
            <select v-model="wan2Name">
              <option value="">无</option>
              <option v-for="i in assignableInterfaces()" :key="i.name" :value="i.name">{{ i.name }}</option>
            </select>
          </label>
          <label class="inline"><input type="checkbox" v-model="failoverEnabled" /> 启用故障切换（备用 WAN 高路由优先级）</label>
          <label class="inline"><input type="checkbox" v-model="ipv6Enabled" /> 启用 LAN IPv6（ULA + SLAAC/RA）</label>
          <label>IPv6 LAN 前缀（/64）<input v-model="ipv6Prefix" /></label>
          </template>
          <template v-if="page === 'dhcp'">
          <p class="detail">DHCP 只在主路由模式由 MoyeOS 提供；旁路由模式地址仍由主路由发，MoyeOS 不开 DHCP。</p>
          <label>DHCP 地址池起始<input v-model="poolStart" /></label>
          <label>DHCP 地址池结束<input v-model="poolEnd" /></label>
          </template>
          <template v-if="page === 'dns'">
          <p class="detail">主路由模式 DNS 由 dnsmasq 转发到上游；旁路由 DNS 在网络向导里选（MoyeOS 或主路由）。</p>
          <label>DNS 上游（逗号分隔）<input v-model="upstreamDns" /></label>
          </template>
          <p v-if="netMsg" class="detail">{{ netMsg }}</p>
          <button class="primary" :disabled="netBusy || !wanName || !lanName || wanName === lanName" @click="applyNetwork">应用配置</button>
          <button class="ghost" :disabled="netBusy" @click="rollbackNetwork">回滚到上一份配置</button>
          <dl class="info" v-if="netConfig">
            <div><dt>已保存模式</dt><dd>{{ modeLabel[netConfig.mode || 'router'] ?? netConfig.mode }}</dd></div>
            <div v-if="netConfig.bypass"><dt>旁路由</dt><dd>{{ netConfig.bypass.interface }} · {{ netConfig.bypass.address }} · 网关 {{ netConfig.bypass.gateway }}</dd></div>
            <div v-for="i in netConfig.interfaces" :key="i.name"><dt>{{ i.role.toUpperCase() }}</dt><dd>{{ i.name }}{{ i.ipv4.address ? ' · ' + i.ipv4.address : ' · DHCP' }}</dd></div>
            <div><dt>DHCP</dt><dd>{{ netConfig.dhcp.enabled ? `开（${netConfig.dhcp.pool_start} – ${netConfig.dhcp.pool_end}）` : '关' }}</dd></div>
            <div><dt>DNS 上游</dt><dd>{{ netConfig.dns.upstreams?.join('，') || '未设置' }}</dd></div>
          </dl>
        </section>
      </template>


      <template v-else-if="page === 'firewall'">
        <h2>防火墙</h2>
        <section class="panel">
          <p class="detail" v-if="currentMode() === 'bypass'">旁路由模式：只放行同网段设备经本机转发到主路由（masquerade），
            不接管主路由的防火墙；自定义规则是主路由功能，此模式下只看不动。以下为当前 nftables 实际规则（真实数据）：</p>
          <p class="detail" v-else-if="currentMode() === 'desktop'">桌面网络模式：MoyeOS 不下发防火墙规则（Docker 自己的规则不受影响）。以下为当前 nftables 实际规则（真实数据）：</p>
          <p class="detail" v-else>主路由模式基础规则（input/forward 默认 drop、LAN 放行、已建立连接放行）随网络配置自动启用。
            以下为当前 nftables 实际规则（真实数据）：</p>
          <pre class="rules">{{ firewallText || '加载中…' }}</pre>
          <button class="ghost" @click="loadFirewall">刷新规则</button>
          <h3 style="margin-top:18px">自定义规则</h3>
          <div class="table-wrap" v-if="fwRules.length">
            <table><thead><tr><th>名称</th><th>方向</th><th>动作</th><th>协议</th><th>来源</th><th>目的端口</th><th>启用</th><th></th></tr></thead>
            <tbody><tr v-for="(r, idx) in fwRules" :key="idx">
              <td>{{ r.name }}</td><td>{{ r.direction }}</td><td>{{ r.action }}</td>
              <td>{{ r.proto || '任意' }}</td><td>{{ r.src_ip || '任意' }}</td><td>{{ r.dst_port || '-' }}</td>
              <td><input type="checkbox" v-model="r.enabled" /></td>
              <td><button class="ghost" @click="fwRules.splice(idx, 1)">删除</button></td>
            </tr></tbody></table>
          </div>
          <p class="detail" v-else>暂无自定义规则。</p>
          <label>名称<input v-model="newFw.name" /></label>
          <label>方向<select v-model="newFw.direction"><option value="input">input（入站本机）</option><option value="forward">forward（转发）</option></select></label>
          <label>动作<select v-model="newFw.action"><option value="accept">accept 放行</option><option value="drop">drop 丢弃</option></select></label>
          <label>协议<select v-model="newFw.proto"><option value="">任意</option><option value="tcp">tcp</option><option value="udp">udp</option><option value="icmp">icmp</option></select></label>
          <label>来源 IP/CIDR（可空）<input v-model="newFw.src_ip" /></label>
          <label>目的端口（0=任意）<input v-model.number="newFw.dst_port" type="number" /></label>
          <div class="row-actions">
            <button class="ghost" @click="addFwRule">添加规则</button>
            <button class="primary" :disabled="netBusy || !wanName || !lanName" @click="applyNetwork">应用配置</button>
          </div>
          <p v-if="netMsg" class="detail">{{ netMsg }}</p>
        </section>
      </template>

      <template v-else-if="page === 'nat' || page === 'portforward'">
        <h2>{{ page === 'nat' ? 'NAT' : '端口转发' }}</h2>
        <section class="panel">
          <p class="detail" v-if="currentMode() === 'bypass'">旁路由模式 NAT 已下发：同接口转发 masquerade 到管理地址，设备网关填本机即可。
            端口转发是主路由功能（DNAT 到 LAN 主机），旁路由下不提供——要在主路由上做转发，或切主路由模式。</p>
          <p class="detail" v-else-if="currentMode() === 'desktop'">桌面网络模式：MoyeOS 不做 NAT/端口转发。以下规则表仅主路由模式生效。</p>
          <p class="detail" v-else>NAT masquerade 随 WAN/LAN 配置自动启用（LAN→WAN）。
            端口转发为 DNAT：WAN 端口映射到 LAN 主机端口，应用失败自动回滚。</p>
          <div class="table-wrap" v-if="portForwards.length">
            <table><thead><tr><th>名称</th><th>协议</th><th>WAN 端口</th><th>LAN 主机</th><th>LAN 端口</th><th>启用</th><th></th></tr></thead>
            <tbody><tr v-for="(r, idx) in portForwards" :key="idx">
              <td>{{ r.name }}</td><td>{{ r.proto }}</td><td>{{ r.wan_port }}</td>
              <td>{{ r.lan_ip }}</td><td>{{ r.lan_port }}</td>
              <td><input type="checkbox" v-model="r.enabled" /></td>
              <td><button class="ghost" @click="portForwards.splice(idx, 1)">删除</button></td>
            </tr></tbody></table>
          </div>
          <p class="detail" v-else>暂无端口转发规则。</p>
          <label>名称<input v-model="newPf.name" /></label>
          <label>协议<select v-model="newPf.proto"><option value="tcp">tcp</option><option value="udp">udp</option><option value="tcpudp">tcp+udp</option></select></label>
          <label>WAN 端口<input v-model.number="newPf.wan_port" type="number" /></label>
          <label>LAN 主机 IP<input v-model="newPf.lan_ip" /></label>
          <label>LAN 端口<input v-model.number="newPf.lan_port" type="number" /></label>
          <div class="row-actions">
            <button class="ghost" @click="addPortForward">添加转发</button>
            <button class="primary" :disabled="netBusy || !wanName || !lanName" @click="applyNetwork">应用配置</button>
          </div>
          <p v-if="netMsg" class="detail">{{ netMsg }}</p>
        </section>
      </template>

      <template v-else-if="page === 'routing'">
        <h2>路由管理</h2>
        <section class="panel">
          <p class="detail">静态路由经 systemd-networkd 下发。策略路由开发中。</p>
          <div class="table-wrap" v-if="staticRoutes.length">
            <table><thead><tr><th>目标网段</th><th>网关</th><th>接口</th><th></th></tr></thead>
            <tbody><tr v-for="(r, idx) in staticRoutes" :key="idx">
              <td>{{ r.destination }}</td><td>{{ r.gateway }}</td><td>{{ r.interface || 'LAN' }}</td>
              <td><button class="ghost" @click="staticRoutes.splice(idx, 1)">删除</button></td>
            </tr></tbody></table>
          </div>
          <p class="detail" v-else>暂无静态路由。</p>
          <label>目标网段（CIDR）<input v-model="newRoute.destination" placeholder="10.10.0.0/16" /></label>
          <label>网关<input v-model="newRoute.gateway" /></label>
          <label>接口（空=LAN）<input v-model="newRoute.interface" /></label>
          <div class="row-actions">
            <button class="ghost" @click="addRoute">添加路由</button>
            <button class="primary" :disabled="netBusy || !wanName || !lanName" @click="applyNetwork">应用配置</button>
          </div>
          <p v-if="netMsg" class="detail">{{ netMsg }}</p>
        </section>
      </template>

      <template v-else-if="page === 'vlan'">
        <h2>VLAN</h2>
        <section class="panel">
          <p class="detail">802.1Q VLAN 子接口（systemd-networkd .netdev）。</p>
          <div class="table-wrap" v-if="vlans.length">
            <table><thead><tr><th>父接口</th><th>VLAN ID</th><th>地址</th><th></th></tr></thead>
            <tbody><tr v-for="(v, idx) in vlans" :key="idx">
              <td>{{ v.parent }}</td><td>{{ v.id }}</td><td>{{ v.address || '-' }}</td>
              <td><button class="ghost" @click="vlans.splice(idx, 1)">删除</button></td>
            </tr></tbody></table>
          </div>
          <p class="detail" v-else>暂无 VLAN。</p>
          <label>父接口
            <select v-model="newVlan.parent"><option value="" disabled>请选择</option>
              <option v-for="i in assignableInterfaces()" :key="i.name" :value="i.name">{{ i.name }}</option>
            </select></label>
          <label>VLAN ID（1-4094）<input v-model.number="newVlan.id" type="number" /></label>
          <label>地址（CIDR，可空）<input v-model="newVlan.address" /></label>
          <div class="row-actions">
            <button class="ghost" @click="addVlan">添加 VLAN</button>
            <button class="primary" :disabled="netBusy || !wanName || !lanName" @click="applyNetwork">应用配置</button>
          </div>
          <p v-if="netMsg" class="detail">{{ netMsg }}</p>
        </section>
      </template>

      <template v-else-if="page === 'bridge'">
        <h2>网桥</h2>
        <section class="panel">
          <p class="detail">网桥与成员口（systemd-networkd）。成员口加入网桥后不再独立寻址。</p>
          <div class="table-wrap" v-if="bridges.length">
            <table><thead><tr><th>名称</th><th>成员口</th><th>地址</th><th></th></tr></thead>
            <tbody><tr v-for="(b, idx) in bridges" :key="idx">
              <td>{{ b.name }}</td><td>{{ b.members.join(', ') }}</td><td>{{ b.address || '-' }}</td>
              <td><button class="ghost" @click="bridges.splice(idx, 1)">删除</button></td>
            </tr></tbody></table>
          </div>
          <p class="detail" v-else>暂无网桥。</p>
          <label>网桥名<input v-model="newBridge.name" /></label>
          <label>成员口（逗号分隔）<input v-model="newBridge.members" placeholder="ens5, ens6" /></label>
          <label>地址（CIDR，可空）<input v-model="newBridge.address" /></label>
          <div class="row-actions">
            <button class="ghost" @click="addBridge">添加网桥</button>
            <button class="primary" :disabled="netBusy || !wanName || !lanName" @click="applyNetwork">应用配置</button>
          </div>
          <p v-if="netMsg" class="detail">{{ netMsg }}</p>
        </section>
      </template>

      <template v-else-if="page === 'devices'">
        <h2>在线设备</h2>
        <section class="panel">
          <p class="detail">来自 DHCP 租约与 ARP 表的真实数据。</p>
          <div class="table-wrap" v-if="devices.length">
            <table><thead><tr><th>IP</th><th>MAC</th><th>主机名</th><th>来源</th></tr></thead>
            <tbody><tr v-for="d in devices" :key="d.ip">
              <td>{{ d.ip }}</td><td class="mono">{{ d.mac }}</td>
              <td>{{ d.hostname || '-' }}</td><td>{{ d.source === 'dhcp-lease' ? 'DHCP 租约' : 'ARP' }}</td>
            </tr></tbody></table>
          </div>
          <p class="detail" v-else>暂无设备记录（尚无租约/ARP 条目）。</p>
          <p v-if="devicesMsg" class="error">{{ devicesMsg }}</p>
          <button class="ghost" @click="loadDevices">刷新</button>
        </section>
      </template>

      <template v-else-if="page === 'traffic'">
        <h2>流量监控</h2>
        <section class="panel">
          <p class="detail">接口计数器真实数据，每 3 秒刷新并计算速率。历史流量开发中。</p>
          <div class="table-wrap" v-if="trafficRows.length">
            <table><thead><tr><th>接口</th><th>接收速率</th><th>发送速率</th><th>累计接收</th><th>累计发送</th></tr></thead>
            <tbody><tr v-for="t in trafficRows" :key="t.name">
              <td>{{ t.name }}</td>
              <td>{{ formatBytes(t.rxRate) }}/s</td><td>{{ formatBytes(t.txRate) }}/s</td>
              <td>{{ formatBytes(t.rx) }}</td><td>{{ formatBytes(t.tx) }}</td>
            </tr></tbody></table>
          </div>
          <p class="detail" v-else>等待后端数据…</p>
        </section>
      </template>

      <template v-else-if="page === 'diagnostics'">
        <h2>网络诊断</h2>
        <section class="panel">
          <p class="detail">经 netd 受控后端执行（固定命令，目标严格校验，无任意 shell）。</p>
          <label>类型<select v-model="diagKind">
            <option value="ping">Ping</option><option value="dns">DNS 解析</option>
            <option value="traceroute">Traceroute</option></select></label>
          <label>目标（IP 或主机名）<input v-model="diagTarget" /></label>
          <button class="primary" :disabled="diagBusy" @click="runDiagnose">开始诊断</button>
          <pre class="rules" v-if="diagOut">{{ diagOut }}</pre>
        </section>
      </template>

      <template v-else-if="page === 'apps'">
        <h2>应用商店</h2>
        <p class="detail">系统能装的应用都在这里：网络与系统必需、Docker 应用、二进制应用。标「系统预置 · 离线秒装」的无需联网；标「在线下载」的安装时需联网下载，卡片上已注明来源。</p>
        <div class="store-meta">
          <span>目录来源：{{ storeState === 'error' && !storeSource && !storeIndexState ? '目录获取失败' : storeSourceLabel() }}<span v-if="storeIndexState && storeIndexState.endsWith('-bundled')">（{{ { 'unreachable-bundled': '远程不可达', 'unsigned-bundled': '远程未签名', 'signature-invalid-bundled': '远程验签失败' }[storeIndexState] }}）</span></span>
          <span>上次同步：{{ storeSyncLabel() }}</span>
          <span v-if="storeCatalogVersion">目录版本：{{ storeCatalogVersion }}</span>
          <button class="ghost" :disabled="storeState === 'loading'" @click="loadStore(true)">{{ storeRefreshing ? '刷新中…' : '刷新目录' }}</button>
        </div>
        <div class="store-bar">
          <button v-for="c in ['全部', ...storeCats]" :key="c" class="ghost"
            :class="{ active: storeCat === c }" @click="storeCat = c">{{ c }}</button>
          <input v-model="storeQuery" placeholder="搜索应用" class="store-search" />
        </div>
        <p v-if="appMsg" class="detail">{{ appMsg }}</p>
        <p v-if="storeWarning" class="error">{{ storeWarning }}</p>
        <section v-if="(storeState === 'loading' || storeState === 'idle') && storeItems.length === 0" class="panel">
          <p class="detail">正在加载应用目录…</p>
        </section>
        <section v-else-if="storeState === 'error' && storeItems.length === 0" class="panel">
          <p class="error">应用目录加载失败：{{ storeError }}</p>
          <div class="row-actions">
            <button class="primary" @click="loadStore(true)">重试</button>
          </div>
        </section>
        <p v-if="storeState === 'error' && storeItems.length > 0" class="error">
          目录刷新失败：{{ storeError }}（以下为上次加载的目录）
          <button class="ghost" @click="loadStore(true)">重试</button></p>
        <p v-if="storeState === 'ready' && storeFiltered().length === 0" class="detail">
          没有符合「{{ storeCat }}<span v-if="storeQuery"> · {{ storeQuery }}</span>」的应用（目录共 {{ storeItems.length }} 个）。</p>
        <section v-if="storeFiltered().length > 0" class="store-grid">
          <article v-for="i in storeFiltered()" :key="i.id" class="store-card">
            <div class="store-icon"><img v-if="storeIcon(i)" :src="storeIcon(i)!" :alt="i.name"/><span v-else>{{ i.name.slice(0, 1) }}</span></div>
            <h3>{{ i.name }}</h3>
            <p class="detail">{{ i.desc }}</p>
            <p v-if="storeItemSource(i)" class="store-source" :class="i.kind">{{ storeItemSource(i) }}</p>
            <p class="detail">{{ i.category }} · {{ i.version }} · {{ i.size }}
              <span v-if="i.ports?.length">· 端口 {{ i.ports.join(', ') }}</span></p>
            <p v-if="i.warning" class="error">{{ i.warning }}</p>
            <p class="ok-text" v-if="i.installed">已安装<span v-if="i.installed_version"> · {{ i.installed_version }}</span></p>
            <div class="row-actions">
              <button v-if="!i.installed" class="primary" :disabled="storeBusy === i.id" @click="storeOp('install', i)">安装</button>
              <template v-else>
                <button class="ghost" :disabled="storeBusy === i.id" @click="storeOp('upgrade', i)">升级</button>
                <button v-if="i.id !== 'moyeos-center'" class="ghost" :disabled="storeBusy === i.id" @click="storeOp('uninstall', i)">卸载</button>
              </template>
            </div>
          </article>
        </section>
      </template>

      <template v-else-if="page === 'system'">
        <h2>系统管理</h2>
        <section class="panel">
          <h3>网络核心（moyeos-netd）</h3>
          <dl class="info" v-if="netd">
            <div><dt>状态</dt><dd>运行中</dd></div>
            <div><dt>版本</dt><dd>{{ netd.version }}</dd></div>
            <div><dt>账号初始化</dt><dd>{{ netd.account_setup_done ? '已完成' : '未完成' }}</dd></div>
            <div><dt>网络初始化</dt><dd>{{ netd.network_initialized ? '已完成' : '未完成：' + humanReasons(netd.network.reasons) }}</dd></div>
            <div><dt>配置版本</dt><dd>{{ netd.config_version }}</dd></div>
            <div><dt>运行时间</dt><dd>{{ formatUptime(netd.uptime_seconds) }}</dd></div>
          </dl>
          <p class="error" v-else>netd 不可用：{{ netdError }}</p>
        </section>
        <section class="panel">
          <h3>远程访问（默认关闭）</h3>
          <p class="detail">SSH 与远程桌面（xrdp）默认关闭。开启后仅建议局域网使用，
            切勿把 22/3389 端口转发到公网/WAN。</p>
          <p class="detail">局域网 Web 管理：{{ remote.lan_web?.enabled === false ? '已关闭' : '已开启' }}
            <span v-for="ip in (remote.lan_web?.ips ?? [])" :key="ip"> http://{{ ip }}:8090</span>
            （无显示器时用局域网其他设备浏览器打开；WAN 不可达）</p>
          <dl class="info">
            <div><dt>SSH</dt><dd>{{ remote.ssh?.active ? '运行中' : '已关闭' }}</dd></div>
            <div><dt>远程桌面 xrdp</dt><dd>{{ remote.xrdp?.active ? '运行中' : '已关闭' }}</dd></div>
          </dl>
          <p v-if="remoteMsg" class="detail">{{ remoteMsg }}</p>
          <div class="row-actions">
            <button class="ghost" @click="toggleRemote('lan_web', remote.lan_web?.enabled === false)">{{ remote.lan_web?.enabled === false ? '开启局域网 Web' : '关闭局域网 Web' }}</button>
            <button class="ghost" @click="toggleRemote('ssh', !remote.ssh?.active)">{{ remote.ssh?.active ? '关闭 SSH' : '开启 SSH' }}</button>
            <button class="ghost" @click="toggleRemote('xrdp', !remote.xrdp?.active)">{{ remote.xrdp?.active ? '关闭远程桌面' : '开启远程桌面' }}</button>
          </div>
          <h4>允许的访问域名（隧道/反向代理）</h4>
          <p class="detail">用 Cloudflare Tunnel 等域名打开本页面时，把域名填在这里（一行一个，
            不要带 http:// 和端口）。局域网 IP 和 moyeos.local 本来就放行，不用填。
            保存立即生效；这只放行域名，不改变登录要求。</p>
          <textarea v-model="allowedHostsText" rows="3" placeholder="moyeos.example.com" style="width:100%"></textarea>
          <p v-if="allowedHostsEnv.length" class="detail">另有环境变量放行：{{ allowedHostsEnv.join('、') }}</p>
          <p v-if="allowedHostsMsg" class="detail">{{ allowedHostsMsg }}</p>
          <div class="row-actions">
            <button class="primary" @click="saveAllowedHosts">保存域名白名单</button>
          </div>
        </section>
        <section class="panel">
          <h3>系统更新</h3>
          <dl class="info" v-if="updateStatus">
            <div><dt>MoyeOS 版本</dt><dd>{{ updateStatus.version }}</dd></div>
            <div><dt>可升级包</dt><dd>{{ updateStatus.upgradable }}</dd></div>
            <div><dt>上次检查</dt><dd>{{ updateStatus.checked_at || '尚未联网检查' }}</dd></div>
            <div><dt>需要重启</dt><dd>{{ updateStatus.reboot_required ? '是' : '否' }}</dd></div>
          </dl>
          <p class="detail" v-if="updateStatus?.note">{{ updateStatus.note }}</p>
          <div class="table-wrap" v-if="updateStatus?.packages.length">
            <table><thead><tr><th>包</th><th>当前</th><th>候选</th><th>架构</th></tr></thead>
            <tbody><tr v-for="pkg in updateStatus.packages" :key="pkg.name">
              <td>{{ pkg.name }}</td><td>{{ pkg.current || '-' }}</td>
              <td>{{ pkg.candidate }}</td><td>{{ pkg.arch || '-' }}</td>
            </tr></tbody></table>
          </div>
          <p v-if="updateMsg" class="detail">{{ updateMsg }}</p>
          <div class="row-actions">
            <button class="ghost" :disabled="updateBusy" @click="checkUpdate">检查更新</button>
            <button class="primary" :disabled="updateBusy || !updateStatus?.upgradable" @click="applyUpdate">立即升级</button>
          </div>
          <pre class="rules" v-if="updateOutput">{{ updateOutput }}</pre>
        </section>
        <section class="panel">
          <h3>备份与恢复</h3>
          <p class="detail">备份包含网络配置与应用注册表，不含管理员/系统密码与 WireGuard 私钥；
            恢复时先备份当前配置（可回滚），应用从本机安装包重装。</p>
          <div class="row-actions">
            <a class="ghost" href="/api/v1/system/backup" download>下载备份</a>
            <label class="ghost">恢复备份<input type="file" accept=".json,application/json"
              :disabled="backupBusy" @change="restoreBackupFile" /></label>
          </div>
          <p v-if="backupMsg" class="detail">{{ backupMsg }}</p>
        </section>
        <section class="panel">
          <h3>降级准备（回 1.0.1 前）</h3>
          <p class="detail">1.0.1 读不懂旁路由/桌面配置，直接降级等于网络失联。
            先检查：主路由配置会剥掉新字段直接放行；旁路由/桌面必须先恢复升级前的旧配置，
            没有旧备份会明确拒绝。会换网络的执行只许本机桌面。</p>
          <dl class="info" v-if="downgradeInfo">
            <div><dt>当前模式</dt><dd>{{ modeLabel[downgradeInfo.current_mode] ?? downgradeInfo.current_mode }}</dd></div>
            <div><dt>1.0.1 能直接懂</dt><dd>{{ downgradeInfo.compatible_1_0_1 ? '是' : '否' }}</dd></div>
            <div><dt>升级前备份</dt><dd>{{ downgradeInfo.pre_1_0_2_backup_exists ? downgradeInfo.pre_1_0_2_backup_path : '无' }}</dd></div>
            <div v-if="downgradeInfo.note"><dt>说明</dt><dd>{{ downgradeInfo.note }}</dd></div>
          </dl>
          <p v-if="downgradeMsg" class="detail">{{ downgradeMsg }}</p>
          <div class="row-actions">
            <button class="ghost" @click="checkDowngrade">检查降级兼容性</button>
            <button class="ghost" :disabled="!downgradeInfo" @click="runDowngrade">执行降级准备</button>
          </div>
        </section>
        <section class="panel">
          <h3>系统日志</h3>
          <label>服务<select v-model="logUnit">
            <option v-for="u in logUnits" :key="u" :value="u">{{ u }}</option></select></label>
          <label>行数<input v-model.number="logLines" type="number" min="1" max="500" /></label>
          <button class="ghost" :disabled="logBusy" @click="loadLogs">刷新日志</button>
          <pre class="rules">{{ logText || '加载中…' }}</pre>
        </section>
      </template>

      <template v-else>
        <h2>{{ pages.find(p => p.id === page)?.label }}</h2>
        <section class="panel dev">
          <p class="dev-badge">开发中</p>
          <p class="detail">{{ pages.find(p => p.id === page)?.planned }}</p>
          <p class="detail">此页面尚未实现，不显示任何数据。</p>
        </section>
      </template>

      <footer class="footer">MoyeOS Center · 本地管理（127.0.0.1:8090）· 路由核心 netd 独立运行</footer>
    </main>
  </div>
</template>
