# FSU 机房动力环境监测系统设计与使用手册

> 标记约定：**【已实现】** 表示当前代码已具备；**【规划中】** 表示设计目标或后续扩展，不代表当前版本已支持；**【示例】** 表示需按现场实际情况替换的参数、型号或指标。

---

## 1. 项目概述

### 1.1 项目背景

数据中心和通信机房的动力、环境设备需要持续监测。传统人工巡检无法及时发现温湿度越限、断电、空调故障等问题，需要一套自动化的动力环境监测系统（FSU）完成数据采集、长期存储、告警和远程查看。

### 1.2 系统定位

FSU（Field Supervision Unit，现场监控单元）是直接面向机房设备与传感器的监控层，负责采样、数据处理和数据中继，向上级监控中心上报。

> 术语纠正：部分资料把 FSU 写成 “Facility Surveillance Unit”，并不准确。通信行业标准中 FSU 通常指 **Field Supervision Unit（现场监控单元）**。

### 1.3 系统目标

| 目标 | 状态 | 说明 |
| --- | --- | --- |
| 温湿度实时采集 | 【已实现】 | RS485 Modbus 轮询 + WiFi 温湿度计主动上报 |
| 无联网温湿度计 | 【已实现】 | 人工登记点位并录入读数，无采集周期 |
| 长期历史存储 | 【已实现】 | 边缘 outbox + 中心 InfluxDB 3.x，保留期不少于 1 年 |
| 历史曲线查询 | 【已实现】 | 后端聚合查询 + Web 页面展示 |
| 用户登录验证 | 【已实现】 | 配置文件内置账号 + PBKDF2 密码哈希 + Bearer Token 会话 |
| 阈值告警 | 【规划中】 | 当前仅记录状态，未实现告警规则与通知 |
| 电力/安防/消防/网络监测 | 【规划中】 | 当前仅覆盖温湿度 |
| 故障预测、节能分析 | 【规划中】 | 需积累历史数据后另行设计，当前不具备 AI 能力 |
| 移动 APP | 【规划中】 | 当前仅提供 Web 界面 |
| **与 CMDB 共享资产数据** | 【规划中】 | 方案已定：共用 MySQL 实例、按 schema 划分（`cmdb` / `fsu` / `shared`）；FSU **定期同步**共享资产到本地快照，**断电时只读本地、不依赖 CMDB**。详见 **7.8 节** |

### 1.4 监测范围

- **已实现**：机房温度、相对湿度。
- **规划中**：市电、UPS、电池组、配电柜（PDU）、门禁、视频、烟雾、水浸、网络设备状态等。

### 1.5 仓库包含两个子系统

本仓库除 FSU 监控主系统外，还包含一个**独立的 UPS 编排子系统**：

| 子系统 | 目录 | 做什么 | 技术栈 |
|---|---|---|---|
| **FSU 监控主系统** | `cmd/` `internal/` `web/` `configs/` `deploy/` | 采集温湿度、长期存储、Web 展示 | Go 1.21 + Vue 3 |
| **UPS 编排子系统** | [`ups-orchestrator/`](ups-orchestrator/INDEX.md) | UPS 断电后有序关机、来电顺序恢复、状态面板 | Bash + Python(Flask) |

两者**共用 UPS 的 NMC 管理卡（SNMP），但互不调用**——断电时 FSU 可能不可用，而 UPS 编排必须能独立工作。详见 [ups-orchestrator/INDEX.md](ups-orchestrator/INDEX.md)。

#### 两个系统的结合方式（两个接口，不做代码融合）

| 接口 | 方向 | 内容 | 时机 |
|---|---|---|---|
| **① 资产快照** | FSU → 编排 | 节点清单、角色、机柜、MON 标记、iDRAC 地址、关机顺序（JSON 交付，编排用 `ups-inventory import` 导入本地 SQLite） | **每日导出**，编排只读本地副本 |
| **② 事件回传** | 编排 → FSU | 断电、越过提交点、关机完成、某步失败 | 事发即时，走编排的「通用 Webhook」通道 |

**接口一解决"编排从哪知道要关哪些机器"**——不必手写主机名，从 FSU 的资产数据导出即可。

**接口二解决"事后在哪查"**——编排把事件写进 FSU 的告警中心，可分级、派工单、留历史。但**编排同时也直接推送手机**，不能只依赖 FSU（断电时 FSU 已关）。

快照格式见 `ups-orchestrator/primary/inventory.example.json`，导入与校验工具 `ups-orchestrator/primary/ups-inventory.py`。编排侧存储用 SQLite（单文件、断电可读），只服务自己，不与 FSU 共享。

> ⚠️ **FSU 不承担关机职责**。它跑在 PVE 虚拟机上，断电时会被优先关闭——让它去关机等于让即将失去行动能力的人去执行任务。

> UPS 编排子系统的完整文档在其目录内的 `README.md`，本文档（`README.md`）只描述 FSU 主系统。

---

## 2. 总体架构

### 2.1 分层架构

```
+--------------------------------------------------+
| 应用层   Web 前端（Vue 3 + Element Plus + ECharts）|
|          Nginx 静态托管 + /api 反向代理            |
+--------------------------------------------------+
| 服务层   fsu-core：调度、存储、上报、HTTP API      |
|          fsu-driver-*：厂商协议驱动进程            |
+--------------------------------------------------+
| 传输层   TCP/IP、Unix 域套接字、HTTP               |
+--------------------------------------------------+
| 采集层   RS485 Modbus 传感器、WiFi 温湿度计        |
+--------------------------------------------------+
```

### 2.2 模块化部署形态【已实现】

系统采用模块化部署：`fsu-core` 负责配置加载、存储、上报和 HTTP API，不含厂商协议代码；各厂商协议由独立驱动进程实现，新增厂商只需新增 `fsu-driver-*`，无需改动核心。

| 可执行文件 | 职责 |
| --- | --- |
| `fsu-core` | 调度、存储、上报、HTTP API |
| `fsu-driver-rsnet` | 仁硕 WiFi 温湿度计 TCP 接入 |
| `fsu-driver-modbus` | RS485 Modbus 温湿度串口轮询 |

各驱动以独立进程运行，通过 Unix 域套接字、以 JSON Lines 协议向 `fsu-core` 上报采样：

```
fsu-core（调度 + 存储 + 上报 + API）
   │  Unix 域套接字 / JSON Lines
   ├── fsu-driver-rsnet   （仁硕 WiFi 温湿度计，TCP 主动上报）
   └── fsu-driver-modbus  （RS485 Modbus 温湿度，串口轮询）
```

> Unix 域套接字仅在 Linux 下可用。系统需在 Linux（含 ARM 网关）运行，可在 Windows 交叉编译。

运行时只需启动 `fsu-core`，由它按 `plugins.drivers[].command` 拉起各驱动，并自动追加 `-config`、`-core-socket`、`-source` 参数。驱动二进制需位于对应路径，`enabled: false` 的驱动不会被启动。仓库默认配置中 Modbus 与 rsnet 驱动均关闭，请在 Web 页面“传感器管理”中按需开启；开关会同时更新 `collector.enabled`、`rsnet.enabled` 和 `plugins.drivers[].enabled`，并即时启动或停止驱动。

### 2.3 边缘 + 中心长期存储架构【已实现】

```
传感器 ──> fsu-driver-* ──> fsu-core ──> 本地 SQLite outbox（仅未发送队列）
                                              │ 批量 HTTP 写入
                                              ▼
                                    中心 InfluxDB 3.x（保留 1 年以上）
                                              ▲
                                              │ SQL 查询（后端代理）
                                     Go HTTP API ──> Nginx ──> 浏览器
```

设计要点：

- 边缘只保留**未发送队列**，不在本地长期保存历史数据，降低网关磁盘和运维压力。
- 中心不可达时数据在 outbox 中排队；恢复后按批次补发。
- 浏览器只访问后端 API，不直接接触 InfluxDB 地址和 Token。
- 本地另维护最新值缓存，供实时页面快速读取。

### 2.4 网络架构

- **管理层网络**：Web 前端、后端 API、运维终端。
- **传输层网络**：边缘网关到中心 InfluxDB 的 HTTP 连接。
- **设备层网络**：RS485 总线、WiFi 温湿度计所在的局域网。
- **冗余**：关键网络设备和链路可采用冗余设计【规划中】。

### 2.5 数据流

1. RS485 驱动按传感器独立间隔轮询寄存器，解析温度、湿度。
2. WiFi 温湿度计作为 TCP 客户端连接 `fsu-driver-rsnet` 的监听端口并主动上报。
3. 采样统一转换为 `env_sample` 记录，先写入本地 outbox。
4. 后台任务批量写入中心 InfluxDB 3.x。
5. Web 前端通过 `/api/v1/sensors` 获取实时值，通过 `/api/v1/history` 获取聚合历史曲线。

---

## 3. 技术选型

### 3.1 当前技术栈【已实现】

| 层次 | 选型 | 说明 |
| --- | --- | --- |
| 开发语言 | Go 1.21+ | 核心与驱动分进程部署，交叉编译方便 |
| HTTP 服务 | Go 标准库 `net/http` | 未引入 Gin/Echo |
| 串口 | `github.com/tarm/serial` | RS485 半双工串口读写 |
| 本地队列 | SQLite（`modernc.org/sqlite`） | 纯 Go 实现，无需 cgo/gcc |
| 中心时序库 | InfluxDB 3.x | 使用 SQL / InfluxQL，不使用 Flux |
| 配置 | YAML（`gopkg.in/yaml.v3`） | `configs/sensors.yaml` |
| 前端 | Vue 3 + TypeScript + Vite | 前后端分离 |
| UI / 图表 | Element Plus + ECharts | 表格与双 Y 轴折线图 |
| Web 服务器 | Nginx | 静态托管 + `/api` 反向代理 |

### 3.2 规划或可选技术【规划中】

| 技术 | 原方案用途 | 当前建议 |
| --- | --- | --- |
| PostgreSQL | 配置、设备、告警等关系数据 | 10–100 点位规模下 YAML + SQLite 已足够；需要多用户、多站点管理时再引入 |
| Redis | 缓存 | 当前用进程内最新值缓存即可，暂不需要 |
| NATS / MQTT | 消息队列、低带宽上报 | 多站点、弱网场景再评估 |
| Gin / Echo | Web 框架 | 当前接口少，标准库足够 |
| GORM | ORM | 当前无复杂关系模型，未使用 |
| Flutter | 移动 APP | 当前以 Web 为主，移动端后续评估 |
| Leaflet | 机房平面图 | 需要可视化定位时再引入 |
| AI 故障预测、节能分析 | 智能分析 | 需先积累至少数月历史数据并建立标注体系 |

> 选型原则：当前规模下优先减少组件数量。PostgreSQL、Redis、消息队列会显著增加部署和运维成本，不建议在 100 点位以内提前引入。

### 3.3 通信协议

| 场景 | 协议 | 状态 |
| --- | --- | --- |
| RS485 温湿度传感器 | Modbus RTU（功能码 03/04） | 【已实现】 |
| WiFi 温湿度计 | 厂商 TCP 协议（JSON Lines 风格帧） | 【已实现】 |
| 驱动到 fsu-core | Unix 域套接字 + JSON Lines | 【已实现】 |
| 边缘到中心 | HTTP + InfluxDB Line Protocol | 【已实现】 |
| 浏览器到后端 | HTTP / JSON | 【已实现】 |
| SNMP、BACnet、Modbus TCP | 设备与楼宇系统接入 | 【规划中】 |
| MQTT | 弱网、低带宽上报 | 【规划中】 |

---

## 4. 硬件与现场设计（RS485）

### 4.1 传感器选型

RS485 Modbus 温湿度传感器选型要点：

| 项目 | 建议 |
| --- | --- |
| 通信接口 | RS485，Modbus RTU，默认 9600bps、8N1 |
| 温度范围/精度 | -40~85℃，±0.5℃ 或更好 |
| 湿度范围/精度 | 0~100%RH，±3%RH 或更好 |
| 供电 | 12–24V DC，优先宽压输入 |
| 协议资料 | 必须提供寄存器表，明确数据类型、缩放和功能码 |
| 防护 | 机房内一般无需防爆；潮湿、粉尘环境需评估 IP 等级 |

常见 I2C 传感器对比如下。它们**不是 RS485 设备**，接入本方案需要额外的 I2C 转 RS485/Modbus 转换模块：

| 型号 | 品牌 | 接口 | 温度精度 | 湿度精度 | 是否可直接接入 |
| --- | --- | --- | --- | --- | --- |
| DHT20 | 奥松 | I2C | ±0.3℃ | ±2%RH | 否，需转换模块 |
| AM2320 | 奥松 | I2C | ±0.5℃ | ±2%RH | 否，需转换模块 |
| SHT30 | Sensirion | I2C | ±0.2℃ | ±1.5%RH | 否，需转换模块 |
| RS485 温湿度传感器 | 各厂商 | Modbus RTU | ±0.5℃（【示例】） | ±3%RH（【示例】） | 是 |

### 4.2 RS485 适配器

| 类型 | 接口 | 速率 | 适用系统 | 说明 |
| --- | --- | --- | --- | --- |
| USB-RS485 | USB 转 RS485 | 1200–115200bps | Windows/Linux | 调试和临时接入方便 |
| PCIe-RS485 | PCIe 扩展卡 | 1200–115200bps | Linux/Windows | 多总线、长期运行稳定 |
| 嵌入式 RS485 扩展板 | GPIO/UART | 1200–115200bps | ARM 网关/树莓派 | 适合边缘部署 |

机房现场建议优先选用**隔离型** RS485 收发器，并加装信号浪涌保护器，避免地电位差和感应雷击损坏网关。

### 4.3 线缆、终端电阻与接地

- **线缆**：推荐 120Ω 特性阻抗的屏蔽双绞线（如 RVSP 2×0.5mm²）。CAT5e/CAT6 标称阻抗约 100Ω，短距离可用，但不是 RS485 的标准选择；若使用网线，终端电阻应与线缆阻抗匹配。
- **拓扑**：必须采用手拉手菊花链，禁止星形或树形分支。
- **终端电阻**：在总线物理两端各接一个与线缆特性阻抗匹配的电阻（120Ω 线缆用 120Ω）。中间节点不接终端电阻。
- **偏置电阻**：空闲电平不确定时，可在主机端增加 fail-safe 偏置电阻，保证空闲时 A/B 差分电压稳定。
- **接地**：屏蔽层单点接地，避免形成地环路；长距离或跨机房时使用隔离收发器。
- **布线**：远离强电电缆，避免并行敷设；必须交叉时尽量垂直交叉。

### 4.4 总线容量与轮询能力

RS485 电气标准以 **32 个单位负载**为基准。采用 1/8 负载收发器时可扩展到更多节点，但 Modbus 从站地址范围为 1–247，因此单总线实际上限还受地址空间限制。

9600bps、8N1 下，一次读取 2 个寄存器的典型帧长：

- 请求：8 字节；响应：9 字节，共 17 字节。
- 每字节 10 bit，传输时间约 17 × 10 / 9600 ≈ 17.7ms。
- 加上帧间静默和半双工切换，单次事务约 25ms，理论约 40 次/秒。
- 传感器内部采样和处理通常需要 20–100ms，因此**实际稳定能力约 10–20 点/秒**。

结论：

- 单条 9600bps 总线不建议让 100 个点位全部按 1 秒采集。
- 关键点 1 秒、一般温湿度点 10 秒是合理配置。
- 若关键点数量较多，应增加串口/总线数量，或使用多串口网关分区采集。

### 4.5 供电与安装

- 传感器使用独立 12–24V DC 电源，避免与空调、水泵等大功率设备共用电源。
- 电源线与信号线分开走线。
- 传感器安装在能代表机房环境的位置，避开空调出风口、热源和阳光直射。
- 保留足够的地址设置和接线空间，便于后期扩容。

---

## 5. Modbus RTU 采集实现【已实现】

RS485 采集由独立进程 `fsu-driver-modbus` 完成：它直接访问串口、轮询传感器，并通过插件套接字把采样上报给 `fsu-core`。`fsu-core` 本身不访问串口。

### 5.1 协议要点

- 帧格式：从站地址 + 功能码 + 数据 + CRC16。
- 常用功能码：03（读保持寄存器）、04（读输入寄存器）。
- 默认参数：9600bps、8 数据位、无校验、1 停止位（8N1），以传感器手册为准。
- 帧间静默：Modbus RTU 要求帧间至少 3.5 个字符时间；波特率高于 19200bps 时按规范使用固定 1.75ms。
- CRC 为 CRC-16/MODBUS，低字节在前。

### 5.2 寄存器映射

以下为常见温湿度传感器的**示例**寄存器表，不同厂商差异很大，必须按实际手册核对：

| 寄存器 | 功能 | 类型 | 缩放 | 说明 |
| --- | --- | --- | --- | --- |
| 0x0000 | 温度 | 16 位有符号 | 0.1℃ | -400~850 表示 -40.0~85.0℃ |
| 0x0001 | 湿度 | 16 位无符号 | 0.1%RH | 0~1000 表示 0~100.0%RH |
| 0x0002 | 温度补偿 | 16 位有符号 | 0.1℃ | 是否支持因型号而异 |
| 0x0003 | 湿度补偿 | 16 位无符号 | 0.1%RH | 是否支持因型号而异 |
| 0x0004 | 设备地址 | 16 位 | 无 | 写入后通常需重启生效 |
| 0x0005 | 波特率 | 16 位 | 枚举 | 2400/4800/9600/19200 等 |

核对清单：

1. 温度是否为有符号数。
2. 缩放系数是 0.1 还是 0.01。
3. 32 位数据的高低位顺序。
4. 使用 03 还是 04 功能码。
5. 寄存器地址是协议地址还是文档中的 4xxxx 表示法。

### 5.3 采集调度

- 每个传感器可配置独立 `interval`，未配置时继承 `collector.interval`。
- 采集器按固定短周期检查到期传感器，并**串行**执行总线事务，避免半双工冲突。
- 关键点可配置 1 秒，一般温湿度点建议 10 秒。
- 同一总线上的传感器地址必须唯一。

### 5.4 超时与重试

配置项为 `collector.timeout`（秒）和 `collector.retry_count`。

需要注意：若 `timeout=2`、`retry_count=3`，单个故障传感器最坏会占用约 6 秒，期间其他到期点位无法采集，1 秒级调度会被破坏。建议：

- 1 秒级关键点：超时 300–500ms，重试 1–2 次。
- 非关键点：可适当放宽超时。
- 连续失败的传感器应临时降频或隔离，避免拖垮整条总线。

### 5.5 数据换算

```
温度 = 原始值 × 0.1 + 温度补偿
湿度 = 原始值 × 0.1 + 湿度补偿
```

换算后按配置精度写入，并保留原始值用于排查。状态字段记录本次读取是否成功。

---

## 6. 温湿度计接入（rsnet / 人工录入）【已实现】

### 6.1 WiFi 温湿度计（rsnet）

仁硕电子（建大仁科）WiFi 温湿度计作为 TCP 客户端主动连接 `fsu-driver-rsnet` 的监听端口：

- 服务监听地址由 `rsnet.listen` 配置，默认 `:2404`。
- 设备登录帧携带 `device_id`，实时帧携带节点号 `node_id`。
- 配置中通过 `device_id + node_id` 映射传感器名称和位置。
- 设备需与服务器网络可达，并在设备侧配置服务器 IP 和端口。

```yaml
rsnet:
  enabled: true
  listen: ":2404"
  sensors:
    - device_id: 12345678
      node_id: 1
      name: "WIFI温湿度计1"
      location: "机房A"
```

### 6.2 人工录入温湿度计（manual）

对于没有联网功能、无法自动采集的温湿度计，可在 `manual_sensors` 中登记名称和位置，由人工通过前端或 API 录入读数：

```yaml
manual_sensors:
  - name: "人工温湿度计1"
    location: "机房A"
```

- 这类传感器不参与自动采集，没有采集周期，也不会拉起任何驱动进程。
- 默认记录时间为录入时刻；也可指定历史时刻补录（例如昨天漏记、今天补上，或按蓝牙温度计的历史记录批量追加）。
- 记录时间不能晚于当前时间，仅允许 1 分钟时钟误差；建议录入前先校准操作终端的时间。
- 补录只追加记录，不覆盖已有数据；实时表始终展示时间戳最新的读数。
- 同一传感器、同一时刻重复提交会产生重复数据点，接口不做去重；按蓝牙历史批量补录时，应避免重复导入同一时段。
- 补录数据按原始采样时间写入中心时序库，历史曲线会落在对应时间点，与数据实际入队和转发顺序无关。
- 写入与自动采集相同的存储链路。
- 前端在实时数据表中为人工录入传感器提供“录入”按钮；也可调用 `POST /api/v1/manual-reading`。
- 名称与 Modbus、rsnet 传感器全局唯一，且不能包含 `@`。

---

## 7. 数据存储

### 7.1 存储类型对比

| 类型 | 用途 | 特点 |
| --- | --- | --- |
| `memory` | 调试 | 重启即丢失 |
| `sqlite` | 短期本机留存 | 单文件持久化，不适合长期高频写入 |
| `edge_outbox` | 生产推荐 | 本地只存未发送队列，历史写入中心 InfluxDB 3.x |

### 7.2 边缘 outbox 设计【已实现】

- SQLite 表保存待发送采样，按自增 ID 顺序批量转发。
- WAL 模式，兼顾写入与读取。
- 后台按 `flush_interval` 周期转发，单批最多 `batch_size` 行。
- 中心不可达时指数退避重试，不阻塞采集。
- 队列受 `max_bytes` 和 `max_age_days` 双重限制，超限从最旧数据开始丢弃。
- `max_age_days` 按**入队时间**计算，因此补录的历史读数不会被误判为积压而提前丢弃。
- 另维护最新值缓存，供实时接口读取。

### 7.3 中心 InfluxDB 3.x【已实现】

- 使用 database（不是 bucket）。
- 保留期在**建库时确定，建库后不可修改**。
- 只支持 SQL / InfluxQL，**不支持 Flux**。
- 写入接口：`POST /api/v3/write_lp`。
- 查询接口：`GET /api/v3/query_sql?db=<db>&format=json&q=<sql>`。

建库示例（保留 1 年 + 1 个月缓冲）：

```bash
influxdb3 create database --retention-period 1y1mo fsu
```

### 7.4 Line Protocol 数据模型

- measurement：`env_sample`
- tags：`sensor_id`、`location`、`source`
- fields：`temperature`、`humidity`、`temperature_raw`、`humidity_raw`、`status`
- 时间戳：Unix 毫秒

示例：

```
env_sample,sensor_id=传感器1,location=机房A,source=modbus temperature=25.3,humidity=60.5,temperature_raw=253,humidity_raw=605,status="ok" 1792388062000
```

注意：

- tag 值不能为空；空值应直接省略该 tag。
- 同一 measurement 下同名字段的类型必须一致，`status` 始终为字符串。
- `sensor_id` 建议使用稳定的 ASCII 标识；若必须使用中文，需确保写入端和查询端编码一致。
- 时间戳取采样时刻而非入队时刻，因此人工补录的历史读数会按原时间写入，不会被记到补录当天。

### 7.5 容量与保留期估算

按 100 个点位、关键点 1 秒、温湿度点 10 秒估算：

| 项目 | 数值 |
| --- | --- |
| 1Hz 点位 | 20 个，约 172.8 万点/天 |
| 0.1Hz 点位 | 80 个，约 69.1 万点/天 |
| 合计 | 约 241.9 万点/天 |
| 一年 | 约 8.83 亿点/年 |
| 压缩后存储 | 约 3–5 GB/年（估算，需现场验证） |

边缘 outbox 容量提示：

- 默认 `max_bytes = 2 GiB`，在 100 点位满负荷下大约只能保存 4–6 天（取决于单行 JSON 大小）。
- 若要求中心故障时稳定缓存 7 天，建议将 `max_bytes` 提高到 3–4 GiB，并确认网关磁盘余量。
- `max_age_days` 只是上限，实际保留时间由 `max_bytes` 和写入速率共同决定。

### 7.6 查询示例

按小时聚合最近一天的平均温度：

```sql
SELECT date_bin(INTERVAL '1 hour', time) AS t,
       sensor_id,
       avg(temperature) AS avg_temperature
FROM env_sample
WHERE time >= now() - INTERVAL '1 day'
GROUP BY t, sensor_id
ORDER BY t;
```

按 60 秒聚合指定传感器：

```sql
SELECT date_bin(INTERVAL '60 seconds', time) AS time,
       avg(temperature) AS temperature,
       avg(humidity) AS humidity
FROM env_sample
WHERE sensor_id = '传感器1'
  AND time >= '2026-10-18T00:00:00Z'
  AND time < '2026-10-19T00:00:00Z'
GROUP BY 1
ORDER BY 1;
```

### 7.7 备份

- 中心 InfluxDB 数据目录应纳入定期备份，备份频率按数据重要程度确定。
- 边缘 outbox 只是未发送队列，不需要单独备份，但要保证磁盘空间充足。
- 备份方案需与所用 InfluxDB 3.x 版本（Core / Enterprise / Cloud）匹配，升级前应验证恢复流程。

### 7.8 与 CMDB 共享资产数据【设计约定 · 未实现】

> **状态：已决策方案，尚未实施。** 记录于此以便后续演进时对齐，不代表当前代码已支持。
>
> **背景说明**：FSU 当前仍处于不完善的原型阶段，架构、技术选型后续都可能调整。本节记录的是**方向性约定**，实施时允许按当时情况修正细节。

#### 为什么需要

公司内部另有一套 **CMDB 系统**（固定资产与项目管理），其中已包含机房物理资产数据。两者存在重叠：

| CMDB 表 | 内容 | FSU 是否需要 |
|---|---|---|
| `machine_room_management` | 机房（编号/名称/位置） | ✅ 需要（传感器归属机房） |
| `cabinet_management` | 机柜（编号/高度/所属机房） | ✅ 需要（点位归属机柜） |
| `server_management` | 服务器（主机名/OS/类型） | ✅ 需要 |
| `devices` | 设备台账（型号/序列号/MAC/IP/保修） | ✅ 需要 |
| `building` / `network_management` / `vlan_management` | 楼栋/网络/VLAN | ⚠️ 将来可能 |

FSU 用不上的：员工、项目、专利、版权、论文、权限菜单、邮件日志 —— 这些必须严格隔离。

#### 现状差异（实施前必读）

两套系统**目前不是同一个数据库**，共享不能靠改配置实现：

| | CMDB | FSU（当前） |
|---|---|---|
| 数据库 | **MySQL 8**（库名 `cmdb`，35 张表） | **SQLite**（边缘 outbox）+ **InfluxDB 3.x**（时序） |
| 语言 | Java / Spring Boot | Go |
| 用途 | 资产台账、项目、权限 | 温湿度采集与时序存储 |

**FSU 目前没有正式的关系型数据库**，只有 outbox 队列与时序库。这是实施前要解决的前提。

#### 决策：方案 A —— 共享 MySQL 实例，按 schema 划分归属

```
MySQL 实例（一个）
├── cmdb      ← CMDB 自有 35 张表，一律不动
├── fsu       ← FSU 自己的关系表（传感器登记、点位映射等，少量）
└── shared    ← 共享资产表：机房 / 机柜 / 服务器 / 设备
```

**三条硬规则：**

**① 按"字段级归属"划分写权，而非按系统整体划分。**

FSU 本身是**两个部分**，对资产数据的权限诉求完全不同：

| 部分 | 职责 | 对 `shared` 的权限 |
|---|---|---|
| **FSU 监控端** | 采集、展示、点位管理 | **需要写**——监控场景下（如现场调机柜、加传感器点位），在 FSU 界面里直接改更顺手 |
| **UPS 编排端** | 断电时关机 | **只读**，且必须能离线工作（见下节） |
| **CMDB** | 固定资产、项目、人员管理 | **需要写**——资产台账的权威源 |

因此规则是：**共享表按字段划分"谁负责写"，而不是整个表归某一方独占**。

| 字段类别 | 写权归属 | 举例 |
|---|---|---|
| 资产管理字段 | **CMDB** | 设备型号、序列号、MAC、保修期、采购信息、负责人、部门 |
| 机房布局 / 监控字段 | **FSU 监控端** | 机柜内位置、传感器点位绑定、采集参数、监测点标签 |
| 只读消费 | **UPS 编排端** | 只读全部字段，用于生成关机计划 |

**共同规则**：任一方**只写自己负责的字段**，不覆盖对方字段。这样既允许两边都改，又不会互相冲掉——例如 FSU 改了点位，不会把 CMDB 维护的保修期写空。

> ⚠️ **实现上必须在接口层做"部分更新"（PATCH 语义），不能整行 `UPDATE`。** 若用 ORM 整对象更新，A 系统保存时会把 B 系统刚改的字段覆盖回旧值。这是实施方案里最容易踩的坑。

**② 按需建表，不是"建了不用"。**"单独运行要精简"通过**只创建本次所需的 schema** 实现：

| 部署形态 | 实际创建 | 结果 |
|---|---|---|
| 只跑 CMDB | `cmdb` + `shared` | FSU 的表物理上不存在 |
| 只跑 FSU | `fsu` + `shared`（空表） | CMDB 的业务表物理上不存在 |
| 两者都跑 | 三个都有 | 数据实时共享 |

**精简是"物理上不存在"，不是"存在但过滤掉"。**

**③ 时序数据不进 MySQL。** 温湿度持续高频采样，写 MySQL 是把关系库当时序库用，性能与成本都不对。**时序继续留在 InfluxDB**，MySQL 中只存"有哪些传感器、装在哪"，通过 `sensor_id` / `room_id` 与资产表关联。

#### 为什么不选其他方案

| 方案 | 问题 |
|---|---|
| **B. 同库共享表 + `owner_system` 归属列** | 两边写同一行会互相覆盖，冲突无法仲裁；单独运行时对方的表仍在，不满足"精简"；权限无法物理隔离 |
| **C. 主从复制（CMDB 主库，FSU 读副本）** | 要维护复制链路，故障点变多；**FSU 单独部署时无副本可用**，退化为无资产数据，违背"独立运行"要求 |

#### ⚠️ 关键约束：编排端不能依赖任何在线系统

**CMDB 运行在 PVE 虚拟机里，断电时会被 UPS 编排优先关掉——也就是编排端要用的数据，比编排自己先消失。**

同样地，断电时 MySQL 服务器、FSU 监控端的采集服务也可能已经停摆。如果编排端在断电瞬间才去查"该关哪些机器"，等于**向一个刚被自己关掉的系统求助**，必然失败。因此确立一条原则：

> **`shared` 表只是"配置来源"，不是"运行时依赖"。**
> **监控端**在线直连数据库（它本来就在线）；**编排端**只读本地快照，**关机的全过程中不访问任何网络服务**。

注意区分两个角色：**"FSU 能不能写库"和"编排端能不能联网"是两件事**。监控端可以写库、需要实时，编排端必须离线、只看快照。

| ❌ 错误做法 | ✅ 正确做法 |
|---|---|
| FSU 运行时直连 CMDB 查资产 | 定期同步 → 落地本地缓存 |
| 断电时查 CMDB | 断电时只读本地缓存 |
| CMDB 故障则 FSU 瘫痪 | CMDB 故障只影响"资产数据不再更新"，FSU 照常工作 |

附带好处：**FSU 单独部署时完全不需要 CMDB**，只要一份本地快照即可，正好满足"独立运行"的要求。

#### 缓存策略：监控端写库，编排端读快照

FSU 的两部分对数据的诉求不同，因此**缓存的作用是把"在线可写的监控端"与"必须离线的编排端"解耦**：

```
┌─────────────────────────────────────────────────────────┐
│ FSU 监控端（在线，可以写数据库）                          │
│   采集 · 展示 · 改点位 · 调机柜布局                       │
└───────────────┬─────────────────────────────────────────┘
                │ 写入（字段级，PATCH 语义）
                ▼
        shared（MySQL 共享资产表）
                │ 周期同步（15~30 分钟一次）
                ▼
┌─────────────────────────────────────────────────────────┐
│ 编排端本地快照（SQLite / JSON，落盘持久化）                │
│   与网络、与 MySQL、与监控端完全无关                       │
└───────────────┬─────────────────────────────────────────┘
                │ 断电时只读这一份
                ▼
        UPS 编排：生成关机计划 → 逐台关停
```

**为什么监控端写库、编排端读快照，而不是两者都读库**：

| | 监控端 | 编排端 |
|---|---|---|
| 网络前提 | 在线 | **可能已断网** |
| 数据实时性要求 | 高（改完要能看到） | **低**（资产一小时不变也没关系） |
| 失败后果 | 显示不出数据，可重试 | **关不了机，机器硬断** |
| 结论 | 直连 MySQL | **必须本地快照** |

**编排端的快照必须包含关机流程的全部输入**（这些数据在断电后都不会变化，快照方案天然成立）：

| 数据项 | 用途 | 主要写入方 |
|---|---|---|
| 节点清单、主机名、管理 IP | 决定要关谁 | CMDB / 监控端 |
| 所属机柜 / 机房 / 哪个 UPS | 分组与顺序 | CMDB / 监控端 |
| 节点角色（PVE / GPU / 普通 Linux） | 编排分类 | 监控端（现场界定） |
| 关机顺序 | 编排逻辑 | 监控端 |
| 哪些节点带 MON | 排到最后关闭 | 监控端 |
| iDRAC / IPMI 地址与凭据 | 带外关机 | 监控端（或本地配置） |

**实现要点**：

1. **快照要持久化落盘**（不能只放内存），断电重启后仍可读。
2. **快照来源可以是监控端，不限于 CMDB**：编排端只需一份"最终合并后"的资产视图，不必关心它来自哪个系统。监控端从 CMDB 同步后再叠加自己的修改，是更合理的取数方式。
3. **记录快照时间与来源**，编排启动时写进日志，便于事后核对"用的是哪一版资产"。
4. **快照过期检测**：启动时若发现快照超过设定阈值（如 7 天未更新），记警告但**仍然使用**——宁可用旧数据把关机跑完，也不要因为"数据可能过期"而放弃关机。**关机是最后一道保险，不能因为数据可疑就不执行。**
5. **同步失败不阻塞**：MySQL / 监控端不可达时保留上一份快照，只记日志。
6. **手工兜底**：支持本地配置文件覆盖/补充快照，确保长期不可用时仍能人工维护。

#### 实施步骤（未来执行时参考）

1. **抽共享契约**：从 CMDB 的 35 张表中挑出共享表，抽出独立建表 SQL 到 `deployment/mysql-init/shared-schema.sql`。**同时逐字段标注"归谁写"**（资产字段 / 监控字段），该注释即两边的共同清单，不得私改。
2. **CMDB 侧改造**（小）：
   - 共享表的 `CREATE TABLE` 移出 `cmdb-init.sql`；Mapper/Entity 库名改用 `shared`（或配置化）
   - **写接口改为 PATCH 语义**：只更新本系统负责的字段，不要整行 `UPDATE`（否则会覆盖 FSU 监控端刚改的点位）
   - 读取逻辑不变
3. **FSU 监控端**（可写）：
   - 直连 MySQL，按字段级权限写入自己负责的字段（机柜位置、点位绑定、采集参数、关机顺序等）
   - 提供**资产视图接口**：从 CMDB 同步来的数据 + 自己维护的字段，合并成一份完整视图
4. **FSU 编排端**（只读 + 离线）：
   - 新增 `internal/asset` 包：①周期同步任务（从监控端或 MySQL 拉取合并后视图）②读取本地快照——**编排只走本地快照这条路径**
   - `fsu` schema 增加"传感器登记表"，用 `machine_room_id` / `cabinet_id` 做**逻辑外键**（跨 schema 不建物理外键，避免分库时成为负担）
   - InfluxDB 给时序打 `sensor_id` / `room_id` 标签用于聚合

#### 需要先决定的问题

| 问题 | 状态 / 待定 |
|---|---|
| `shared` 写权归属 | **已定**：按字段划分——资产字段归 CMDB，机房布局/监控字段归 FSU 监控端；编排端只读。需在接口层实现 PATCH 语义 |
| 字段归属清单 | **待细化**：共享表每个字段要逐个标注归谁写，作为两边的共同清单 |
| FSU 元数据落点 | 传感器/点位是否迁入 MySQL，还是继续留在 SQLite |
| 是否双向登记 | FSU 采集器本身是否也要在 CMDB 中登记为机房设备 |
| 同步频率 | 资产变更不频繁，建议 15～30 分钟；需与运维确认可接受的"过期窗口" |
| 快照过期阈值 | 建议 7 天未更新告警；阈值待定 |

#### 潜在收益（超出"共享数据"本身）

若资产模型统一，**UPS 编排子系统可直接从本地快照读取机器清单**（哪些 PVE、哪些 GPU、在哪台机柜），无需再手工维护主机名列表。这可能比数据共享本身更有价值。

---

## 8. 后端 HTTP API【已实现】

后端 API 内置于 `fsu-core`。前端静态文件由 Nginx 托管，`/api` 反向代理到后端。

### 8.1 接口列表

除 `GET /api/v1/health`、`GET /api/v1/auth/status`、`POST /api/v1/auth/login` 外，所有接口都需要在请求头携带 `Authorization: Bearer <token>`，否则返回 `401`。

| 接口 | 说明 |
| --- | --- |
| `GET /api/v1/health` | 健康检查，返回历史查询是否可用（无需登录） |
| `GET /api/v1/auth/status` | 查询是否启用登录验证及当前令牌是否有效（无需登录） |
| `POST /api/v1/auth/login` | 用户名密码登录，返回令牌与过期时间（无需登录） |
| `POST /api/v1/auth/logout` | 注销当前令牌 |
| `GET /api/v1/auth/me` | 查询当前登录用户与令牌过期时间 |
| `PUT /api/v1/auth/password` | 修改当前用户密码，成功后返回新令牌 |
| `GET /api/v1/sensors` | 传感器列表及最新值（含配置中尚无数据的点位） |
| `GET /api/v1/latest?sensor_id=xxx` | 单个传感器最新值 |
| `GET /api/v1/history?sensor_id=xxx&start=&end=&step=60s` | 按步长聚合的历史曲线 |
| `GET /api/v1/sensor-config` | 读取传感器配置，按 `modbus` / `rsnet` / `manual` 分组 |
| `POST /api/v1/sensor-config` | 新增传感器，请求体 `{"type":"modbus","sensor":{...}}` |
| `PUT /api/v1/sensor-config?type=modbus&name=原名称` | 修改传感器，`name` 为修改前的名称 |
| `DELETE /api/v1/sensor-config?type=modbus&name=名称` | 删除传感器 |
| `GET /api/v1/system-config` | 读取自动采集开关：`modbus_enabled`、`rsnet_enabled` |
| `PUT /api/v1/system-config` | 更新自动采集开关，请求体可只带一个字段，如 `{"modbus_enabled":true}` |
| `POST /api/v1/manual-reading` | 为人工录入传感器记录一次温湿度读数，可指定历史时间补录 |

传感器写接口保存成功后，`fsu-core` 会重启对应驱动（`modbus` 或 `rsnet`），使其重新读取 YAML 配置；`manual` 类型不参与自动采集，不会触发驱动重启。

`PUT /api/v1/system-config` 会同时更新 `collector.enabled`、`rsnet.enabled` 与 `plugins.drivers[].enabled` 并写回 YAML，随后立即启动或停止对应驱动，无需重启 `fsu-core`。启用 Modbus 时要求 `serial.port` 非空且存在带 `command` 的 `modbus` 驱动；启用 rsnet 时要求 `rsnet.listen` 非空且存在带 `command` 的 `rsnet` 驱动，否则返回 400。

`POST /api/v1/manual-reading` 用于没有联网功能、需要人工抄录的温湿度计，请求体：

```json
{"name":"人工温湿度计1","temperature":24.6,"humidity":55.2,"time":"2026-10-18T09:00:00+08:00"}
```

- `name` 必须是配置中 `manual_sensors` 已存在的名称，否则返回 404。
- 温度和湿度均为必填，温度范围 -40–85 ℃，湿度范围 0–100 %。
- `time` 可选，RFC3339 格式；省略时取录入时刻。指定历史时间即可补录，例如按蓝牙温度计的历史记录追加。
- 补录只追加记录，不覆盖已有数据；实时表始终取时间戳最新的读数。记录时间不能晚于当前时间（允许 1 分钟时钟误差）。
- 数据写入与自动采集相同的存储链路（边缘 outbox → 中心 InfluxDB）；该接口没有采集周期，调用一次记录一次。
- 成功时返回 `201`，响应包含 `name`、`location`、`temperature`、`humidity`、`time`（实际记录时间）和 `received_at`（服务器接收时间），便于批量补录时核对。

登录相关接口说明：

- 登录请求体 `{"username":"admin","password":"admin123"}`，成功返回 `token`、`username`、`expires_at`；用户名或密码错误统一返回 401，不区分具体原因。
- 令牌为随机字符串，保存在 `fsu-core` 内存中，默认有效期 12 小时（`auth.session_ttl_hours`）。进程重启后所有令牌失效，需要重新登录。
- 前端把令牌保存在浏览器 `localStorage`（键 `fsu.token`），请求时自动附加 `Authorization` 头；收到 401 会清除令牌并返回登录页。
- 修改密码请求体 `{"old_password":"...","new_password":"..."}`。新密码长度 8–128 位且不能与原密码相同；成功后旧令牌全部失效，并返回新令牌。
- 修改密码会以原子方式写回 `sensors.yaml` 的 `auth.users[].password_hash`，配置中的注释保留。

### 8.2 参数与限制

`/api/v1/history`：

| 参数 | 必填 | 说明 |
| --- | --- | --- |
| `sensor_id` | 是 | 传感器标识 |
| `start` | 否 | RFC3339 时间，默认 `end - 1h` |
| `end` | 否 | RFC3339 时间，默认当前时间 |
| `step` | 否 | Go duration，默认 `60s`，最小 `1s` |

其他限制：

- 单次聚合点数上限 10000，超出返回 400。
- 未配置 InfluxDB 时返回 503。
- 中心查询失败返回 502。
- 查询类接口仅支持 GET，其他方法返回 405；`/api/v1/sensor-config` 支持 GET、POST、PUT、DELETE；`/api/v1/system-config` 支持 GET、PUT、POST。
- `sensor_id` 在拼入 SQL 前做单引号转义，measurement 名使用常量。

`/api/v1/sensor-config` 写操作校验：

- 名称全局唯一，不能为空、不能包含 `@`（`@` 用于存储键分隔名称与位置）。
- Modbus 地址范围 1–247，且同一总线内不可重复。
- rsnet 的 `device_id + node_id` 组合不可重复。
- 人工录入传感器只需 `name` 与 `location`，没有采集周期和协议参数。
- 名称在 `modbus` / `rsnet` / `manual` 三类之间必须全局唯一。
- 采集间隔不能为负数，`0` 表示沿用 `collector.interval`。
- 配置以原子方式写回 `sensors.yaml`，仅替换 `sensors`、`rsnet.sensors` 与 `manual_sensors` 三段，其余内容与注释保留。

`/api/v1/system-config` 开关校验：

- `modbus_enabled` 为 `true` 时，`serial.port` 不能为空，且 `plugins.drivers` 中必须存在 `name: modbus` 且 `command` 非空的驱动。
- `rsnet_enabled` 为 `true` 时，`rsnet.listen` 不能为空，且 `plugins.drivers` 中必须存在 `name: rsnet` 且 `command` 非空的驱动。
- 开关变更以原子方式写回 `sensors.yaml`，只修改上述三处 `enabled` 字段，其余配置与注释保留。

### 8.3 调用示例

```bash
# 登录获取令牌（默认管理员 admin / admin123，首次登录后请立即修改密码）
TOKEN=$(curl -s -X POST "http://127.0.0.1:8080/api/v1/auth/login" \
  -H "Content-Type: application/json" \
  -d '{"username":"admin","password":"admin123"}' | sed -n 's/.*"token":"\([^"]*\)".*/\1/p')

# 健康检查与登录状态无需令牌
curl "http://127.0.0.1:8080/api/v1/health"
curl "http://127.0.0.1:8080/api/v1/auth/status"

# 其余接口都需要带令牌
curl -H "Authorization: Bearer $TOKEN" "http://127.0.0.1:8080/api/v1/sensors"
curl -H "Authorization: Bearer $TOKEN" "http://127.0.0.1:8080/api/v1/latest?sensor_id=传感器1"
curl -H "Authorization: Bearer $TOKEN" "http://127.0.0.1:8080/api/v1/history?sensor_id=传感器1&start=2026-10-18T00:00:00Z&end=2026-10-19T00:00:00Z&step=5m"

# 新增 Modbus 传感器
curl -X POST "http://127.0.0.1:8080/api/v1/sensor-config" \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"type":"modbus","sensor":{"address":4,"name":"传感器4","location":"机房D","interval":10,"register_map":{"temperature":0,"humidity":1,"temperature_compensation":2,"humidity_compensation":3},"compensation":{"temperature":0,"humidity":0}}}'

# 删除 rsnet 传感器
curl -X DELETE -H "Authorization: Bearer $TOKEN" \
  "http://127.0.0.1:8080/api/v1/sensor-config?type=rsnet&name=WIFI温湿度计1"

# 新增人工录入传感器（无联网功能，无采集周期）
curl -X POST "http://127.0.0.1:8080/api/v1/sensor-config" \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"type":"manual","sensor":{"name":"人工温湿度计1","location":"机房A"}}'

# 录入一次读数（默认取当前时间）
curl -X POST "http://127.0.0.1:8080/api/v1/manual-reading" \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"name":"人工温湿度计1","temperature":24.6,"humidity":55.2}'

# 补录昨天的读数
curl -X POST "http://127.0.0.1:8080/api/v1/manual-reading" \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"name":"人工温湿度计1","temperature":24.1,"humidity":54.8,"time":"2026-10-18T09:00:00+08:00"}'

# 查看采集开关
curl -H "Authorization: Bearer $TOKEN" "http://127.0.0.1:8080/api/v1/system-config"

# 打开 Modbus 采集（会写回配置并启动驱动）
curl -X PUT "http://127.0.0.1:8080/api/v1/system-config" \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"modbus_enabled":true}'

# 关闭 rsnet 接入
curl -X PUT "http://127.0.0.1:8080/api/v1/system-config" \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"rsnet_enabled":false}'

# 修改密码（成功后旧令牌失效，需使用返回的新令牌）
curl -X PUT "http://127.0.0.1:8080/api/v1/auth/password" \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"old_password":"admin123","new_password":"替换为新的强密码"}'

# 退出登录
curl -X POST -H "Authorization: Bearer $TOKEN" "http://127.0.0.1:8080/api/v1/auth/logout"
```

### 8.4 安全建议

系统已内置登录验证，默认启用。首次部署后请立即修改默认管理员密码，并注意：

- 默认账号为 `admin` / `admin123`，仅用于初始登录；上线前必须在页面“修改密码”中更换为强密码。
- 密码使用 PBKDF2-HMAC-SHA256（210000 次迭代）加盐哈希后保存在 `sensors.yaml`，不保存明文。
- 会话令牌保存在内存中，进程重启后失效；如怀疑令牌泄露，重启 `fsu-core` 或修改密码即可让旧令牌全部失效。
- 如需新增账号，在 `auth.users` 中增加条目并为 `password_hash` 生成哈希（见第 10 节），然后重启 `fsu-core`。
- 建议同时通过防火墙限制访问来源，并在 Nginx 层配置 HTTPS，避免密码和令牌在明文 HTTP 中传输。
- 登录接口暂未内置失败次数限制，建议在 Nginx 或网关层对 `/api/v1/auth/login` 做来源限制和频率限制。
- 不要把 InfluxDB 端口暴露到办公网或公网。
- 多角色权限、操作审计日志尚未实现，如需按角色区分读写权限，需另行开发。

---

## 9. 前端与 Nginx

### 9.1 前端功能【已实现】

- 登录验证：未登录时显示登录页，登录成功后进入主界面；令牌过期或接口返回 401 时自动退回登录页。
- 账号操作：顶栏显示当前用户名，支持修改密码和退出登录；修改密码成功后自动换用新令牌，无需重新登录。
- 实时数据表格：展示传感器名称、位置、温度、湿度、状态、更新时间，每 5 秒刷新。
- 传感器管理：支持 Modbus、rsnet 与人工录入传感器的添加、修改、删除；Modbus / rsnet 保存后自动重启对应驱动，人工录入不重启驱动。
- 采集开关：对话框顶部提供 Modbus 采集与 rsnet 接入开关，默认关闭；切换后立即启动或停止对应驱动，失败时自动回滚并提示。
- 人工录入：无联网功能的温湿度计在实时表中提供“录入”按钮，手工填写温度、湿度后立即记录，无采集周期；记录时间可改为历史时刻，用于补录漏记或蓝牙温度计历史记录。
- 历史趋势：温度、湿度双 Y 轴折线图，支持 1 / 6 / 24 小时范围。
- 时间范围与聚合步长：1 小时用 `60s`，6 小时用 `5m`，24 小时用 `15m`。

### 9.2 本地开发

```bash
cd web
npm install
npm run dev
```

Vite 开发服务器默认监听 `5173`，并将 `/api` 代理到 `http://127.0.0.1:8080`，无需配置 Nginx。

### 9.3 构建

要求 Node.js 18+、npm 9+：

```bash
cd web
npm install
npm run build
```

产物位于 `web/dist`。

### 9.4 部署

```bash
# 1. 静态文件放入 Nginx 站点目录
sudo mkdir -p /var/www/fsu
sudo cp -r web/dist/* /var/www/fsu/

# 2. 安装站点配置
sudo cp deploy/nginx/fsu.conf /etc/nginx/conf.d/fsu.conf
sudo nginx -t && sudo systemctl reload nginx
```

Nginx 关键配置：

```nginx
server {
    listen 80;
    server_name _;
    root /var/www/fsu;
    index index.html;

    location /api/ {
        proxy_pass http://127.0.0.1:8080;
        proxy_http_version 1.1;
        proxy_set_header Host $host;
        proxy_set_header X-Real-IP $remote_addr;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto $scheme;
        proxy_read_timeout 30s;
    }

    location / {
        try_files $uri $uri/ /index.html;
    }

    location /assets/ {
        expires 7d;
        add_header Cache-Control "public, max-age=604800, immutable";
    }

    location = /index.html {
        add_header Cache-Control "no-cache";
    }
}
```

说明：

- `try_files` 保证单页应用刷新后仍能加载。
- `index.html` 不缓存，发布后立即生效。
- 带哈希的静态资源长期缓存。
- 生产环境建议启用 gzip 并配置 HTTPS。

---

## 10. 配置说明

配置文件为 `configs/sensors.yaml`。仓库自带的默认配置**不包含任何传感器，Modbus 与 rsnet 驱动也默认关闭**；首次部署后请在 Web 页面“传感器管理”中添加传感器并打开对应采集开关，保存时会自动写回该文件。下面是包含各类传感器的完整示例：

```yaml
# RS485 串口配置
serial:
  port: "COM3"          # Windows 为 COMx，Linux 为 /dev/ttyUSBx
  baud_rate: 9600
  parity: "N"           # N/O/E
  data_bits: 8
  stop_bits: 1

# RS485 Modbus 轮询采集
collector:
  enabled: true         # 示例中已打开；实际可在前端开关控制
  interval: 10          # 默认采集间隔（秒）
  timeout: 2            # 通信超时（秒）
  retry_count: 3        # 重试次数

# 存储配置
storage:
  type: "edge_outbox"
  path: "./data/outbox.db"
  outbox:
    flush_interval: 1        # 转发间隔（秒）
    batch_size: 5000         # 单次最多转发行数
    max_bytes: 2147483648    # 队列上限 2 GiB
    max_age_days: 7          # 队列数据最长保留 7 天

# 中心 InfluxDB 3.x
influx:
  url: "http://127.0.0.1:8181"
  database: "fsu"
  token: ""                   # InfluxDB 3 Core 默认关闭认证
  timeout: 10                 # 写入超时（秒）

# 后端 HTTP API
api:
  enabled: true
  listen: ":8080"

# 登录验证
auth:
  enabled: true
  session_ttl_hours: 12       # 会话有效期（小时），进程重启后需重新登录
  users:
    - username: admin
      password_hash: "pbkdf2_sha256$210000$IyW1wlDc1nk5nVtWHCNP8Q$VvcNNawma3IuB9ac3kW5oqCgFWAZ/4peaYNtiDXT/ww"   # 对应 admin123

# RS485 Modbus 传感器
sensors:
  - address: 1
    name: "传感器1"
    location: "机房A"
    interval: 1               # 关键点每秒采集
    register_map:
      temperature: 0x0000
      humidity: 0x0001
      temperature_compensation: 0x0002
      humidity_compensation: 0x0003
    compensation:
      temperature: 0.0
      humidity: 0.0

  - address: 2
    name: "传感器2"
    location: "机房B"
    interval: 10              # 一般温湿度点每 10 秒
    register_map:
      temperature: 0x0000
      humidity: 0x0001
      temperature_compensation: 0x0002
      humidity_compensation: 0x0003
    compensation:
      temperature: 0.0
      humidity: 0.0

# WiFi 温湿度计
rsnet:
  enabled: true
  listen: ":2404"
  sensors:
    - device_id: 12345678
      node_id: 1
      name: "WIFI温湿度计1"
      location: "机房A"

# 人工录入传感器（无联网功能，无采集周期）
manual_sensors:
  - name: "人工温湿度计1"
    location: "机房A"

# 插件驱动
plugins:
  socket: "/tmp/fsu-core.sock"
  drivers:
    - name: rsnet
      command: "./bin/fsu-driver-rsnet"
      enabled: true
    - name: modbus
      command: "./bin/fsu-driver-modbus"
      enabled: true
```

配置段与使用进程的对应关系：

| 配置段 | 使用进程 | 说明 |
| --- | --- | --- |
| `serial`、`collector`、`sensors` | `fsu-driver-modbus` | 串口参数、轮询策略与寄存器映射 |
| `rsnet` | `fsu-driver-rsnet` | WiFi 温湿度计监听与点位映射 |
| `manual_sensors` | `fsu-core` | 人工录入点位登记，无采集周期，不拉起驱动 |
| `storage`、`influx` | `fsu-core` | 边缘 outbox 与中心写入 |
| `api` | `fsu-core` | 后端 HTTP API |
| `auth` | `fsu-core` | 登录验证、账号与密码哈希 |
| `plugins` | `fsu-core` | 插件套接字与驱动拉起 |

核心与驱动读取同一份配置文件，因此：

- `collector.enabled` 为 `false` 或 `serial.port` 为空时，`fsu-driver-modbus` 启动后立即退出；
- `rsnet.enabled` 为 `false` 时，`fsu-driver-rsnet` 启动后立即退出；
- 默认配置中驱动本身也是关闭的，因此不会出现上述重启循环。若手工只改了 `plugins.drivers[].enabled` 而未同步对应配置段，驱动会被反复重启。

配置要点：

- `collector.enabled` 为 `true` 且 `serial.port` 非空时，`fsu-driver-modbus` 才会正常采集。
- `rsnet.enabled` 为 `true` 时，`fsu-driver-rsnet` 才会监听端口。
- `plugins.drivers[].enabled` 控制 `fsu-core` 是否拉起对应驱动。
- 推荐通过 Web 页面“传感器管理”的开关启用或关闭采集：接口会同时更新上述三处并即时启停驱动，避免配置不一致。
- 传感器 `interval` 为 0 或省略时继承 `collector.interval`。
- 未使用的驱动无需部署二进制，也无需启用。
- 驱动进程不做持久化，所有采样通过插件套接字上报 `fsu-core` 落库。
- `auth.enabled` 为 `true` 时，除 `health`、`auth/status`、`auth/login` 外的接口都校验令牌；此时 `auth.users` 不能为空，否则 `fsu-core` 启动失败。
- 生成或重置密码哈希（从标准输入读取明文，输出一行哈希）：

```bash
printf '%s' '新密码' | ./bin/fsu-core -hash-password
```

Windows PowerShell：

```powershell
'新密码' | .\bin\fsu-core.exe -hash-password
```

- 将输出的哈希替换到对应账号的 `password_hash` 后重启 `fsu-core` 生效；页面“修改密码”会自动写回配置，无需手工编辑。
- 新增账号：在 `auth.users` 中增加 `username` 与 `password_hash` 两项即可；用户名区分大小写，不能重复。
- 如确实不需要登录验证，可将 `auth.enabled` 设为 `false`，此时所有 API 恢复匿名访问，仅建议在完全隔离的调试环境使用。

---

## 11. 构建、部署与运行

### 11.1 环境要求

- Go 1.21+。
- Linux（推荐，含 ARM 网关）；驱动依赖 Unix 域套接字，需在 Linux 运行，可在其他平台交叉编译。
- Node.js 18+、npm 9+（仅构建 Web 界面时需要）。
- InfluxDB 3.x（长期存储时需要）。

依赖由 `go mod tidy` 自动拉取，主要包括：

- `github.com/tarm/serial`
- `modernc.org/sqlite`
- `gopkg.in/yaml.v3`

### 11.2 获取依赖

```bash
git clone <仓库地址> fsu
cd fsu
go mod tidy
```

### 11.3 构建

```bash
go build -o bin/fsu-core          ./cmd/fsu-core
go build -o bin/fsu-driver-rsnet  ./cmd/fsu-driver-rsnet
go build -o bin/fsu-driver-modbus ./cmd/fsu-driver-modbus
```

一次性构建全部：

```bash
go build -o bin/ ./cmd/...
```

交叉编译到 ARM64 网关：

```bash
GOOS=linux GOARCH=arm64 go build -o bin/ ./cmd/...
```

### 11.4 部署目录

```
fsu/
├── bin/
│   ├── fsu-core
│   ├── fsu-driver-rsnet
│   └── fsu-driver-modbus
├── configs/
│   └── sensors.yaml
├── deploy/
│   ├── nginx/
│   │   └── fsu.conf
│   └── systemd/
│       └── fsu-core.service
├── data/
│   └── outbox.db          # 运行时自动创建
└── web/
    └── dist/              # npm run build 产物
```

`plugins.drivers[].command` 使用相对路径，需在 `fsu/` 目录下启动 `fsu-core`；使用 systemd 时应设置 `WorkingDirectory`。

### 11.5 运行

```bash
./bin/fsu-core -config configs/sensors.yaml
```

`fsu-core` 会依据 `plugins.drivers[].enabled` 自动拉起并监管驱动进程，驱动异常退出会自动重启。

正常运行时的进程结构：

```
fsu-core
├── fsu-driver-rsnet    （plugins.drivers 中 enabled: true 时）
└── fsu-driver-modbus   （plugins.drivers 中 enabled: true 时）
```

驱动不需要单独配置 systemd 服务，其生命周期由 `fsu-core` 统一管理。若需开机自启，只需为 `fsu-core` 配置一个 systemd 服务：

```bash
# 1. 创建系统用户（若尚未创建）
sudo useradd --system --no-create-home --shell /usr/sbin/nologin fsu
# 使用 Modbus 串口时，将服务用户加入 dialout 组
sudo usermod -aG dialout fsu

# 2. 部署程序（本示例使用 /opt/fsu）
sudo mkdir -p /opt/fsu
sudo cp -r bin configs deploy /opt/fsu/
sudo mkdir -p /opt/fsu/data
sudo chown -R fsu:fsu /opt/fsu

# 3. 安装并启用服务
sudo cp /opt/fsu/deploy/systemd/fsu-core.service /etc/systemd/system/
sudo systemctl daemon-reload
sudo systemctl enable --now fsu-core

# 4. 查看状态与日志
sudo systemctl status fsu-core
journalctl -u fsu-core -f
```

服务单元要点（见 [deploy/systemd/fsu-core.service](deploy/systemd/fsu-core.service)）：

- `WorkingDirectory=/opt/fsu`，保证相对路径的驱动命令、配置和 outbox 正确解析。
- `Restart=always` + `RestartSec=5s`，异常退出后自动拉起；`systemctl stop` 不会触发重启。
- `KillSignal=SIGTERM`，`fsu-core` 收到后先停止驱动子进程再退出，避免遗留孤儿进程。
- 未使用 Modbus 串口时，可删除 `SupplementaryGroups=dialout`。
- 若部署目录不是 `/opt/fsu`，需同步修改 `WorkingDirectory`、`ExecStart` 和 `Documentation`。

手动修改 `configs/sensors.yaml` 后，执行 `sudo systemctl restart fsu-core` 使配置生效；通过 Web/API 修改传感器配置时无需重启核心，驱动会自动重启。

单独调试驱动时：

```bash
./bin/fsu-driver-rsnet  -config configs/sensors.yaml -core-socket /tmp/fsu-core.sock -source rsnet
./bin/fsu-driver-modbus -config configs/sensors.yaml -core-socket /tmp/fsu-core.sock -source modbus
```

| 参数 | 说明 |
| --- | --- |
| `-config` | 配置文件路径 |
| `-core-socket` | 插件套接字，须与 `plugins.socket` 一致 |
| `-source` | 驱动名称，用于标识数据来源 |

### 11.6 访问

- Web 界面：`http://服务器IP/`
- API：`http://服务器IP/api/v1/`
- 健康检查：`http://服务器IP/api/v1/health`

---

## 12. 数据模型参考

当前实际存储以 `env_sample` 时序记录为主，配置使用 YAML。以下模型用于后续设备管理、告警管理扩展，属于**【规划中】**的设计参考，不是当前数据库结构。

```go
type Device struct {
    ID           string       `json:"id"`
    Name         string       `json:"name"`
    Type         string       `json:"type"` // sensor, collector, ups, pdu
    Model        string       `json:"model"`
    Manufacturer string       `json:"manufacturer"`
    IPAddress    string       `json:"ip_address"`
    MACAddress   string       `json:"mac_address"`
    Location     string       `json:"location"`
    Status       string       `json:"status"` // online, offline, error
    LastSeen     time.Time    `json:"last_seen"`
    Config       DeviceConfig `json:"config"`
    Metrics      []Metric     `json:"metrics"`
}

type DeviceConfig struct {
    SampleInterval  int                  `json:"sample_interval"` // 秒
    AlarmThresholds map[string]float64   `json:"alarm_thresholds"`
    Communication   CommunicationParams  `json:"communication"`
}

type CommunicationParams struct {
    Protocol string `json:"protocol"`
    Port     int    `json:"port"`
    BaudRate int    `json:"baud_rate"`
    Parity   string `json:"parity"`
}

type Metric struct {
    ID         string           `json:"id"`
    Name       string           `json:"name"`
    DeviceID   string           `json:"device_id"`
    Type       string           `json:"type"` // temperature, humidity, voltage
    Unit       string           `json:"unit"`
    Value      float64          `json:"value"`
    Timestamp  time.Time        `json:"timestamp"`
    Status     string           `json:"status"` // normal, warning, error
    Thresholds MetricThresholds `json:"thresholds"`
}

type MetricThresholds struct {
    MinNormal  float64 `json:"min_normal"`
    MaxNormal  float64 `json:"max_normal"`
    MinWarning float64 `json:"min_warning"`
    MaxWarning float64 `json:"max_warning"`
}

type Alarm struct {
    ID             string    `json:"id"`
    DeviceID       string    `json:"device_id"`
    MetricID       string    `json:"metric_id"`
    Type           string    `json:"type"`
    Level          string    `json:"level"` // info, warning, error, critical
    Message        string    `json:"message"`
    Timestamp      time.Time `json:"timestamp"`
    Status         string    `json:"status"` // active, acknowledged, resolved
    AcknowledgedBy string    `json:"acknowledged_by"`
    AcknowledgedAt time.Time `json:"acknowledged_at"`
    ResolvedAt     time.Time `json:"resolved_at"`
}

type Location struct {
    ID          string      `json:"id"`
    Name        string      `json:"name"`
    Type        string      `json:"type"` // room, rack, area
    ParentID    string      `json:"parent_id"`
    Description string      `json:"description"`
    Coordinates Coordinates `json:"coordinates"`
    Devices     []string    `json:"devices"`
}

type Coordinates struct {
    X float64 `json:"x"`
    Y float64 `json:"y"`
    Z float64 `json:"z"`
}
```

---

## 13. 告警与分析【规划中】

当前版本只采集和存储数据，不包含告警规则引擎和分析模块。后续设计建议：

### 13.1 告警

- 阈值告警：温度过高/过低、湿度过高/过低。
- 持续时间条件：越限持续 N 秒才触发，避免瞬时抖动误报。
- 设备离线告警：超过预期采集周期未收到数据。
- 告警级别：提示、警告、严重、紧急。
- 通知渠道：短信、邮件、电话、APP 推送（按现场条件选择）。
- 告警确认、抑制、去重和升级。

### 13.2 分析

- 趋势分析：按小时/天聚合，识别温湿度变化规律。
- 报表：日报、周报、月报。
- 故障预测和节能优化：需积累足够历史数据后另行评估，不建议在没有数据基础时承诺效果。

---

## 14. 可靠性与安全

### 14.1 可靠性

- 边缘 outbox 在中心不可达时继续缓存，恢复后补发。
- 驱动进程异常退出由 `fsu-core` 自动重启。
- 串口通信设置超时和重试，失败数据记录状态。
- 关键网络设备和链路可采用冗余设计【规划中】。
- 中心 InfluxDB 单节点部署时，应定期备份并验证恢复流程。

### 14.2 安全

- **物理安全**：限制设备访问，机柜上锁并纳入视频监控。
- **网络安全**：FSU 与办公网隔离；只开放必要端口；InfluxDB 不对外暴露。
- **系统安全**：最小权限运行；关闭不需要的服务；及时更新补丁。
- **数据安全**：定期备份；敏感配置和 Token 不写入代码仓库。
- **API 安全**：已内置登录验证（Bearer Token），默认启用；默认账号 `admin` / `admin123` 仅用于首次登录，上线前必须修改。生产环境仍应通过防火墙限制来源并配置 HTTPS。

### 14.3 扩展性

- 模块化驱动架构：新增厂商只需新增 `fsu-driver-*`，无需改动核心。
- 传感器按地址扩展，单总线容量受电气负载、地址空间和轮询能力限制。
- 需要更多关键点时，优先增加串口/总线，而不是无限缩短采集间隔。

---

## 15. 运维与故障排查

### 15.1 日常维护

- 每 6–12 个月校准一次温湿度传感器，或按厂商建议执行。
- 定期检查 RS485 接线、终端电阻和屏蔽接地。
- 定期检查 outbox 文件大小和磁盘余量。
- 定期验证 InfluxDB 查询和备份恢复。
- 及时更新软件，修复缺陷和安全漏洞。

### 15.2 常见问题

| 现象 | 可能原因 | 处理 |
| --- | --- | --- |
| 串口打开失败 | 设备名错误、权限不足、被占用 | 检查 `/dev/ttyUSB*`、加入 `dialout` 组、确认无其他程序占用 |
| 传感器无响应 | 地址错误、接线反接、供电异常、波特率不符 | 用 Modbus 调试工具逐项核对 |
| 数据明显偏差 | 寄存器缩放错误、补偿值错误、安装位置不当 | 核对手册和补偿配置，调整安装位置 |
| 部分传感器偶尔失败 | 总线过长、终端电阻缺失、干扰 | 检查布线、终端电阻、屏蔽接地，降低波特率 |
| 驱动未上报 | 非 Linux、套接字路径不一致、驱动未启用 | 检查 `plugins.socket`、`-core-socket` 和 `enabled` |
| 已添加传感器但无数据 | 对应采集开关未打开，或串口/监听地址未配置 | 在“传感器管理”中打开 Modbus / rsnet 开关；检查 `serial.port`、`rsnet.listen` 与驱动二进制路径 |
| 驱动反复重启 | `command` 路径错误、二进制缺失或不可执行、对应配置段未启用 | 检查 `plugins.drivers[].command`、文件权限及 `collector.enabled` / `rsnet.enabled`，查看驱动退出日志 |
| 历史查询返回 503 | 未配置 InfluxDB | 检查 `influx.url` 和 `influx.database` |
| 历史查询返回 502 | InfluxDB 不可达或 SQL 错误 | 查看后端日志，直接调用 InfluxDB 查询接口验证 |
| 接口返回 401 | 未登录、令牌过期（默认 12 小时）或 `fsu-core` 已重启 | 重新登录；若刚改过密码，使用修改密码接口返回的新令牌 |
| 忘记登录密码 | 明文密码不可找回，只能重置哈希 | 用 `printf '%s' '新密码' \| ./bin/fsu-core -hash-password` 生成哈希，替换 `auth.users[].password_hash` 后重启 |
| `fsu-core` 启动失败“auth.enabled 为 true，但 auth.users 中没有有效账号” | `auth` 段缺少账号或 `password_hash` 为空 | 补充账号哈希，或临时将 `auth.enabled` 设为 `false` |
| 前端页面 404 | Nginx 未配置 SPA 回退或静态文件未部署 | 检查 `try_files` 和 `/var/www/fsu` |
| 前端接口 502 | 后端未启动或端口不一致 | 检查 `api.listen` 和 Nginx `proxy_pass` |
| 人工录入返回 404 | 名称未在 `manual_sensors` 中登记 | 先在传感器管理中添加人工录入传感器，名称需完全一致 |
| 人工录入返回 400“记录时间不能晚于当前时间” | 终端时钟超前或选择了未来时间 | 校准录入终端时间；服务端仅容忍 1 分钟误差 |
| 补录后实时表数值未变化 | 补录时间早于当前最新读数 | 正常现象，历史曲线中可查到；实时表始终显示时间戳最新的读数 |

### 15.3 日志

- `fsu-core`：配置加载、插件套接字监听、驱动拉起与退出、outbox 转发、API 监听与查询错误。
- `fsu-driver-modbus`：串口打开、传感器注册、轮询失败与重试。
- `fsu-driver-rsnet`：端口监听、设备连接与上报解析。
- 驱动进程的标准输出和标准错误由 `fsu-core` 继承，默认与核心日志输出到同一终端或日志文件。

---

## 16. 实施计划与风险【示例】

以下为项目级计划模板，具体周期需按现场条件和采购情况调整。

### 16.1 实施阶段

1. 需求分析与现场勘察。
2. 系统设计与点位规划。
3. 硬件采购与到货验收。
4. 软件开发与联调。
5. 现场安装与网络配置。
6. 系统测试与试运行。
7. 人员培训与文档交付。
8. 正式上线与运维支持。

### 16.2 风险

| 风险 | 影响 | 应对 |
| --- | --- | --- |
| 传感器寄存器资料缺失或不准确 | 数据错误或无法接入 | 采购前索取完整协议手册，到货后逐点验证 |
| 单总线点位过多 | 1 秒采集无法满足 | 增加串口/总线或降低非关键点频率 |
| 网关磁盘不足 | outbox 丢最旧数据 | 估算写入速率，配置足够的 `max_bytes` 和磁盘余量 |
| 中心网络不稳定 | 数据积压 | 保证 outbox 容量，监控积压和重试状态 |
| InfluxDB 保留期设置错误 | 无法满足 1 年留存 | 建库时确认保留期，3.x 建库后不可修改 |
| 现场电磁干扰 | 通信误码 | 使用屏蔽双绞线、隔离收发器、正确接地 |

### 16.3 服务指标

文档中出现的 99.9% 可用性、30 分钟响应、4 小时解决等指标属于**示例目标**，不是当前系统的实测能力。正式项目应在合同中明确并配套监控、值班和备件方案。

---

## 17. 附录

### 附录 A 术语与缩略语

| 术语 | 说明 |
| --- | --- |
| FSU | Field Supervision Unit，现场监控单元 |
| UPS | Uninterruptible Power Supply，不间断电源 |
| PDU | Power Distribution Unit，电源分配单元 |
| HVAC | Heating, Ventilation and Air Conditioning，供暖、通风与空调 |
| Modbus RTU | 基于串行链路的 Modbus 协议 |
| CRC | 循环冗余校验 |
| SNMP | Simple Network Management Protocol，简单网络管理协议 |
| BACnet | Building Automation and Control Networks，楼宇自动化与控制网络 |
| MQTT | Message Queuing Telemetry Transport，消息队列遥测传输 |
| Line Protocol | InfluxDB 的行协议写入格式 |
| Flux | InfluxDB 1.x/2.x 的查询语言，InfluxDB 3.x 不支持 |
| outbox | 边缘端未发送数据队列 |

### 附录 B 设备清单【示例】

| 设备 | 型号 | 数量 | 用途 |
| --- | --- | --- | --- |
| RS485 温湿度传感器 | 按现场选型 | 按点位 | 温湿度采集 |
| RS485 转 USB/串口适配器 | 隔离型 | 按总线数 | 连接传感器 |
| 边缘网关 | ARM/x86 | 每机房 1 台 | 采集与缓存 |
| 中心服务器 | x86 | 1 台 | InfluxDB 与后端服务 |
| 工业交换机 | 按现场选型 | 按网络规模 | 网络连接 |
| 屏蔽双绞线、终端电阻、电源 | 按现场选型 | 按现场 | 总线与供电 |

> 原文档中的 TS-100、HS-100 等型号没有对应厂商和规格来源，不能作为采购依据，已改为按现场选型。

### 附录 C 参考标准

标准会更新，采购和验收前应核对现行有效版本：

| 标准 | 名称 | 备注 |
| --- | --- | --- |
| GB 50174-2017 | 数据中心设计规范 | 现行 |
| GB 50462-2024 | 数据中心基础设施施工及验收标准 | 2024-09-01 实施，替代 GB 50462-2015 |
| GB/T 2887-2011 | 计算机场地通用规范 | 以现行版本为准 |
| GB/T 9361-2011 | 计算机场地安全要求 | 以现行版本为准 |
| YD/T 1363.1-2023 | 通信局（站）电源、空调及环境集中监控管理系统 第 1 部分：系统技术要求 | 替代 YD/T 1363.1-2014 |
| YD/T 1363 系列 | 通信局（站）电源、空调及环境集中监控管理系统 | 各部分分别核对最新版本 |
| YD/T 1821-2018 | 通信局（站）机房环境条件要求与检测方法 | 替代 YD/T 1821-2008 |
| GB/T 22239-2019 | 信息安全技术 网络安全等级保护基本要求 | 按项目定级情况适用 |
| ISO/IEC 27001:2022 | 信息安全管理体系 | 使用 2022 版 |
| IEEE 802.3 | 以太网标准 | 以现行版本为准 |

> 原文档把 YD/T 1821-2008 写成《通信中心机房环境监控系统》，标准名称有误，且该版本已作废；GB 50462-2015 也已被 GB 50462-2024 替代。

### 附录 D 合并与科学性检查记录

合并过程中发现并修正的问题：

| 编号 | 原内容 | 问题 | 处理 |
| --- | --- | --- | --- |
| 1 | FSU = Facility Surveillance Unit | 英文全称错误 | 改为 Field Supervision Unit（现场监控单元） |
| 2 | 数据库使用 InfluxDB + Flux | InfluxDB 3.x 不支持 Flux | 改为 SQL / InfluxQL，并明确 3.x 限制 |
| 3 | InfluxDB + PostgreSQL + Redis + NATS | 对 10–100 点位过重，且当前未使用 | 当前实现只保留 SQLite outbox + InfluxDB；其余列为规划项 |
| 4 | Gin/Echo + GORM | 与当前代码不符 | 当前使用 Go 标准库 `net/http`，未使用 ORM |
| 5 | 移动 APP、Leaflet、AI 故障预测、节能分析 | 未实现却按现有能力描述 | 统一标注【规划中】 |
| 6 | YD/T 1821-2008《通信中心机房环境监控系统》 | 标准名称错误，且已被替代 | 改为 YD/T 1821-2018《通信局（站）机房环境条件要求与检测方法》 |
| 7 | GB 50462-2015 | 已被替代 | 改为 GB 50462-2024 |
| 8 | YD/T 1363.1-2014 | 已被替代 | 改为 YD/T 1363.1-2023 |
| 9 | ISO/IEC 27001 未注明版本 | 版本不明确 | 注明 2022 版 |
| 10 | 每个 RS485 总线段不超过 32 个设备 | 32 是标准单位负载，不是绝对设备数 | 补充 1/8 负载收发器和 Modbus 地址 1–247 的限制 |
| 11 | 推荐 CAT5e/CAT6 作为 RS485 总线 | 网线标称 100Ω，与 120Ω 终端不匹配 | 改为推荐 120Ω 屏蔽双绞线；网线仅短距离可用并要求阻抗匹配 |
| 12 | 未说明 1 秒采集的总线能力 | 容易误以为单总线可带 100 个 1Hz 点 | 增加帧长、事务时间和 10–20 点/秒的实际能力估算 |
| 13 | 默认 timeout=2s、retry=3 | 单点故障可阻塞约 6 秒，破坏 1Hz 调度 | 增加关键点超时/重试建议和故障点降频策略 |
| 14 | outbox 2 GiB + 7 天 | 100 点位满负荷下 2 GiB 约只能存 4–6 天 | 说明实际上限由字节数决定，7 天需约 3–4 GiB |
| 15 | DHT20/AM2320/SHT30 列入 RS485 方案 | 这些是 I2C 传感器，不能直接接 RS485 | 标注需 I2C 转 RS485/Modbus 转换模块 |
| 16 | Modbus 寄存器表当作通用表 | 寄存器映射因厂商而异 | 标注为示例，增加核对清单 |
| 17 | Go 数据模型使用中文字段名 | 不符合工程惯例 | 改为英文字段名 |
| 18 | 99.9% 可用性、4 小时解决等 | 属于目标而非实测能力 | 标注为示例指标，需在合同中明确 |
| 19 | 高可用、多服务器、数据库主从 | 当前未实现 | 标注【规划中】，并说明 InfluxDB 3 Core 单节点限制 |
| 20 | 设备清单使用虚构型号 | 无法采购 | 改为“按现场选型” |
| 21 | Web 界面被描述为附加功能 | 与实际前后端分离架构不符 | 补充 Nginx、API、前端构建与部署章节 |

---

**文档结束。**
