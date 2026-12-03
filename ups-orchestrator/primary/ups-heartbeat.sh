#!/bin/bash
# ============================================================
# UPS 编排 · 心跳与健康检查
# ------------------------------------------------------------
# 由 systemd timer 每日执行一次（建议早上 8:00）。
#
# 作用：告警系统最大的缺陷是"沉默即正常"——真的挂了也是沉默。
#       每天发一条"我还活着"，才能发现"系统没声了"本身就是故障。
#
# 检查项：
#   1. NMC 可达性（SNMP 能读到状态）
#   2. UPS 状态（是否在市电供电、电量是否正常）
#   3. 电池健康（若有上次测试结果）
#   4. 编排脚本与配置是否齐全
#   5. 积压的告警是否已补发
# ============================================================

set -u

CONFIG_FILE="${UPS_ORCHESTRATOR_CONF:-/etc/ups-orchestrator.conf}"

# 默认值
LOG=/var/log/ups-shutdown.log
UPS_NAME="c10ks@localhost"
NMC_IP=""
NOTIFY_LIB="${UPS_NOTIFY_LIB:-/usr/local/bin/ups-notify.sh}"

if [ -r "$CONFIG_FILE" ]; then
  # shellcheck disable=SC1090
  . "$CONFIG_FILE"
fi

log(){
  mkdir -p "$(dirname "$LOG")" 2>/dev/null
  echo "$(date '+%F %T') [heartbeat] $*" >> "$LOG" 2>/dev/null
  logger -t ups-hb "$*" 2>/dev/null
  return 0
}

# 告警模块
if [ -r "$NOTIFY_LIB" ]; then
  # shellcheck disable=SC1090
  . "$NOTIFY_LIB"
else
  echo "警告：未找到告警模块 $NOTIFY_LIB，无法发送心跳" >&2
  exit 1
fi

# ---------- 逐项检查 ----------
problems=()
details=()

# 1) NMC 可达 + 能读到状态
ups_status=$(upsc "$UPS_NAME" ups.status 2>/dev/null || echo "")
if [ -z "$ups_status" ]; then
  problems+=("NMC 不可达或 NUT 未运行：读不到 ups.status")
  details+=("UPS 状态：读取失败")
else
  details+=("UPS 状态：$ups_status")
fi

# 2) 电量与续航
charge=$(upsc "$UPS_NAME" battery.charge 2>/dev/null || echo "")
runtime=$(upsc "$UPS_NAME" battery.runtime 2>/dev/null || echo "")
load=$(upsc "$UPS_NAME" ups.load 2>/dev/null || echo "")
[ -n "$charge" ] && details+=("电量：${charge}%")
[ -n "$load" ]   && details+=("负载：${load}%")
if [ -n "$runtime" ]; then
  details+=("剩余续航：$((runtime / 60)) 分钟")
  # 续航低于阈值视为异常（说明电池衰减或负载异常升高）
  if [ "$runtime" -lt 900 ]; then   # 15 分钟
    problems+=("剩余续航仅 $((runtime/60)) 分钟，低于 15 分钟警戒线")
  fi
fi

# 3) 市电是否正常
case "$ups_status" in
  *OB*) problems+=("UPS 当前处于市电中断（OB）状态") ;;
  *LB*) problems+=("电池低电量（LB）") ;;
  *ALARM*|*RB*) problems+=("UPS 报警：$ups_status") ;;
esac

# 4) 关键文件是否齐全
for f in /usr/local/bin/ups-orchestrated-shutdown \
         /usr/local/bin/ups-state.sh \
         /etc/ups-orchestrator.conf; do
  [ -r "$f" ] || problems+=("缺少文件：$f")
done

# 5) 补发积压告警
notify_flush >/dev/null 2>&1
spool_cnt=$(ls -1 "${NOTIFY_SPOOL:-/var/lib/ups-notify/spool}"/*.json 2>/dev/null | wc -l)
[ "$spool_cnt" -gt 0 ] && problems+=("仍有 $spool_cnt 条告警未能送达（已积压）")

# ---------- 汇总发送 ----------
details+=("主机：$(hostname)")
details+=("时间：$(date '+%F %T')")
body=$(printf '%s\n' "${details[@]}")

if [ ${#problems[@]} -gt 0 ]; then
  prob_text=$(printf '  - %s\n' "${problems[@]}")
  notify_event NOTIFY_ON_HEARTBEAT warn "⚠️ 日常检查发现问题" \
    "${prob_text}
---
${body}"
  log "发现 ${#problems[@]} 个问题"
  exit 0
fi

notify_event NOTIFY_ON_HEARTBEAT info "✅ 每日心跳：系统正常" \
  "UPS 编排系统运行正常。
---
${body}"
log "正常"
exit 0
