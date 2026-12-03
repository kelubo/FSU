export type SensorType = 'modbus' | 'rsnet' | 'manual'

export interface SensorView {
  name: string
  location: string
  type: SensorType | 'unknown'
  temperature: number
  humidity: number
  status: string
  time?: string
  has_data: boolean
}

export interface SensorsResponse {
  sensors: SensorView[]
}

export interface RegisterMapConfig {
  temperature: number
  humidity: number
  temperature_compensation: number
  humidity_compensation: number
}

export interface CompensationConfig {
  temperature: number
  humidity: number
}

export interface ModbusSensorConfig {
  address: number
  name: string
  location: string
  interval: number
  register_map: RegisterMapConfig
  compensation: CompensationConfig
}

export interface RSNetSensorConfig {
  device_id: number
  node_id: number
  name: string
  location: string
}

export interface SensorConfigResponse {
  modbus: ModbusSensorConfig[]
  rsnet: RSNetSensorConfig[]
  manual: ManualSensorConfig[]
}

export interface ManualSensorConfig {
  name: string
  location: string
}

export interface SystemConfig {
  modbus_enabled: boolean
  rsnet_enabled: boolean
}

export interface ManualReading {
  name: string
  temperature: number
  humidity: number
  time?: string
}

export interface HistoryPoint {
  time: string
  temperature: number | null
  humidity: number | null
}

export interface HistoryResponse {
  sensor_id: string
  start: string
  end: string
  step: string
  points: HistoryPoint[]
}

export interface AuthStatus {
  enabled: boolean
  user_count: number
  authenticated: boolean
  username?: string
}

export interface LoginResponse {
  username: string
  token: string
  expires_at: string
}

export interface CurrentUser {
  username: string
  expires_at: string
}

export interface ChangePasswordResult {
  status: string
  token: string
  expires_at: string
}

const TOKEN_KEY = 'fsu.token'

export function getToken(): string {
  try {
    return localStorage.getItem(TOKEN_KEY) ?? ''
  } catch {
    return ''
  }
}

export function setToken(token: string | null) {
  try {
    if (token) localStorage.setItem(TOKEN_KEY, token)
    else localStorage.removeItem(TOKEN_KEY)
  } catch {
    // 隐私模式下 localStorage 不可用时忽略，登录状态只保留在内存中。
  }
}

let unauthorizedHandler: (() => void) | null = null

// setUnauthorizedHandler 注册令牌失效时的回调，用于回到登录页。
export function setUnauthorizedHandler(fn: (() => void) | null) {
  unauthorizedHandler = fn
}

interface RequestOptions {
  method?: string
  params?: URLSearchParams
  body?: unknown
}

async function request<T>(url: string, options: RequestOptions = {}): Promise<T> {
  const target = options.params ? `${url}?${options.params.toString()}` : url
  const headers: Record<string, string> = { Accept: 'application/json' }
  const token = getToken()
  if (token) headers.Authorization = `Bearer ${token}`

  const init: RequestInit = {
    method: options.method ?? 'GET',
    headers
  }
  if (options.body !== undefined) {
    headers['Content-Type'] = 'application/json'
    init.body = JSON.stringify(options.body)
  }

  const resp = await fetch(target, init)
  const body = await resp.json().catch(() => ({}))
  if (!resp.ok) {
    const message = (body as { error?: string }).error
    // 登录接口的 401 表示账号密码错误，不应触发退出登录。
    if (resp.status === 401 && !url.startsWith('/api/v1/auth/login')) {
      setToken(null)
      unauthorizedHandler?.()
    }
    throw new Error(message || `请求失败 (${resp.status})`)
  }
  return body as T
}

export const api = {
  sensors: () => request<SensorsResponse>('/api/v1/sensors'),
  history: (params: URLSearchParams) => request<HistoryResponse>('/api/v1/history', { params }),
  sensorConfig: () => request<SensorConfigResponse>('/api/v1/sensor-config'),
  systemConfig: () => request<SystemConfig>('/api/v1/system-config'),
  updateSystemConfig: (payload: Partial<SystemConfig>) =>
    request<SystemConfig>('/api/v1/system-config', { method: 'PUT', body: payload }),
  createSensor: (type: SensorType, sensor: ModbusSensorConfig | RSNetSensorConfig | ManualSensorConfig) =>
    request<{ status: string }>('/api/v1/sensor-config', { method: 'POST', body: { type, sensor } }),
  updateSensor: (
    type: SensorType,
    name: string,
    sensor: ModbusSensorConfig | RSNetSensorConfig | ManualSensorConfig
  ) =>
    request<{ status: string }>('/api/v1/sensor-config', {
      method: 'PUT',
      params: new URLSearchParams({ type, name }),
      body: { type, sensor }
    }),
  deleteSensor: (type: SensorType, name: string) =>
    request<{ status: string }>('/api/v1/sensor-config', {
      method: 'DELETE',
      params: new URLSearchParams({ type, name })
    }),
  recordManualReading: (reading: ManualReading) =>
    request<{ status: string }>('/api/v1/manual-reading', { method: 'POST', body: reading }),

  authStatus: () => request<AuthStatus>('/api/v1/auth/status'),
  login: (username: string, password: string) =>
    request<LoginResponse>('/api/v1/auth/login', { method: 'POST', body: { username, password } }),
  logout: () => request<{ status: string }>('/api/v1/auth/logout', { method: 'POST' }),
  me: () => request<CurrentUser>('/api/v1/auth/me'),
  changePassword: (oldPassword: string, newPassword: string) =>
    request<ChangePasswordResult>('/api/v1/auth/password', {
      method: 'PUT',
      body: { old_password: oldPassword, new_password: newPassword }
    })
}
