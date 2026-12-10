<script setup lang="ts">
import { onBeforeUnmount, onMounted, ref } from 'vue'

interface NetworkState {
  initialized: boolean; interfaces_configured: boolean; wan_assigned: boolean
  lan_assigned: boolean; dhcp_enabled: boolean; dnsmasq_generated: boolean
  nftables_generated: boolean; generated_files_verified: boolean; reasons: string[]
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
  { id: 'apps', label: '应用管理', planned: '' },
  { id: 'system', label: '系统管理', planned: '' },
]

const view = ref<'loading' | 'setup' | 'network-wizard' | 'login' | 'center'>('loading')
const wizardSkipped = ref(false)
const wizardMsg = ref('')
const page = ref<PageId>('overview')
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
  constructor(status: number, message: string) { super(message); this.status = status }
}

async function fetchJSON<T>(path: string, init?: RequestInit): Promise<T> {
  const res = await fetch(path, init)
  const body = await res.json().catch(() => ({}))
  if (!res.ok) {
    const msg = (body as any)?.error?.message ?? `${path} 返回 ${res.status}`
    throw new ApiError(res.status, msg)
  }
  return body as T
}

async function refresh() {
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
    view.value = 'center'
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
    if (netd.value && !netd.value.network_initialized && !wizardSkipped.value) {
      await loadNetConfig()
      view.value = 'network-wizard'
    }
  } catch (e) {
    if (e instanceof ApiError && e.status === 401) { view.value = 'login'; return }
    if (e instanceof ApiError && e.status === 409) { view.value = 'setup'; return }
    connected.value = false
    lastError.value = e instanceof Error ? e.message : String(e)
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
        '账号已创建，网络尚未初始化：请在向导中分配 WAN/LAN 后应用配置。'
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

async function applyNetwork(): Promise<boolean> {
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
    netMsg.value = `应用失败（已自动回滚，未保存为新配置）：${e instanceof Error ? e.message : String(e)}`
    return false
  } finally {
    netBusy.value = false
  }
}

async function applyFromWizard() {
  wizardMsg.value = ''
  const ok = await applyNetwork()
  wizardMsg.value = netMsg.value
  if (ok && netd.value?.network_initialized) {
    view.value = 'center'
    page.value = 'overview'
  }
}

function skipWizard() {
  wizardSkipped.value = true
  view.value = 'center'
}

async function openWizard() {
  wizardSkipped.value = false
  wizardMsg.value = ''
  await loadNetConfig()
  view.value = 'network-wizard'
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
}
async function toggleRemote(service: string, enabled: boolean) {
  if (enabled && !window.confirm(`开启 ${service} 远程访问？仅建议在局域网内使用，切勿暴露到公网/WAN。`)) return
  try {
    await fetchJSON('/api/v1/system/remote/toggle', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ service, enabled }) })
    remoteMsg.value = `${service} 已${enabled ? '开启' : '关闭'}`
    await loadRemote()
  } catch (e) { remoteMsg.value = e instanceof Error ? e.message : String(e) }
}

function openPage(id: PageId) {
  page.value = id
  if (['wanlan', 'dhcp', 'dns', 'firewall', 'nat', 'portforward', 'routing', 'vlan', 'bridge'].includes(id)) void loadNetConfig()
  if (id === 'firewall') void loadFirewall()
  if (id === 'devices') void loadDevices()
  if (id === 'apps') void loadApps()
  if (id === 'system') { void loadUpdateStatus(); void loadLogs(); void loadRemote() }
}

onMounted(() => {
  void refresh()
  timer = window.setInterval(() => { if (view.value === 'center') void refresh() }, 3000)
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
      <strong>账号创建完成不等于网络已初始化</strong>：下一步向导
      分配 WAN/LAN 并应用配置后，路由/DHCP/DNS/NAT 才生效。
    </p>
    <label>管理员密码<input v-model="password" type="password" autocomplete="new-password" /></label>
    <label>再次输入<input v-model="confirm" type="password" autocomplete="new-password"
      @keyup.enter="submitSetup" /></label>
    <p v-if="authError" class="error">{{ authError }}</p>
    <button class="primary" @click="submitSetup">创建账号，下一步配置网络</button>
  </main>

  <main v-else-if="view === 'network-wizard'" class="auth-page">
    <h1>首次初始化（第 2 步：网络）</h1>
    <p class="detail">第 1 步账号已完成。<strong>网络尚未初始化</strong>：
      请选择 WAN（上行）与 LAN（内网）接口并应用配置。应用会校验、
      备份、下发 systemd-networkd/dnsmasq/nftables、落盘回读校验
      并做健康检查，失败自动回滚且在此显示原因。</p>
    <p class="detail" v-if="netd">未初始化原因：{{ netd.network.reasons.join(', ') || '-' }}</p>
    <p class="error" v-if="assignableInterfaces().length < 2">
      可分配接口不足 2 个（已排除 lo、Docker 接口与 Wi-Fi），
      请确认第二张网卡已连接/被系统识别后再重试，或先跳过进入 Center。
    </p>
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
    <p class="detail">Wi-Fi 与未分配接口归 NetworkManager，docker0/veth*/br-* 归 Docker，
      不在此分配，避免多方抢同一接口。</p>
    <p v-if="wizardMsg" class="error">{{ wizardMsg }}</p>
    <button class="primary" :disabled="netBusy || !wanName || !lanName || wanName === lanName"
      @click="applyFromWizard">应用配置并验证网络初始化</button>
    <button class="ghost" :disabled="netBusy" @click="skipWizard">稍后配置，进入 Center</button>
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
        <button v-for="p in pages" :key="p.id" :class="{ active: page === p.id }"
          @click="openPage(p.id)">{{ p.label }}</button>
      </nav>
      <div class="side-foot">
        <span class="status" :class="{ ok: connected, bad: !connected }">
          <span class="dot" />{{ connected ? '后端已连接' : '后端未连接' }}
        </span>
        <button class="ghost" @click="logout">退出登录</button>
      </div>
    </aside>

    <main class="content">
      <p v-if="setupNote" class="error">{{ setupNote }}</p>
      <p v-if="lastError" class="error">连接失败：{{ lastError }}（每 3 秒自动重试）</p>

      <template v-if="page === 'overview'">
        <h2>系统概览</h2>
        <p v-if="netd && !netd.network_initialized" class="error">
          网络尚未初始化（账号已创建）：{{ netd.network.reasons.join(', ') }}。
          路由/DHCP/DNS/NAT 未生效。
          <button class="ghost" @click="openWizard">打开 WAN/LAN 向导</button>
        </p>
        <p v-else-if="netdError" class="error">netd 不可用，网络状态未知：{{ netdError }}</p>
        <section class="cards">
          <article class="card">
            <h3>CPU 使用率</h3>
            <p class="big">{{ resources ? resources.cpu_percent.toFixed(1) + '%' : '-' }}</p>
            <div class="bar"><div class="fill" :style="{ width: `${Math.min(100, resources?.cpu_percent ?? 0)}%` }" /></div>
          </article>
          <article class="card">
            <h3>内存</h3>
            <p class="big">{{ resources ? resources.memory.used_percent.toFixed(1) + '%' : '-' }}</p>
            <div class="bar"><div class="fill" :style="{ width: `${Math.min(100, resources?.memory.used_percent ?? 0)}%` }" /></div>
            <p class="detail" v-if="resources">
              已用 {{ formatBytes(resources.memory.used_bytes) }} /
              总量 {{ formatBytes(resources.memory.total_bytes) }} ·
              可用 {{ formatBytes(resources.memory.available_bytes) }}
            </p>
          </article>
          <article class="card">
            <h3>磁盘（根分区 /）</h3>
            <p class="big">{{ resources ? resources.disk.used_percent.toFixed(1) + '%' : '-' }}</p>
            <div class="bar"><div class="fill" :style="{ width: `${Math.min(100, resources?.disk.used_percent ?? 0)}%` }" /></div>
            <p class="detail" v-if="resources">
              已用 {{ formatBytes(resources.disk.used_bytes) }} /
              总量 {{ formatBytes(resources.disk.total_bytes) }} ·
              可用 {{ formatBytes(resources.disk.available_bytes) }}
            </p>
          </article>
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
          <label>DHCP 地址池起始<input v-model="poolStart" /></label>
          <label>DHCP 地址池结束<input v-model="poolEnd" /></label>
          <label>DNS 上游（逗号分隔）<input v-model="upstreamDns" /></label>
          <label>备用 WAN 接口（多 WAN，可空）
            <select v-model="wan2Name">
              <option value="">无</option>
              <option v-for="i in assignableInterfaces()" :key="i.name" :value="i.name">{{ i.name }}</option>
            </select>
          </label>
          <label class="inline"><input type="checkbox" v-model="failoverEnabled" /> 启用故障切换（备用 WAN 高路由优先级）</label>
          <label class="inline"><input type="checkbox" v-model="ipv6Enabled" /> 启用 LAN IPv6（ULA + SLAAC/RA）</label>
          <label>IPv6 LAN 前缀（/64）<input v-model="ipv6Prefix" /></label>
          <p v-if="netMsg" class="detail">{{ netMsg }}</p>
          <button class="primary" :disabled="netBusy || !wanName || !lanName || wanName === lanName" @click="applyNetwork">应用配置</button>
          <button class="ghost" :disabled="netBusy" @click="rollbackNetwork">回滚到上一份配置</button>
          <p class="detail" v-if="netConfig">当前已保存配置：{{ JSON.stringify(netConfig) }}</p>
        </section>
      </template>


      <template v-else-if="page === 'firewall'">
        <h2>防火墙</h2>
        <section class="panel">
          <p class="detail">基础规则（input/forward 默认 drop、LAN 放行、已建立连接放行）随网络配置自动启用。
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
          <p class="detail">NAT masquerade 随 WAN/LAN 配置自动启用（LAN→WAN）。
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
        <h2>应用管理</h2>
        <section class="panel">
          <p class="detail">独立桌面应用：安装后生成桌面与菜单入口，后台服务与窗口分离，
            卸载默认保留配置与数据。</p>
          <div class="table-wrap" v-if="apps.length">
            <table>
              <thead><tr><th>应用</th><th>版本</th><th>说明</th><th>类型</th><th>操作</th></tr></thead>
              <tbody>
                <tr v-for="a in apps" :key="a.manifest.id">
                  <td>{{ a.manifest.name }}</td>
                  <td>{{ a.manifest.version }}</td>
                  <td>{{ a.manifest.description ?? '-' }}</td>
                  <td>{{ a.preinstalled ? '预装' : '已安装' }}</td>
                  <td><button v-if="!a.preinstalled" class="ghost" @click="uninstallApp(a.manifest.id)">卸载</button></td>
                </tr>
              </tbody>
            </table>
          </div>
          <p class="detail" v-else>暂无已注册应用。</p>
          <p v-if="appMsg" class="detail">{{ appMsg }}</p>
          <div class="row-actions">
            <button v-if="!apps.some(a => a.manifest.id === 'moyeos-mihomo-manager')" class="primary" @click="installApp('moyeos-mihomo-manager')">安装 Mihomo Manager</button>
            <button v-if="!apps.some(a => a.manifest.id === 'moyeos-docker-manager')" class="primary" @click="installApp('moyeos-docker-manager')">安装 Docker Manager</button>
            <button v-if="!apps.some(a => a.manifest.id === 'moyeos-adguard-manager')" class="primary" @click="installApp('moyeos-adguard-manager')">安装 AdGuard Manager</button>
            <button v-if="!apps.some(a => a.manifest.id === 'moyeos-wireguard-manager')" class="primary" @click="installApp('moyeos-wireguard-manager')">安装 WireGuard Manager</button>
            <button v-if="!apps.some(a => a.manifest.id === 'moyeos-hello')" class="ghost" @click="installApp('moyeos-hello')">安装示例应用 Hello</button>
          </div>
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
            <div><dt>网络初始化</dt><dd>{{ netd.network_initialized ? '已完成' : '未完成：' + netd.network.reasons.join(', ') }}</dd></div>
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
