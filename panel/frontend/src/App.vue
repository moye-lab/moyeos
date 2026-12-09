<script setup lang="ts">
import { onBeforeUnmount, onMounted, ref } from 'vue'

interface Health { status: string; name: string; version: string; setup_required: boolean; time: string }
interface SystemInfo {
  name: string; version: string; hostname: string; os_name: string
  os_version: string; kernel: string; arch: string; uptime_seconds: number
}
interface Usage { total_bytes: number; used_bytes: number; available_bytes: number; used_percent: number }
interface Resources { cpu_percent: number; memory: Usage; disk: Usage & { mount: string } }
interface InterfaceInfo {
  name: string; up: boolean; mac: string; ips: string[]; rx_bytes: number; tx_bytes: number
}
interface NetdStatus { version: string; setup_done: boolean; config_version: number; uptime_seconds: number }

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
  { id: 'firewall', label: '防火墙', planned: '基础防火墙已随 WAN/LAN 应用自动启用（nftables inet moyeos）；自定义规则管理 Phase 4。' },
  { id: 'nat', label: 'NAT', planned: 'NAT masquerade 已随 WAN/LAN 应用自动启用；端口转发见对应页面（Phase 4）。' },
  { id: 'portforward', label: '端口转发', planned: 'DNAT 端口映射（nftables，Phase 4）。' },
  { id: 'routing', label: '路由管理', planned: '静态路由与策略路由（Phase 4）。' },
  { id: 'vlan', label: 'VLAN', planned: '802.1Q VLAN 接口（systemd-networkd，Phase 4）。' },
  { id: 'bridge', label: '网桥', planned: '网桥与成员口管理（systemd-networkd，Phase 4）。' },
  { id: 'devices', label: '在线设备', planned: '在线设备、DHCP 租约与设备流量（Phase 4）。' },
  { id: 'traffic', label: '流量监控', planned: '接口与设备维度的实时/历史流量（Phase 4）。' },
  { id: 'diagnostics', label: '网络诊断', planned: '连通性、DNS 解析与路由追踪工具（Phase 4）。' },
  { id: 'apps', label: '应用管理', planned: '' },
  { id: 'system', label: '系统管理', planned: '' },
]

const view = ref<'loading' | 'setup' | 'login' | 'center'>('loading')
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
    view.value = 'center'
    lastError.value = ''
    try {
      netd.value = await fetchJSON<NetdStatus>('/api/v1/netd/status')
      netdError.value = ''
    } catch (e) {
      netd.value = null
      netdError.value = e instanceof Error ? e.message : String(e)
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


interface NetConfig {
  version: number
  interfaces: { name: string; role: string; ipv4: { mode: string; address?: string; gateway?: string; dns?: string[] } }[]
  dhcp: { enabled: boolean; pool_start?: string; pool_end?: string; lease_seconds?: number }
  dns: { upstreams?: string[] }
  nat_enabled: boolean
  firewall_enabled: boolean
}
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

async function loadNetConfig() {
  try {
    const cfg = await fetchJSON<NetConfig>('/api/v1/network/config')
    netConfig.value = cfg
    const wan = cfg.interfaces.find(i => i.role === 'wan')
    const lan = cfg.interfaces.find(i => i.role === 'lan')
    if (wan) wanName.value = wan.name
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
  return {
    version: 1,
    interfaces: [
      { name: wanName.value, role: 'wan', ipv4: { mode: 'dhcp' } },
      { name: lanName.value, role: 'lan', ipv4: { mode: 'static', address: lanAddress.value } },
    ],
    dhcp: { enabled: true, pool_start: poolStart.value, pool_end: poolEnd.value, lease_seconds: 86400 },
    dns: { upstreams: upstreamDns.value.split(/[\s,]+/).filter(Boolean) },
    nat_enabled: true,
    firewall_enabled: true,
  }
}

async function applyNetwork() {
  netBusy.value = true
  netMsg.value = '正在应用（校验→备份→下发→健康检查，失败自动回滚）…'
  try {
    const res = await fetchJSON<any>('/api/v1/network/apply', {
      method: 'POST', headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(buildConfig()),
    })
    netMsg.value = `应用成功：${res.note}（健康检查 ${res.health ?? '-'}）`
    await loadNetConfig()
  } catch (e) {
    netMsg.value = `应用失败：${e instanceof Error ? e.message : String(e)}`
  } finally {
    netBusy.value = false
  }
}

async function rollbackNetwork() {
  netBusy.value = true
  try {
    const res = await fetchJSON<any>('/api/v1/network/rollback', { method: 'POST' })
    netMsg.value = `已回滚：${res.note}`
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

function openPage(id: PageId) {
  page.value = id
  if (id === 'wanlan' || id === 'dhcp' || id === 'dns') void loadNetConfig()
  if (id === 'apps') void loadApps()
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
    <h1>MoyeOS 首次初始化</h1>
    <p class="detail">
      本系统没有默认密码。请设置管理员密码（至少 8 位）：
      它同时作为系统账号 <code>moye</code> 的登录密码。
      初始化完成后桌面自动登录将关闭，下次开机用此密码登录。
    </p>
    <label>管理员密码<input v-model="password" type="password" autocomplete="new-password" /></label>
    <label>再次输入<input v-model="confirm" type="password" autocomplete="new-password"
      @keyup.enter="submitSetup" /></label>
    <p v-if="authError" class="error">{{ authError }}</p>
    <button class="primary" @click="submitSetup">完成初始化</button>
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
              <thead><tr><th>名称</th><th>状态</th><th>IP 地址</th><th>MAC</th><th>接收</th><th>发送</th></tr></thead>
              <tbody>
                <tr v-for="iface in interfaces" :key="iface.name">
                  <td>{{ iface.name }}</td>
                  <td>{{ iface.up ? '已启用' : '已禁用' }}</td>
                  <td>{{ iface.ips.length ? iface.ips.join('，') : '-' }}</td>
                  <td class="mono">{{ iface.mac || '-' }}</td>
                  <td>{{ formatBytes(iface.rx_bytes) }}</td>
                  <td>{{ formatBytes(iface.tx_bytes) }}</td>
                </tr>
              </tbody>
            </table>
          </div>
          <p class="detail" v-else>等待后端数据…</p>
          <p class="detail">接口角色在 WAN/LAN 页面配置并经 netd 下发（systemd-networkd）。</p>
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
              <option v-for="i in interfaces.filter(x => x.name !== 'lo')" :key="i.name" :value="i.name">{{ i.name }}</option>
            </select>
          </label>
          <label>LAN 接口
            <select v-model="lanName">
              <option value="" disabled>请选择</option>
              <option v-for="i in interfaces.filter(x => x.name !== 'lo')" :key="i.name" :value="i.name">{{ i.name }}</option>
            </select>
          </label>
          <label>LAN 地址（CIDR）<input v-model="lanAddress" /></label>
          <label>DHCP 地址池起始<input v-model="poolStart" /></label>
          <label>DHCP 地址池结束<input v-model="poolEnd" /></label>
          <label>DNS 上游（逗号分隔）<input v-model="upstreamDns" /></label>
          <p v-if="netMsg" class="detail">{{ netMsg }}</p>
          <button class="primary" :disabled="netBusy || !wanName || !lanName || wanName === lanName" @click="applyNetwork">应用配置</button>
          <button class="ghost" :disabled="netBusy" @click="rollbackNetwork">回滚到上一份配置</button>
          <p class="detail" v-if="netConfig">当前已保存配置：{{ JSON.stringify(netConfig) }}</p>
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
          <button class="primary" @click="installApp('moyeos-hello')">安装示例应用 MoyeOS Hello</button>
        </section>
      </template>

      <template v-else-if="page === 'system'">
        <h2>系统管理</h2>
        <section class="panel">
          <h3>网络核心（moyeos-netd）</h3>
          <dl class="info" v-if="netd">
            <div><dt>状态</dt><dd>运行中</dd></div>
            <div><dt>版本</dt><dd>{{ netd.version }}</dd></div>
            <div><dt>初始化</dt><dd>{{ netd.setup_done ? '已完成' : '未完成' }}</dd></div>
            <div><dt>配置版本</dt><dd>{{ netd.config_version }}</dd></div>
            <div><dt>运行时间</dt><dd>{{ formatUptime(netd.uptime_seconds) }}</dd></div>
          </dl>
          <p class="error" v-else>netd 不可用：{{ netdError }}</p>
          <p class="detail">系统更新、日志、备份恢复功能开发中。</p>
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
