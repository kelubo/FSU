# NUT 入门：从看懂本项目配置开始

> **这份文档怎么用**
>
> 不是 NUT 手册的中文翻译，而是**以本项目的实际配置为主线**的学习材料。
> 每讲一个概念，都对应到 `primary/` 下的某个文件。学完能回答：
> 「为什么要有四个进程」「upssched 到底在等什么」「断电后脚本是怎么被叫起来的」。
>
> 官方资料：
> - 官网 <https://networkupstools.org>
> - 用户手册 <https://networkupstools.org/docs/user-manual.chunked>
> - 支持设备库 <https://networkupstools.org/ddl/>

---

## 一、NUT 是什么，解决什么问题

UPS 厂商各有一套协议：APC 用私有协议，山特走 SNMP，Eaton 又是另一种。
**如果没有统一层，每换一个品牌就要重写一遍监控程序。**

NUT 做的事就是这一层抽象：

```
各家 UPS（私有协议）  →  NUT 统一变量名  →  你的程序只说一种话
```

统一之后，无论背后是 APC 还是山特，读电量都是 `battery.charge`，看状态都是 `ups.status: OL`。

**官网数据**：支持 195 家厂商、1389 个型号。

### 一个关键理解

NUT **不是一个程序**，而是**四个各管一段的程序**。这是理解它的第一步，也是最多人卡住的地方。

---

## 二、四个进程，各管一段

| 程序 | systemd 服务 | 职责 | 配置文件 |
|---|---|---|---|
| **驱动** `snmp-ups` | `nut-driver@c10ks` | **唯一直接与硬件对话**的进程 | `ups.conf` |
| **数据服务** `upsd` | `nut-server` | 把变量通过 TCP 3493 对外提供 | `upsd.conf`、`upsd.users` |
| **监控** `upsmon` | `nut-monitor` | 盯状态、判断事件、触发动作 | `upsmon.conf` |
| **定时器** `upssched` | 无（被 upsmon 调起） | 负责"等 N 秒再动作" | `upssched.conf` |

### 为什么拆这么细

**① 驱动与数据服务分离**：驱动要贴着硬件（USB、串口、SNMP），协议千差万别；`upsd` 提供统一的网络接口。这样"换品牌"只需换驱动，其他都不动。

**② 数据服务与监控分离**：`upsd` 是无状态的读取服务，多台机器可以同时连它。
**这正是本方案不需要 FSD 广播的原因**——每台机器自己连 `upsd` 拿状态，不需要中心广播。

**③ 定时器单独一个**：`upsmon` 只会"状态一变就叫你"，不会"等 300 秒"。
**这个等待功能就在 `upssched` 里**，也是本项目最关键的一环。

---

## 三、逐文件讲解（对着你的配置看）

### 3.1 `ups.conf` —— 告诉 NUT 怎么连上 UPS

本项目配置（`primary/ups.conf`）：

```ini
[c10ks]
    driver = snmp-ups
    port = <NMC_IP>
    community = public
    snmp_version = v2c
    mibs = ietf
    pollfreq = 15
    desc = "SANTAK C10KS + NMC-G2"
```

逐行含义：

| 行 | 含义 | 注意事项 |
|---|---|---|
| `[c10ks]` | **UPS 名称**，后面的命令都用它 | 全项目都用这个名字，改名要同步改所有地方 |
| `driver = snmp-ups` | 用 SNMP 驱动（对接 RFC1628 标准 MIB） | 若是 USB 连接则用 `usbhid-ups` |
| `port = <NMC_IP>` | 驱动连到哪个地址 | **要和 NMC 的实际 IP 一致**（现在是 192.168.1.240） |
| `community = public` | SNMP 团体名 | **必须和 NMC 里设的一致**，否则连不上 |
| `snmp_version = v2c` | 协议版本 | 若 NMC 只开了 v3，这里要改成 `v3` 并加认证参数 |
| `mibs = ietf` | 用标准 MIB | 山特这类通用机型用 `ietf` 就够 |
| `pollfreq = 15` | 每 15 秒问一次 | **太频繁会增加 NMC 负担，太慢会漏事件** |
| `desc` | 描述，纯给人看 | — |

> 💡 **学习要点**：`driver` 决定了要填哪些字段。`snmp-ups` 要 `port`/`community`；
> USB 的 `usbhid-ups` 要 `port = auto`、可能要 `vendorid`/`productid`。
> 换驱动等于换一套参数，不能照抄。

### 3.2 `upsd.conf` —— 数据服务监听在哪

```ini
LISTEN 0.0.0.0 3493
```

- `0.0.0.0`：监听所有网卡，**允许局域网其他机器连接**
- `3493`：NUT 的标准端口（IANA 已注册）

> ⚠️ **安全提醒**：监听 `0.0.0.0` 意味着同网段任何机器都能连 3493。
> 虽然读取需要账号密码（在 `upsd.users`），但**能连和能读是两件事**。
> 若只有本机用，改成 `LISTEN 127.0.0.1 3493` 更安全。

### 3.3 `upsd.users` —— 谁能连、能干什么

`upsmon` 连 `upsd` 需要账号。本项目现有配置（`primary/upsd.users`）：

```ini
[upsmon]
    password = <强密码>
    upsmon primary
```

**只有监控账号，没有管理账号**——意味着不能远程执行 `upscmd`（电池测试、关蜂鸣器）。
若要这些功能，需另加一个 `[admin]`：

```ini
[upsmon]
    password = <强密码>
    upsmon primary

[admin]
    password = <另一个强密码>
    actions = SET
    instcmds = ALL
```

| 权限 | 含义 | 谁需要 |
|---|---|---|
| `upsmon primary` | 声明这是主监控，**有资格发 FSD** | 本项目的 upsmon |
| `upsmon secondary` | 从监控，只能被动接收 FSD | 若有多台机器接入 |
| `actions = SET` | 能改变量 | 管理员 |
| `instcmds = ALL` | 能执行即时命令（如电池测试、关机） | 管理员 |

> 💡 **`primary` / `secondary` 是 NUT 最容易被误解的概念**：
> 它们**不代表"谁管关机"**，只代表"谁有资格在电池耗尽时发 FSD 广播"。
> 本项目**不用 FSD**（见第四节），所以 `primary` 只是形式上的声明。

### 3.4 `upsmon.conf` —— 监控谁、出了事做什么

```ini
MONITOR c10ks@localhost 1 upsmon <强密码> primary
NOTIFYFLAG ONLINE  SYSLOG+EXEC
NOTIFYFLAG ONBATT  SYSLOG+EXEC
NOTIFYFLAG LOWBATT SYSLOG+EXEC
NOTIFYCMD /usr/sbin/upssched
SHUTDOWNCMD "/usr/local/bin/ups-shutdown"
HOSTSYNC 60
```

**这是本项目最关键的一个文件**，逐行拆解：

#### `MONITOR` 行

```
MONITOR  c10ks@localhost  1  upsmon  <密码>  primary
         └────┬───────┘  │  └──┬──┘        └──┬──┘
          UPS名@主机     供电数  账号          角色
```

| 字段 | 本项目取值 | 含义 |
|---|---|---|
| `c10ks@localhost` | — | 连本机的 upsd（因为驱动就在本机） |
| **`1`** | **1** | **这台 UPS 为几路电源供电**。有冗余电源的服务器可设 2 |
| `upsmon` | — | 用 `upsd.users` 里的哪个账号 |
| `primary` | — | 角色声明 |

> ⚠️ **`1` 这个数字很关键**：它表示"这台机器有 1 路电源接在这台 UPS 上"。
> 若设成 2 但实际只接了 1 路，NUT 会认为还有一路没断，**迟迟不触发关机**。

#### `NOTIFYFLAG` 行 —— 哪些事件要通知我

| 状态 | 含义 | 本项目是否处理 |
|---|---|---|
| `ONLINE` | 回到市电 | ✅ `SYSLOG+EXEC` |
| `ONBATT` | **转到电池（即断电）** | ✅ **最重要的一条** |
| `LOWBATT` | 电池快耗尽 | ✅ 触发紧急关机 |
| `FSD` | 收到强制关机广播 | ❌ 不用（见下） |
| `COMMOK`/`COMMBAD` | 通信恢复/中断 | 可选，建议加 |
| `REPLBATT` | 电池需要更换 | 可选，建议加 |

`SYSLOG+EXEC` 意思是：**写系统日志 + 执行 `NOTIFYCMD`**。

#### `NOTIFYCMD` 与 `SHUTDOWNCMD` 的区别 ★ 容易混

| 指令 | 何时执行 | 本项目指向 |
|---|---|---|
| `NOTIFYCMD` | **每次状态变化**都执行，带事件名参数 | `/usr/sbin/upssched`（转发给定时器） |
| `SHUTDOWNCMD` | **只在电池彻底耗尽**时执行一次 | `ups-shutdown`（紧急脚本） |

**理解这个区别是理解整套设计的关键**：

```
断电瞬间 → 状态变 ONBATT → NOTIFYCMD 执行 → upssched 开始计时 300 秒
                                              ↓ 300 秒内来电
                                            CANCEL（什么都不做）
                                              ↓ 300 秒后仍断电
                                            执行编排脚本（有序关机）
```

**所以 `NOTIFYCMD` 是"通知"，`SHUTDOWNCMD` 是"最后保命"。** 两者触发条件完全不同。

#### `HOSTSYNC 60`

从机等待主机的最长时间。本项目只有一台，实际不起作用，但写上无害。

### 3.5 `upssched.conf` —— 定时器规则

```ini
CMDSCRIPT /usr/bin/upssched-cmd
PIPEFN /run/nut/upssched.pipe
LOCKFN /run/nut/upssched.lock
AT ONBATT  * START-TIMER  orchestrate 300
AT ONLINE  * CANCEL-TIMER orchestrate
AT LOWBATT * START-TIMER  emergency   30
AT ONLINE  * CANCEL-TIMER emergency
```

**这四行就是整套方案的"心脏"**。

| 行 | 含义 |
|---|---|
| `CMDSCRIPT` | 定时到点后执行的脚本（本项目是 `upssched-cb.sh`） |
| `PIPEFN` | 内部通信管道文件，`upssched` 靠它接收事件 |
| `LOCKFN` | 锁文件，防止并发 |
| `AT ONBATT * START-TIMER orchestrate 300` | **断电时启动名为 `orchestrate` 的 300 秒计时器** |
| `AT ONLINE * CANCEL-TIMER orchestrate` | **来电时取消这个计时器** |

**关键理解：`upssched` 不认识"关机"，它只认"计时器名字"。**

真正决定做什么的，是 `CMDSCRIPT` 里按名字分支：

```bash
# upssched-cb.sh 的逻辑
case "$1" in
  orchestrate)  # 300 秒到点 → 有序关机
  emergency)    # 30 秒到点（低电量）→ 紧急关机
  *)            # 其他事件名 → 忽略
esac
```

> 💡 **这是最容易忽略的设计**：`upssched.conf` 只负责"何时叫"，`upssched-cb.sh` 负责"叫什么"。
> 想改等待时间，**只改 `upssched.conf` 里的 300**；想改做什么，**只改 `ups-orchestrated-shutdown`**。
> 两者解耦，互不影响。

### 3.6 四个文件的关系图

```
ups.conf        ──► 驱动怎么连 UPS（IP、community）
upsd.conf       ──► 数据服务监听在哪（端口）
upsd.users      ──► 谁能连、什么权限
upsmon.conf     ──► 监控谁、出事调谁
upssched.conf   ──► 等多久、到点执行谁
```

---

## 四、本项目为什么不用 FSD

这是 NUT 里最需要理解的一个**主动选择**。

### FSD 是什么

**FSD = Forced Shutdown（强制关机）**。机制是：

```
某台机器判断「电池快没了」
      ↓
执行 upsmon -c fsd
      ↓
upsd 向所有连接着的 upsmon 广播 FSD
      ↓
所有机器同时执行 SHUTDOWNCMD
```

**特点：所有机器"同时"关机。**

### 对 Ceph 集群为何致命

| 问题 | 后果 |
|---|---|
| **多个 MON 无序掉线** | 6 台 PVE 同时关，MON 够不够维持 quorum 全看运气；剩 1 个时 quorum 丢失 |
| **VM 的 IO 会 hang** | 前端还在跑的 VM 写入时，后端 OSD 已经没了，IO 卡死 |
| **OSD 被标记 out** | 触发 PG 重映射和数据迁移，来电后恢复极慢，甚至需要人工介入 |

**一句话：Ceph 需要"有序撤退"，FSD 是"集体跳崖"。**

### 本项目的做法

```
NUT 只负责「感知 + 通知」
        ↓
关机顺序完全由自己的脚本控制
        ↓
先停 VM → 验证集群健康 → 设 Ceph 标志 → 逐节点停机
```

**NUT 在这套方案里的职责被压缩到了最小**：读状态、发通知。
**它不做任何"决定"，所有决策都在你的脚本里。**

> 📖 详细原理见 README「核心设计：为什么不用 FSD」，依据 Proxmox 官方文档
> `pveceph.adoc` 的「Shutdown PVE + Ceph HCI cluster」章节。

---

## 五、状态与变量：NUT 的"语言"

### 5.1 `ups.status` —— 最重要的一个变量

用空格分隔的**多个标志**，可能同时出现：

| 标志 | 含义 | 本项目关注度 |
|---|---|---|
| `OL` | On Line，市电正常 | ★★★ |
| `OB` | On Battery，电池供电 | ★★★ **断电就是它** |
| `LB` | Low Battery，电量低 | ★★★ |
| `HB` | High Battery | 低 |
| `RB` | Replace Battery，需换电池 | ★★ |
| `CHRG` | 正在充电 | 低 |
| `DISCHRG` | 正在放电 | 低 |
| `BYPASS` | 旁路供电 | ★★ 异常信号 |
| `ALARM` | 有告警 | ★★ |
| `OFF` | 已关输出 | ★★ |
| `FSD` | 收到强制关机 | 本项目不用 |
| `CAL` | 校准/自检中 | 低 |

**实际值可能是 `OL CHRG`（市电正常且充电中）或 `OB DISCHRG`（放电中）**——**要用包含判断，不能等值比较**：

```bash
# ✗ 错误：值可能是 "OB DISCHRG"，等值比较会漏
if [ "$status" = "OB" ]; then ...

# ✓ 正确：用包含
case "$status" in *OB*) echo "断电了" ;; esac
```

**本项目脚本里所有判断都用 `*OB*` 这种模式**，就是这个原因。

### 5.2 常用变量速查

```bash
upsc c10ks@localhost
```

| 变量 | 示例 | 用途 |
|---|---|---|
| `ups.status` | `OL` | 总状态 |
| `battery.charge` | `100` | 电量百分比 |
| `battery.runtime` | `5220` | **剩余续航（秒）** |
| `battery.voltage` | `192.0` | 电池组电压 |
| `ups.load` | `21` | **负载百分比** |
| `input.voltage` | `210.0` | 输入电压 |
| `output.voltage` | `220.0` | 输出电压 |
| `ups.mfr` / `ups.model` | `SANTAK` / `C10KS` | 厂商型号 |
| `driver.version` | `2.8.x` | 驱动版本 |
| `ups.temperature` | `28.5` | 温度（部分机型有） |

> 💡 **`battery.runtime` 是本项目最该关注的值**。
> 它直接告诉你"还能撑多久"，比按容量估算准确得多。
> 建议部署后立即读一次做基准，之后每月电池测试后对比。

### 5.3 列出所有变量

```bash
upsc c10ks@localhost -l        # 简要
upsc c10ks@localhost 2>/dev/null | sort   # 全部（按字母序）
```

**不同机型提供的变量数量差别很大**——有的 30 个，有的 100+。
山特这类走 RFC1628 的，会有标准集；私有 OID 可能多出一些。

---

## 六、通知机制：从事件到脚本

### 6.1 upsmon 的六种通知

`upsmon` 在状态变化时，会通知以下事件（**注意这是"事件名"，不是"状态"**）：

| 事件 | 触发时机 |
|---|---|
| `ONLINE` | 从其他状态回到 OL |
| `ONBATT` | 从 OL 变为 OB |
| `LOWBATT` | 出现 LB 标志 |
| `FSD` | 收到 FSD 广播 |
| `COMMOK` / `COMMBAD` | 与 upsd 的通信恢复/中断 |
| `REPLBATT` | 出现 RB 标志 |
| `SHUTDOWN` | 正在执行 SHUTDOWNCMD |

### 6.2 事件的传递链

```
upsmon 检测到状态变化
    ↓
执行 NOTIFYCMD，把事件名作为第一个参数传过去
    ↓
/usr/sbin/upssched 收到（"ONBATT"）
    ↓
查 upssched.conf：ONBATT 该干什么？→ 启动 orchestrate 计时器
    ↓
（300 秒后）
    ↓
执行 CMDSCRIPT，把计时器名传过去
    ↓
upssched-cb.sh 收到（"orchestrate"）→ 调用编排脚本
```

**理解这条链，排错时就知道查哪一环**：

| 现象 | 可能断在哪 |
|---|---|
| 断电 5 分钟了脚本没跑 | `upssched.conf` 的 AT 规则？301 秒才到？ |
| 脚本跑了但没关机 | `upssched-cb.sh` 的分支写错？ |
| 完全没通知 | `upsmon.conf` 的 NOTIFYFLAG 漏了 ONBATT？ |

### 6.3 手动测试通知链

不用真断电，可以手工模拟：

```bash
# 模拟 ONBATT 事件，直接调 upssched
/usr/sbin/upssched -c "ONBATT"

# 观察 upssched 是否启动了计时器
tail -f /var/log/syslog | grep upssched

# 也可以直接测 CMDSCRIPT（跳过计时）
/usr/bin/upssched-cb orchestrate
```

> ⚠️ **后者会真的触发关机脚本**。请配合 `UPS_DRYRUN=1` 使用。

---

## 七、常用命令

### 7.1 读状态

```bash
upsc c10ks@localhost              # 全部变量
upsc c10ks@localhost ups.status   # 只读一个
upsc c10ks@localhost ups.status ups.load battery.charge   # 读多个
upsc -l                           # 列出所有 UPS
```

### 7.2 控制

```bash
# 列出支持的命令
upscmd -l c10ks@localhost

# 常用即时命令（需要 admin 权限的账号）
upscmd -u admin -p <密码> c10ks@localhost test.battery.start.quick
upscmd -u admin -p <密码> c10ks@localhost test.battery.stop
upscmd -u admin -p <密码> c10ks@localhost beeper.disable

# 改变量（如低电量阈值）
upsrw -s battery.charge.low=30 -u admin -p <密码> c10ks@localhost
upsrw c10ks@localhost              # 列出可写变量
```

> ⚠️ **`upscmd` 的可用命令取决于驱动**。`snmp-ups` 支持的命令比 `usbhid-ups` 少，
> 部分功能要在 NMC 的 Web 界面上做。

### 7.3 服务管理

```bash
systemctl status nut-server nut-monitor          # 看状态
systemctl restart nut-driver@c10ks                # 重启单个驱动
systemctl list-units 'nut-*'                      # 列出所有 NUT 单元

# 排查驱动问题（最有用）
sudo upsdrvctl -D start c10ks                     # 调试模式启动，看详细日志
```

### 7.4 自检常见问题

| 症状 | 检查命令 | 常见原因 |
|---|---|---|
| `upsc` 报 `Data stale` | `systemctl status nut-driver@c10ks` | 驱动挂了 |
| `upsc` 报 `Connection refused` | `systemctl status nut-server` | `upsd` 没起 |
| `upsc` 报 `Access denied` | 看 `upsd.users` | 账号密码不对 |
| 读不到值但驱动在跑 | `upsdrvctl -D start c10ks` | 多半是 `ups.conf` 的 port/community 错 |

---

## 八、NUT 不管的事（本项目要自己做的）

理解了 NUT 的能力边界，就知道哪些必须自己写：

| 事情 | NUT 能做吗 | 本项目的做法 |
|---|---|---|
| 读 UPS 状态 | ✅ | 用 `upsc` |
| 状态变化时通知 | ✅ | `upsmon` + `NOTIFYCMD` |
| 延迟 N 秒再动作 | ✅ | `upssched` |
| 电池耗尽时关本机 | ✅ | `SHUTDOWNCMD` |
| **有序关闭多台远程服务器** | ❌ | 自己的编排脚本 |
| **感知 Ceph 集群健康** | ❌ | 脚本里 `ceph -s` |
| **设置 Ceph 维护标志** | ❌ | 脚本里 `ceph osd set` |
| **关 UPS 总输出** | 部分 | 用 `snmpset` 直连 NMC |
| **推送企业微信告警** | ❌ | 自己的 `ups-notify.sh` |
| **记录每步耗时** | ❌ | 自己的 `ups-state.sh` |

**一句话：NUT 负责"感知 + 定时 + 关自己"，剩下的都是你的脚本。**

这也解释了为什么本项目的脚本有 1800 行——**NUT 只提供了 20%，剩下 80% 是 Ceph 场景特有的逻辑**。

---

## 九、学习路径建议

按这个顺序看，每一步都动手验证一次：

| 顺序 | 做什么 | 验证方法 |
|---|---|---|
| 1 | 装 NUT，配 `ups.conf` | `upsc c10ks@localhost ups.status` 能读出 OL |
| 2 | 读一遍 `upsc` 的全部输出 | 认清每个变量的含义 |
| 3 | 看 `upsd.users` 与 `MONITOR` 行 | 手动 `upsc` 换账号测试权限 |
| 4 | 理解 `NOTIFYCMD` vs `SHUTDOWNCMD` | 用 `echo` 替换 NOTIFYCMD 观察触发时机 |
| 5 | 单独测 `upssched` | 手动构造 ONBATT，看计时器 |
| 6 | 测 `CMDSCRIPT` | `UPS_DRYRUN=1` 跑一遍 |
| 7 | 整套演练 | 拔市电，观察全过程 |

**不建议一上来就啃官方手册**——先按上面 7 步跑通，遇到具体问题时再查手册，效率高得多。

---

## 十、参考资料

| 内容 | 地址 |
|---|---|
| 官网 | <https://networkupstools.org> |
| 用户手册（查配置语法） | <https://networkupstools.org/docs/user-manual.chunked> |
| 支持设备库（查你的 UPS 用哪个驱动） | <https://networkupstools.org/ddl/> |
| 源码 | <https://github.com/networkupstools/nut> |
| NMC-G2 手册（本项目资料） | `D:/Git/Work/OPS/机房/UPS/监控卡/山特NMC-G2使用手册.pdf` |
| C10KS 手册 | `D:/Git/Work/OPS/机房/UPS/C10K/城堡G7系列C6-20K-UPS使用手册.pdf` |

> **版本说明**：NUT 最新为 v2.8.5（2026-04）。
> 但 **`apt install` 装的是发行版打包版，通常落后几个小版本**。
> 查配置语法两者基本一致；看到某个新特性时，先用 `upsc` 或 `nut-scanner -v` 确认本机版本。
