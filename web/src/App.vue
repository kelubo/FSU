<script setup lang="ts">
import { computed, onMounted, onUnmounted, reactive, ref, watch } from 'vue'
import * as echarts from 'echarts'
import { ElMessage, ElMessageBox } from 'element-plus'
import {
  api,
  setToken,
  setUnauthorizedHandler,
  type HistoryPoint,
  type ManualSensorConfig,
  type ModbusSensorConfig,
  type RSNetSensorConfig,
  type SensorConfigResponse,
  type SensorType,
  type SensorView,
  type SystemConfig
} from './api'

const booted = ref(false)
const authEnabled = ref(false)
const currentUser = ref('')
const loginLoading = ref(false)
const loginForm = reactive({ username: '', password: '' })

const passwordVisible = ref(false)
const passwordSaving = ref(false)
const passwordForm = reactive({ oldPassword: '', newPassword: '', confirmPassword: '' })

const sensors = ref<SensorView[]>([])
const loading = ref(false)
const historyLoading = ref(false)
const error = ref('')
const selected = ref('')
const rangeHours = ref(1)
const points = ref<HistoryPoint[]>([])
const chartRef = ref<HTMLDivElement>()

const manageVisible = ref(false)
const configLoading = ref(false)
const configs = ref<SensorConfigResponse>({ modbus: [], rsnet: [], manual: [] })
// 自动采集开关：默认关闭，由前端设置后写回配置文件。
const driverSwitches = reactive<SystemConfig>({ modbus_enabled: false, rsnet_enabled: false })
const switchLoading = reactive({ modbus: false, rsnet: false })
const formVisible = ref(false)
const saving = ref(false)
const editing = ref(false)
const originalName = ref('')

const recordVisible = ref(false)
const recordSaving = ref(false)
const recordForm = reactive({
  name: '',
  location: '',
  temperature: 25,
  humidity: 50,
  time: new Date() as Date | null
})

const form = reactive({
  type: 'modbus' as SensorType,
  name: '',
  location: '',
  address: 1,
  interval: 0,
  regTemperature: 0,
  regHumidity: 1,
  regTempComp: 2,
  regHumComp: 3,
  compTemperature: 0,
  compHumidity: 0,
  deviceId: 0,
  nodeId: 1
})

interface ConfigRow {
  type: SensorType
  name: string
  location: string
  detail: string
}

const configRows = computed<ConfigRow[]>(() => [
  ...configs.value.modbus.map((item) => ({
    type: 'modbus' as const,
    name: item.name,
    location: item.location,
    detail: `地址 ${item.address}${item.interval > 0 ? ` · ${item.interval}s` : ''}`
  })),
  ...configs.value.rsnet.map((item) => ({
    type: 'rsnet' as const,
    name: item.name,
    location: item.location,
    detail: `设备 ${item.device_id} · 节点 ${item.node_id}`
  })),
  ...configs.value.manual.map((item) => ({
    type: 'manual' as const,
    name: item.name,
    location: item.location,
    detail: '人工录入'
  }))
])

let chart: echarts.ECharts | null = null
let refreshTimer: number | undefined

const step = computed(() => {
  if (rangeHours.value <= 1) return '60s'
  if (rangeHours.value <= 6) return '5m'
  return '15m'
})

async function loadSensors() {
  loading.value = true
  try {
    const res = await api.sensors()
    sensors.value = res.sensors ?? []
    if (sensors.value.length === 0) {
      selected.value = ''
    } else if (!sensors.value.some((item) => item.name === selected.value)) {
      selected.value = sensors.value[0].name
    }
    error.value = ''
  } catch (e) {
    error.value = (e as Error).message
  } finally {
    loading.value = false
  }
}

async function loadHistory() {
  if (!selected.value) return
  historyLoading.value = true
  try {
    const end = new Date()
    const start = new Date(end.getTime() - rangeHours.value * 3600 * 1000)
    const params = new URLSearchParams({
      sensor_id: selected.value,
      start: start.toISOString(),
      end: end.toISOString(),
      step: step.value
    })
    const res = await api.history(params)
    points.value = res.points ?? []
    renderChart()
    error.value = ''
  } catch (e) {
    error.value = (e as Error).message
  } finally {
    historyLoading.value = false
  }
}

function renderChart() {
  if (!chartRef.value) return
  if (!chart) {
    chart = echarts.init(chartRef.value)
  }
  const labels = points.value.map((p) => formatTime(p.time))
  chart.setOption({
    tooltip: { trigger: 'axis' },
    legend: { data: ['温度', '湿度'], top: 0 },
    grid: { left: 52, right: 52, top: 40, bottom: 32 },
    xAxis: { type: 'category', data: labels, boundaryGap: false },
    yAxis: [
      { type: 'value', name: '温度 ℃', scale: true },
      { type: 'value', name: '湿度 %', scale: true, splitLine: { show: false } }
    ],
    series: [
      {
        name: '温度',
        type: 'line',
        smooth: true,
        showSymbol: false,
        data: points.value.map((p) => p.temperature)
      },
      {
        name: '湿度',
        type: 'line',
        smooth: true,
        showSymbol: false,
        yAxisIndex: 1,
        data: points.value.map((p) => p.humidity)
      }
    ]
  })
}

function formatTime(value?: string) {
  if (!value) return '--'
  const date = new Date(value)
  if (Number.isNaN(date.getTime())) return value
  return date.toLocaleString('zh-CN', { hour12: false })
}

function statusText(status: string) {
  return status === 'ok' ? '正常' : '异常'
}

async function loadSensorConfig() {
  configLoading.value = true
  try {
    configs.value = await api.sensorConfig()
  } catch (e) {
    ElMessage.error((e as Error).message)
  } finally {
    configLoading.value = false
  }
}

async function loadSystemConfig() {
  try {
    Object.assign(driverSwitches, await api.systemConfig())
  } catch (e) {
    ElMessage.error((e as Error).message)
  }
}

async function toggleDriver(kind: 'modbus' | 'rsnet', raw: string | number | boolean) {
  const key = kind === 'modbus' ? 'modbus_enabled' : 'rsnet_enabled'
  const enabled = Boolean(raw)
  const payload: Partial<SystemConfig> =
    kind === 'modbus' ? { modbus_enabled: enabled } : { rsnet_enabled: enabled }
  switchLoading[kind] = true
  try {
    const res = await api.updateSystemConfig(payload)
    Object.assign(driverSwitches, res)
    const label = kind === 'modbus' ? 'Modbus 采集' : 'rsnet 接入'
    ElMessage.success(`${label}已${res[key] ? '开启' : '关闭'}`)
  } catch (e) {
    // 请求失败时回滚开关状态，避免界面与配置不一致。
    driverSwitches[key] = !enabled
    ElMessage.error((e as Error).message)
  } finally {
    switchLoading[kind] = false
  }
}

function openManage() {
  manageVisible.value = true
  loadSensorConfig()
  loadSystemConfig()
}

function nextAddress() {
  const used = new Set(configs.value.modbus.map((item) => item.address))
  for (let i = 1; i <= 247; i += 1) {
    if (!used.has(i)) return i
  }
  return 1
}

function openCreate(type: SensorType) {
  editing.value = false
  originalName.value = ''
  Object.assign(form, {
    type,
    name: '',
    location: '',
    address: nextAddress(),
    interval: 0,
    regTemperature: 0,
    regHumidity: 1,
    regTempComp: 2,
    regHumComp: 3,
    compTemperature: 0,
    compHumidity: 0,
    deviceId: 0,
    nodeId: 1
  })
  formVisible.value = true
}

function openEdit(row: ConfigRow) {
  editing.value = true
  originalName.value = row.name
  form.type = row.type
  form.name = row.name
  form.location = row.location

  if (row.type === 'modbus') {
    const item = configs.value.modbus.find((sensor) => sensor.name === row.name)
    if (!item) return
    Object.assign(form, {
      address: item.address,
      interval: item.interval,
      regTemperature: item.register_map.temperature,
      regHumidity: item.register_map.humidity,
      regTempComp: item.register_map.temperature_compensation,
      regHumComp: item.register_map.humidity_compensation,
      compTemperature: item.compensation.temperature,
      compHumidity: item.compensation.humidity
    })
  } else if (row.type === 'rsnet') {
    const item = configs.value.rsnet.find((sensor) => sensor.name === row.name)
    if (!item) return
    Object.assign(form, { deviceId: item.device_id, nodeId: item.node_id })
  }
  formVisible.value = true
}

function buildSensor(): ModbusSensorConfig | RSNetSensorConfig | ManualSensorConfig {
  const name = form.name.trim()
  const location = form.location.trim()
  if (form.type === 'modbus') {
    return {
      address: form.address,
      name,
      location,
      interval: form.interval,
      register_map: {
        temperature: form.regTemperature,
        humidity: form.regHumidity,
        temperature_compensation: form.regTempComp,
        humidity_compensation: form.regHumComp
      },
      compensation: {
        temperature: form.compTemperature,
        humidity: form.compHumidity
      }
    }
  }
  if (form.type === 'manual') {
    return { name, location }
  }
  return {
    device_id: form.deviceId,
    node_id: form.nodeId,
    name,
    location
  }
}

async function submitSensor() {
  if (!form.name.trim()) {
    ElMessage.warning('请填写传感器名称')
    return
  }
  saving.value = true
  try {
    const sensor = buildSensor()
    if (editing.value) {
      await api.updateSensor(form.type, originalName.value, sensor)
    } else {
      await api.createSensor(form.type, sensor)
    }
    ElMessage.success(form.type === 'manual' ? '已保存' : '已保存，对应驱动将自动重启')
    formVisible.value = false
    await Promise.all([loadSensorConfig(), loadSensors()])
  } catch (e) {
    ElMessage.error((e as Error).message)
  } finally {
    saving.value = false
  }
}

async function removeSensor(row: ConfigRow) {
  const tip = row.type === 'manual' ? '' : '，删除后对应驱动会重启'
  try {
    await ElMessageBox.confirm(
      `确定删除传感器“${row.name}”吗？删除后历史数据不会被删除${tip}。`,
      '删除确认',
      { type: 'warning', confirmButtonText: '删除', cancelButtonText: '取消' }
    )
  } catch {
    return
  }
  try {
    await api.deleteSensor(row.type, row.name)
    ElMessage.success(row.type === 'manual' ? '已删除' : '已删除，对应驱动将自动重启')
    await Promise.all([loadSensorConfig(), loadSensors()])
  } catch (e) {
    ElMessage.error((e as Error).message)
  }
}

function disableFutureDate(date: Date) {
  return date.getTime() > Date.now()
}

function openRecord(row: SensorView) {
  recordForm.name = row.name
  recordForm.location = row.location
  recordForm.temperature = row.has_data ? row.temperature : 25
  recordForm.humidity = row.has_data ? row.humidity : 50
  recordForm.time = new Date()
  recordVisible.value = true
}

async function submitRecord() {
  recordSaving.value = true
  try {
    const recordedAt = recordForm.time ?? new Date()
    await api.recordManualReading({
      name: recordForm.name,
      temperature: recordForm.temperature,
      humidity: recordForm.humidity,
      time: recordedAt.toISOString()
    })
    ElMessage.success('已记录本次读数')
    recordVisible.value = false
    await loadSensors()
  } catch (e) {
    ElMessage.error((e as Error).message)
  } finally {
    recordSaving.value = false
  }
}

function onResize() {
  chart?.resize()
}

let appStarted = false

// enterApp 首次进入主界面时加载数据并启动定时刷新。
async function enterApp() {
  if (appStarted) return
  appStarted = true
  await loadSensors()
  await loadHistory()
  refreshTimer = window.setInterval(loadSensors, 5000)
}

// stopApp 退出登录时停止刷新并清空界面数据。
function stopApp() {
  appStarted = false
  if (refreshTimer) {
    window.clearInterval(refreshTimer)
    refreshTimer = undefined
  }
  sensors.value = []
  points.value = []
  selected.value = ''
  chart?.clear()
}

async function initAuth() {
  try {
    const status = await api.authStatus()
    authEnabled.value = status.enabled
    if (!status.enabled) {
      currentUser.value = ''
      await enterApp()
      return
    }
    if (status.authenticated && status.username) {
      currentUser.value = status.username
      await enterApp()
      return
    }
    // 令牌不存在或已过期，回到登录页。
    setToken(null)
    currentUser.value = ''
  } catch (e) {
    error.value = (e as Error).message
  } finally {
    booted.value = true
  }
}

async function submitLogin() {
  const username = loginForm.username.trim()
  if (!username || !loginForm.password) {
    ElMessage.warning('请输入用户名和密码')
    return
  }
  loginLoading.value = true
  try {
    const res = await api.login(username, loginForm.password)
    setToken(res.token)
    currentUser.value = res.username
    loginForm.password = ''
    error.value = ''
    ElMessage.success(`欢迎，${res.username}`)
    await enterApp()
  } catch (e) {
    ElMessage.error((e as Error).message)
  } finally {
    loginLoading.value = false
  }
}

async function logout() {
  try {
    await api.logout()
  } catch {
    // 令牌可能已失效，仍然清理本地登录状态。
  }
  setToken(null)
  currentUser.value = ''
  stopApp()
  ElMessage.success('已退出登录')
}

function openPassword() {
  passwordForm.oldPassword = ''
  passwordForm.newPassword = ''
  passwordForm.confirmPassword = ''
  passwordVisible.value = true
}

async function submitPassword() {
  if (!passwordForm.oldPassword || !passwordForm.newPassword) {
    ElMessage.warning('请填写原密码和新密码')
    return
  }
  if (passwordForm.newPassword.length < 8) {
    ElMessage.warning('新密码至少 8 位')
    return
  }
  if (passwordForm.newPassword !== passwordForm.confirmPassword) {
    ElMessage.warning('两次输入的新密码不一致')
    return
  }
  passwordSaving.value = true
  try {
    const res = await api.changePassword(passwordForm.oldPassword, passwordForm.newPassword)
    setToken(res.token)
    passwordVisible.value = false
    ElMessage.success('密码已修改，其他设备需重新登录')
  } catch (e) {
    ElMessage.error((e as Error).message)
  } finally {
    passwordSaving.value = false
  }
}

setUnauthorizedHandler(() => {
  currentUser.value = ''
  stopApp()
  ElMessage.warning('登录已过期，请重新登录')
})

onMounted(async () => {
  await initAuth()
  window.addEventListener('resize', onResize)
})

onUnmounted(() => {
  if (refreshTimer) window.clearInterval(refreshTimer)
  window.removeEventListener('resize', onResize)
  chart?.dispose()
})

watch([selected, rangeHours], loadHistory)
</script>

<template>
  <div v-if="!booted" class="boot">加载中…</div>

  <div v-else-if="authEnabled && !currentUser" class="login-page">
    <div class="login-card">
      <div class="login-brand">
        <span class="dot" />
        <h1>动力环境监测系统</h1>
      </div>
      <p class="login-tip">请登录后查看机房温湿度数据</p>
      <el-form label-position="top" @submit.prevent="submitLogin">
        <el-form-item label="用户名">
          <el-input v-model="loginForm.username" placeholder="请输入用户名" autocomplete="username" />
        </el-form-item>
        <el-form-item label="密码">
          <el-input
            v-model="loginForm.password"
            type="password"
            show-password
            placeholder="请输入密码"
            autocomplete="current-password"
          />
        </el-form-item>
        <el-button type="primary" native-type="submit" class="login-button" :loading="loginLoading">
          登录
        </el-button>
      </el-form>
      <p class="login-tip">首次使用默认账号 admin / admin123，登录后请及时修改密码。</p>
    </div>
  </div>

  <div v-else class="page">
    <header class="topbar">
      <div class="brand">
        <span class="dot" />
        <h1>动力环境监测系统</h1>
      </div>
      <div class="topbar-right">
        <span class="hint">实时值每 5 秒刷新</span>
        <template v-if="authEnabled">
          <span class="user">{{ currentUser }}</span>
          <el-button link type="primary" size="small" @click="openPassword">修改密码</el-button>
          <el-button link type="danger" size="small" @click="logout">退出</el-button>
        </template>
      </div>
    </header>

    <el-alert
      v-if="error"
      class="alert"
      :title="error"
      type="error"
      show-icon
      @close="error = ''"
    />

    <main class="grid">
      <section class="panel">
        <div class="panel-head">
          <h2>实时数据</h2>
          <div class="controls">
            <el-button size="small" @click="openManage">管理传感器</el-button>
            <el-button size="small" :loading="loading" @click="loadSensors">刷新</el-button>
          </div>
        </div>
        <el-table :data="sensors" size="small" height="420" empty-text="暂无数据">
          <el-table-column prop="name" label="传感器" min-width="120" show-overflow-tooltip />
          <el-table-column prop="location" label="位置" min-width="90" show-overflow-tooltip />
          <el-table-column label="温度 (℃)" width="96" align="right">
            <template #default="{ row }">
              <span v-if="row.has_data">{{ row.temperature.toFixed(1) }}</span>
              <span v-else class="muted">--</span>
            </template>
          </el-table-column>
          <el-table-column label="湿度 (%)" width="96" align="right">
            <template #default="{ row }">
              <span v-if="row.has_data">{{ row.humidity.toFixed(1) }}</span>
              <span v-else class="muted">--</span>
            </template>
          </el-table-column>
          <el-table-column label="状态" width="80">
            <template #default="{ row }">
              <el-tag v-if="row.has_data" size="small" :type="row.status === 'ok' ? 'success' : 'danger'">
                {{ statusText(row.status) }}
              </el-tag>
              <el-tag v-else size="small" type="info">无数据</el-tag>
            </template>
          </el-table-column>
          <el-table-column label="更新时间" min-width="150">
            <template #default="{ row }">
              <span class="muted">{{ formatTime(row.time) }}</span>
            </template>
          </el-table-column>
          <el-table-column label="操作" width="80" align="right">
            <template #default="{ row }">
              <el-button
                v-if="row.type === 'manual'"
                link
                type="primary"
                size="small"
                @click="openRecord(row)"
              >
                录入
              </el-button>
            </template>
          </el-table-column>
        </el-table>
      </section>

      <section class="panel">
        <div class="panel-head">
          <h2>历史趋势</h2>
          <div class="controls">
            <el-select v-model="selected" size="small" placeholder="选择传感器" style="width: 150px">
              <el-option v-for="item in sensors" :key="item.name" :label="item.name" :value="item.name" />
            </el-select>
            <el-radio-group v-model="rangeHours" size="small">
              <el-radio-button :value="1">1 小时</el-radio-button>
              <el-radio-button :value="6">6 小时</el-radio-button>
              <el-radio-button :value="24">24 小时</el-radio-button>
            </el-radio-group>
            <el-button size="small" :loading="historyLoading" @click="loadHistory">查询</el-button>
          </div>
        </div>
        <div ref="chartRef" v-loading="historyLoading" class="chart" />
      </section>
    </main>

    <el-dialog v-model="manageVisible" title="传感器管理" width="760px">
      <div class="driver-switches">
        <div class="driver-switch">
          <span class="driver-switch-label">Modbus 采集</span>
          <el-switch
            v-model="driverSwitches.modbus_enabled"
            :loading="switchLoading.modbus"
            :disabled="switchLoading.modbus"
            @change="(value) => toggleDriver('modbus', value)"
          />
          <span class="manage-tip">关闭后不再轮询 RS485 传感器</span>
        </div>
        <div class="driver-switch">
          <span class="driver-switch-label">rsnet 接入</span>
          <el-switch
            v-model="driverSwitches.rsnet_enabled"
            :loading="switchLoading.rsnet"
            :disabled="switchLoading.rsnet"
            @change="(value) => toggleDriver('rsnet', value)"
          />
          <span class="manage-tip">关闭后设备无法连接上报</span>
        </div>
      </div>
      <div class="manage-toolbar">
        <el-button type="primary" size="small" @click="openCreate('modbus')">新增 Modbus 传感器</el-button>
        <el-button type="success" size="small" @click="openCreate('rsnet')">新增 rsnet 传感器</el-button>
        <el-button type="warning" size="small" @click="openCreate('manual')">新增人工录入传感器</el-button>
        <span class="manage-tip">保存后写入配置文件；开关即时生效，无需重启服务</span>
      </div>
      <el-table
        v-loading="configLoading"
        :data="configRows"
        size="small"
        max-height="420"
        empty-text="暂无传感器配置"
      >
        <el-table-column label="类型" width="90">
          <template #default="{ row }">
            <el-tag size="small" :type="row.type === 'modbus' ? 'info' : row.type === 'rsnet' ? 'success' : 'warning'">
              {{ row.type === 'manual' ? '人工录入' : row.type }}
            </el-tag>
          </template>
        </el-table-column>
        <el-table-column prop="name" label="名称" min-width="140" show-overflow-tooltip />
        <el-table-column prop="location" label="位置" min-width="110" show-overflow-tooltip />
        <el-table-column prop="detail" label="参数" min-width="150" show-overflow-tooltip />
        <el-table-column label="操作" width="120" align="right">
          <template #default="{ row }">
            <el-button link type="primary" size="small" @click="openEdit(row)">编辑</el-button>
            <el-button link type="danger" size="small" @click="removeSensor(row)">删除</el-button>
          </template>
        </el-table-column>
      </el-table>
      <template #footer>
        <el-button @click="manageVisible = false">关闭</el-button>
      </template>
    </el-dialog>

    <el-dialog
      v-model="formVisible"
      :title="editing ? '编辑传感器' : '新增传感器'"
      width="560px"
      append-to-body
    >
      <el-form label-width="104px" size="small">
        <el-form-item label="类型">
          <el-radio-group v-model="form.type" :disabled="editing">
            <el-radio-button value="modbus">Modbus</el-radio-button>
            <el-radio-button value="rsnet">rsnet</el-radio-button>
            <el-radio-button value="manual">人工录入</el-radio-button>
          </el-radio-group>
        </el-form-item>
        <el-form-item label="名称">
          <el-input v-model="form.name" maxlength="64" placeholder="全局唯一，用作存储主键" />
        </el-form-item>
        <el-form-item label="位置">
          <el-input v-model="form.location" maxlength="64" placeholder="例如：机房A" />
        </el-form-item>

        <template v-if="form.type === 'modbus'">
          <el-form-item label="Modbus 地址">
            <el-input-number v-model="form.address" :min="1" :max="247" />
          </el-form-item>
          <el-form-item label="采集间隔">
            <el-input-number v-model="form.interval" :min="0" :max="3600" />
            <span class="form-tip">秒，0 表示沿用 collector.interval</span>
          </el-form-item>
          <el-form-item label="寄存器地址">
            <div class="field-grid">
              <div class="field">
                <span>温度</span>
                <el-input-number v-model="form.regTemperature" :min="0" :max="65535" />
              </div>
              <div class="field">
                <span>湿度</span>
                <el-input-number v-model="form.regHumidity" :min="0" :max="65535" />
              </div>
              <div class="field">
                <span>温度补偿</span>
                <el-input-number v-model="form.regTempComp" :min="0" :max="65535" />
              </div>
              <div class="field">
                <span>湿度补偿</span>
                <el-input-number v-model="form.regHumComp" :min="0" :max="65535" />
              </div>
            </div>
          </el-form-item>
          <el-form-item label="补偿值">
            <div class="field-grid">
              <div class="field">
                <span>温度</span>
                <el-input-number v-model="form.compTemperature" :precision="2" :step="0.1" :min="-100" :max="100" />
              </div>
              <div class="field">
                <span>湿度</span>
                <el-input-number v-model="form.compHumidity" :precision="2" :step="0.1" :min="-100" :max="100" />
              </div>
            </div>
          </el-form-item>
        </template>

        <template v-else-if="form.type === 'rsnet'">
          <el-form-item label="设备编号">
            <el-input-number v-model="form.deviceId" :min="0" />
          </el-form-item>
          <el-form-item label="节点号">
            <el-input-number v-model="form.nodeId" :min="0" />
          </el-form-item>
        </template>

        <el-alert
          v-else
          type="info"
          :closable="false"
          show-icon
          title="人工录入传感器没有采集周期，保存后在实时数据表中点击“录入”填写读数。"
        />
      </el-form>
      <template #footer>
        <el-button @click="formVisible = false">取消</el-button>
        <el-button type="primary" :loading="saving" @click="submitSensor">保存</el-button>
      </template>
    </el-dialog>

    <el-dialog v-model="recordVisible" title="录入 / 补录温湿度" width="420px" append-to-body>
      <el-form label-width="90px" size="small">
        <el-form-item label="传感器">{{ recordForm.name }}</el-form-item>
        <el-form-item label="位置">{{ recordForm.location || '--' }}</el-form-item>
        <el-form-item label="记录时间">
          <el-date-picker
            v-model="recordForm.time"
            type="datetime"
            placeholder="选择读数时间"
            :disabled-date="disableFutureDate"
            style="width: 100%"
          />
        </el-form-item>
        <el-form-item label="温度 (℃)">
          <el-input-number
            v-model="recordForm.temperature"
            :precision="1"
            :step="0.1"
            :min="-40"
            :max="85"
          />
        </el-form-item>
        <el-form-item label="湿度 (%)">
          <el-input-number
            v-model="recordForm.humidity"
            :precision="1"
            :step="0.1"
            :min="0"
            :max="100"
          />
        </el-form-item>
      </el-form>
      <div class="form-tip" style="padding-left: 90px">默认当前时间；补录时选择当时的读数时间即可追加记录。</div>
      <template #footer>
        <el-button @click="recordVisible = false">取消</el-button>
        <el-button type="primary" :loading="recordSaving" @click="submitRecord">记录</el-button>
      </template>
    </el-dialog>

    <el-dialog v-model="passwordVisible" title="修改密码" width="380px" append-to-body>
      <el-form label-width="90px" size="small" @submit.prevent="submitPassword">
        <el-form-item label="原密码">
          <el-input
            v-model="passwordForm.oldPassword"
            type="password"
            show-password
            autocomplete="current-password"
          />
        </el-form-item>
        <el-form-item label="新密码">
          <el-input
            v-model="passwordForm.newPassword"
            type="password"
            show-password
            placeholder="至少 8 位"
            autocomplete="new-password"
          />
        </el-form-item>
        <el-form-item label="确认密码">
          <el-input
            v-model="passwordForm.confirmPassword"
            type="password"
            show-password
            autocomplete="new-password"
          />
        </el-form-item>
      </el-form>
      <template #footer>
        <el-button @click="passwordVisible = false">取消</el-button>
        <el-button type="primary" :loading="passwordSaving" @click="submitPassword">保存</el-button>
      </template>
    </el-dialog>
  </div>
</template>

<style scoped>
.page {
  min-height: 100vh;
  padding: 20px 28px 32px;
}

.boot {
  display: flex;
  align-items: center;
  justify-content: center;
  min-height: 100vh;
  color: #6b7280;
  font-size: 14px;
}

.login-page {
  display: flex;
  align-items: center;
  justify-content: center;
  min-height: 100vh;
  padding: 24px;
  background: linear-gradient(160deg, #eef2ff 0%, #f8fafc 55%, #ecfdf5 100%);
}

.login-card {
  width: 100%;
  max-width: 360px;
  padding: 32px 32px 24px;
  background: #fff;
  border: 1px solid #e5e7eb;
  border-radius: 12px;
  box-shadow: 0 12px 32px rgba(15, 23, 42, 0.08);
}

.login-brand {
  display: flex;
  align-items: center;
  justify-content: center;
  gap: 10px;
  margin-bottom: 8px;
}

.login-brand h1 {
  margin: 0;
  font-size: 19px;
  font-weight: 600;
}

.login-tip {
  margin: 0 0 18px;
  color: #6b7280;
  font-size: 12px;
  text-align: center;
}

.login-button {
  width: 100%;
  margin-top: 4px;
}

.topbar-right {
  display: flex;
  align-items: center;
  gap: 10px;
}

.user {
  color: #374151;
  font-size: 13px;
  font-weight: 600;
}

.topbar {
  display: flex;
  align-items: center;
  justify-content: space-between;
  margin-bottom: 16px;
}

.brand {
  display: flex;
  align-items: center;
  gap: 10px;
}

.brand h1 {
  margin: 0;
  font-size: 20px;
  font-weight: 600;
  letter-spacing: 0.5px;
}

.dot {
  width: 10px;
  height: 10px;
  border-radius: 50%;
  background: #22c55e;
  box-shadow: 0 0 0 4px rgba(34, 197, 94, 0.15);
}

.hint {
  color: #6b7280;
  font-size: 13px;
}

.alert {
  margin-bottom: 16px;
}

.grid {
  display: grid;
  grid-template-columns: minmax(360px, 5fr) minmax(480px, 7fr);
  gap: 20px;
  align-items: start;
}

.panel {
  background: #fff;
  border: 1px solid #e5e7eb;
  border-radius: 10px;
  padding: 16px 18px 18px;
  box-shadow: 0 1px 2px rgba(15, 23, 42, 0.04);
}

.panel-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  margin-bottom: 12px;
  flex-wrap: wrap;
}

.panel-head h2 {
  margin: 0;
  font-size: 15px;
  font-weight: 600;
}

.controls {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
}

.chart {
  width: 100%;
  height: 420px;
}

.muted {
  color: #9ca3af;
}

.driver-switches {
  display: flex;
  gap: 24px;
  flex-wrap: wrap;
  padding: 10px 12px;
  margin-bottom: 12px;
  border: 1px solid #e5e7eb;
  border-radius: 6px;
  background: #f9fafb;
}

.driver-switch {
  display: flex;
  align-items: center;
  gap: 8px;
}

.driver-switch-label {
  font-size: 13px;
  font-weight: 600;
}

.manage-toolbar {
  display: flex;
  align-items: center;
  gap: 8px;
  margin-bottom: 12px;
  flex-wrap: wrap;
}

.manage-tip {
  color: #6b7280;
  font-size: 12px;
}

.form-tip {
  margin-left: 8px;
  color: #9ca3af;
  font-size: 12px;
}

.field-grid {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 8px 16px;
  width: 100%;
}

.field {
  display: flex;
  align-items: center;
  gap: 8px;
}

.field span {
  color: #6b7280;
  font-size: 12px;
  white-space: nowrap;
}

.field .el-input-number {
  width: 120px;
}

@media (max-width: 1080px) {
  .grid {
    grid-template-columns: 1fr;
  }
}
</style>
