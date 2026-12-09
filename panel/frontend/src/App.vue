<script setup lang="ts">
import { onBeforeUnmount, onMounted, ref } from 'vue'

interface Health {
  status: string
  name: string
  version: string
  time: string
}

interface SystemInfo {
  name: string
  version: string
  hostname: string
  os_name: string
  os_version: string
  kernel: string
  arch: string
  uptime_seconds: number
}

interface Usage {
  total_bytes: number
  used_bytes: number
  available_bytes: number
  used_percent: number
}

interface Resources {
  cpu_percent: number
  memory: Usage
  disk: Usage & { mount: string }
}

interface InterfaceInfo {
  name: string
  up: boolean
  mac: string
  ips: string[]
  rx_bytes: number
  tx_bytes: number
}

const connected = ref(false)
const lastError = ref('')
const health = ref<Health | null>(null)
const info = ref<SystemInfo | null>(null)
const resources = ref<Resources | null>(null)
const interfaces = ref<InterfaceInfo[]>([])
let timer: number | undefined

async function fetchJSON<T>(path: string): Promise<T> {
  const res = await fetch(path)
  if (!res.ok) {
    throw new Error(`${path} 返回 ${res.status}`)
  }
  return (await res.json()) as T
}

async function refresh() {
  try {
    const [h, i, r, n] = await Promise.all([
      fetchJSON<Health>('/api/v1/health'),
      fetchJSON<SystemInfo>('/api/v1/system/info'),
      fetchJSON<Resources>('/api/v1/system/resources'),
      fetchJSON<{ interfaces: InterfaceInfo[] }>('/api/v1/network/interfaces'),
    ])
    health.value = h
    info.value = i
    resources.value = r
    interfaces.value = n.interfaces
    connected.value = true
    lastError.value = ''
  } catch (e) {
    connected.value = false
    lastError.value = e instanceof Error ? e.message : String(e)
  }
}

function formatBytes(bytes: number): string {
  if (!Number.isFinite(bytes) || bytes < 0) return '-'
  const units = ['B', 'KB', 'MB', 'GB', 'TB']
  let value = bytes
  let unit = 0
  while (value >= 1024 && unit < units.length - 1) {
    value /= 1024
    unit++
  }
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

function percentText(v: number): string {
  return `${v.toFixed(1)}%`
}

onMounted(() => {
  void refresh()
  timer = window.setInterval(() => void refresh(), 3000)
})

onBeforeUnmount(() => {
  if (timer !== undefined) window.clearInterval(timer)
})
</script>

<template>
  <main class="page">
    <header class="header">
      <div>
        <h1>MoyeOS</h1>
        <p class="subtitle">个人版管理面板 · v{{ health?.version ?? '0.1.0' }} · 只读</p>
      </div>
      <div class="status" :class="{ ok: connected, bad: !connected }">
        <span class="dot" />
        {{ connected ? '后端已连接' : '后端未连接' }}
      </div>
    </header>

    <p v-if="lastError" class="error">连接失败：{{ lastError }}（每 3 秒自动重试）</p>

    <section class="cards">
      <article class="card">
        <h2>CPU 使用率</h2>
        <p class="big">{{ resources ? percentText(resources.cpu_percent) : '-' }}</p>
        <div class="bar">
          <div class="fill" :style="{ width: `${Math.min(100, resources?.cpu_percent ?? 0)}%` }" />
        </div>
      </article>

      <article class="card">
        <h2>内存</h2>
        <p class="big">{{ resources ? percentText(resources.memory.used_percent) : '-' }}</p>
        <div class="bar">
          <div class="fill" :style="{ width: `${Math.min(100, resources?.memory.used_percent ?? 0)}%` }" />
        </div>
        <p class="detail" v-if="resources">
          已用 {{ formatBytes(resources.memory.used_bytes) }} /
          总量 {{ formatBytes(resources.memory.total_bytes) }} ·
          可用 {{ formatBytes(resources.memory.available_bytes) }}
        </p>
      </article>

      <article class="card">
        <h2>磁盘（根分区 /）</h2>
        <p class="big">{{ resources ? percentText(resources.disk.used_percent) : '-' }}</p>
        <div class="bar">
          <div class="fill" :style="{ width: `${Math.min(100, resources?.disk.used_percent ?? 0)}%` }" />
        </div>
        <p class="detail" v-if="resources">
          已用 {{ formatBytes(resources.disk.used_bytes) }} /
          总量 {{ formatBytes(resources.disk.total_bytes) }} ·
          可用 {{ formatBytes(resources.disk.available_bytes) }}
        </p>
      </article>
    </section>

    <section class="panel">
      <h2>系统信息</h2>
      <dl class="info" v-if="info">
        <div><dt>主机名</dt><dd>{{ info.hostname || '-' }}</dd></div>
        <div><dt>操作系统</dt><dd>{{ info.os_name }}{{ info.os_version ? `（${info.os_version}）` : '' }}</dd></div>
        <div><dt>内核</dt><dd>{{ info.kernel || '-' }}</dd></div>
        <div><dt>架构</dt><dd>{{ info.arch }}</dd></div>
        <div><dt>运行时间</dt><dd>{{ formatUptime(info.uptime_seconds) }}</dd></div>
      </dl>
      <p class="detail" v-else>等待后端数据…</p>
    </section>

    <section class="panel">
      <h2>网卡</h2>
      <div class="table-wrap" v-if="interfaces.length">
        <table>
          <thead>
            <tr>
              <th>名称</th>
              <th>状态</th>
              <th>IP 地址</th>
              <th>MAC</th>
              <th>接收</th>
              <th>发送</th>
            </tr>
          </thead>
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
    </section>

    <footer class="footer">
      v0.1 为只读面板且无鉴权，仅限可信局域网使用，禁止暴露到公网。
    </footer>
  </main>
</template>
