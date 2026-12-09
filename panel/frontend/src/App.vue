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
  { id: 'wanlan', label: 'WAN/LAN', planned: '接口角色分配、DHCP/静态/PPPoE 上行、网关与 DNS 配置（经 netd 下发，Phase 3）。' },
  { id: 'dhcp', label: 'DHCP', planned: '地址池、租约与静态绑定（dnsmasq，Phase 3）。' },
  { id: 'dns', label: 'DNS', planned: 'DNS 转发上游管理（dnsmasq，Phase 3）。' },
  { id: 'firewall', label: '防火墙', planned: '区域策略与规则管理（nftables，Phase 3/4）。' },
  { id: 'nat', label: 'NAT', planned: '源地址转换与 masquerade（nftables，Phase 3）。' },
  { id: 'portforward', label: '端口转发', planned: 'DNAT 端口映射（nftables，Phase 4）。' },
  { id: 'routing', label: '路由管理', planned: '静态路由与策略路由（Phase 4）。' },
  { id: 'vlan', label: 'VLAN', planned: '802.1Q VLAN 接口（systemd-networkd，Phase 4）。' },
  { id: 'bridge', label: '网桥', planned: '网桥与成员口管理（systemd-networkd，Phase 4）。' },
  { id: 'devices', label: '在线设备', planned: '在线设备、DHCP 租约与设备流量（Phase 4）。' },
  { id: 'traffic', label: '流量监控', planned: '接口与设备维度的实时/历史流量（Phase 4）。' },
  { id: 'diagnostics', label: '网络诊断', planned: '连通性、DNS 解析与路由追踪工具（Phase 4）。' },
  { id: 'apps', label: '应用管理', planned: '模块化独立桌面应用的安装、升级与卸载（Phase 2/5）。' },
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
          @click="page = p.id">{{ p.label }}</button>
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
          <p class="detail">接口角色（WAN/LAN/本机连接）将在 WAN/LAN 页面配置，Phase 1 尚未开放写操作。</p>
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
          <p class="detail">此页面尚未实现，不显示任何数据。Phase 1 先完成安全基础、Center 框架与 netd 契约，网络写操作将在后续阶段经 netd 开放。</p>
        </section>
      </template>

      <footer class="footer">MoyeOS Center Phase 1 · 本地管理（127.0.0.1:8090）· 网络写操作尚未开放</footer>
    </main>
  </div>
</template>
