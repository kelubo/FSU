#!/bin/bash
# ============================================================
# UPS 编排 · SNMP 连通性诊断
# ------------------------------------------------------------
# 在编排主机（树莓派）上运行，逐项排查"为什么读不到 UPS"。
#
# 背景：NMC 的 SNMP 打开但未设 community 时，端口不会回应任何请求。
#       表面上死寂，实际是配置未完成——这个脚本能把这种状态
#       和其他故障（网络不通、白名单拦截、community 错）区分开。
#
# 用法：
#   ups-snmp-check.sh                     用 /etc/ups-orchestrator.conf
#   ups-snmp-check.sh 192.168.1.240 private 手动指定
# ============================================================

set -u

CONFIG_FILE="${UPS_ORCHESTRATOR_CONF:-/etc/ups-orchestrator.conf}"

NMC_IP=""
SNMP_RW_COMMUNITY=""
UPS_NAME="c10ks@localhost"

if [ -r "$CONFIG_FILE" ]; then
  # shellcheck disable=SC1090
  . "$CONFIG_FILE"
fi

# 允许命令行覆盖
NMC_IP="${1:-$NMC_IP}"
COMMUNITY="${2:-$SNMP_RW_COMMUNITY}"

# 颜色（非终端时自动关闭）
if [ -t 1 ]; then
  G=$'\033[32m'; R=$'\033[31m'; Y=$'\033[33m'; B=$'\033[36m'; N=$'\033[0m'
else
  G=""; R=""; Y=""; B=""; N=""
fi

ok(){   echo "  ${G}✓${N} $*"; }
bad(){  echo "  ${R}✗${N} $*"; }
warn(){ echo "  ${Y}!${N} $*"; }
info(){ echo "    $*"; }
hdr(){  echo; echo "${B}【$*】${N}"; }

FAIL=0
pass(){ :; }
fail(){ FAIL=$((FAIL+1)); }

echo "============================================================"
echo " UPS SNMP 连通性诊断"
echo " 目标：${NMC_IP:-<未配置>}"
echo " 时间：$(date '+%F %T')"
echo "============================================================"

if [ -z "$NMC_IP" ]; then
  bad "未指定 NMC IP（配置文件 $CONFIG_FILE 的 NMC_IP 为空）"
  echo
  echo "用法：$0 <NMC_IP> [community]"
  exit 2
fi

# ------------------------------------------------------------
hdr "1. 基础网络连通"

# 注意：很多设备（含 NMC）默认不响应 ICMP，但 TCP/UDP 是通的。
# 所以不能因为 ping 失败就下结论，必须用 TCP 端口做交叉验证。
PING_OK=0
TCP_OK=0

if ping -c 2 -W 2 "$NMC_IP" >/dev/null 2>&1; then
  PING_OK=1
  rtt=$(ping -c 2 -W 2 "$NMC_IP" 2>/dev/null | awk -F'/' '/rtt|round-trip/{print $5" ms"}')
  ok "ICMP 可达${rtt:+（$rtt）}"
else
  warn "ICMP 无响应（很多设备默认禁 ping，不一定是故障）"
fi

# 用 443/TCP 判断设备是否真的在线——比 ping 可靠
http_code=$(curl -k -s -o /dev/null -m 5 -w "%{http_code}" "https://$NMC_IP/" 2>/dev/null)
if echo "$http_code" | grep -qE '^(200|301|302|304|400|401|403|404)$'; then
  TCP_OK=1
  ok "HTTPS(443) 有响应（HTTP $http_code）—— 设备在线"
elif [ -n "$http_code" ] && [ "$http_code" != "000" ]; then
  TCP_OK=1
  ok "HTTPS(443) 有响应（HTTP $http_code）"
else
  bad "HTTPS(443) 也无响应 —— 设备可能真的不在线"
fi

if [ "$PING_OK" -eq 0 ] && [ "$TCP_OK" -eq 0 ]; then
  info "检查：网线、IP 网段、交换机 VLAN、防火墙"
  fail
  echo
  echo "${R}诊断中止：设备不可达时后续检查无意义${N}"
  exit 1
fi

if [ "$PING_OK" -eq 0 ] && [ "$TCP_OK" -eq 1 ]; then
  info "→ 设备在线，只是禁了 ICMP。这属正常，继续往下测。"
fi

# ------------------------------------------------------------
hdr "2. SNMP 端口（UDP 161）"

if ! command -v snmpget >/dev/null 2>&1; then
  bad "未安装 net-snmp 工具"
  info "Debian/Ubuntu:  sudo apt install snmp"
  info "RHEL/CentOS:    sudo dnf install net-snmp-utils"
  fail
  SKIP_SNMP=1
else
  ok "net-snmp 已安装：$(snmpget --version 2>&1 | head -1)"
  SKIP_SNMP=0
fi

# 用 nc 探测 UDP（nc -zu 不可靠，改用实际 SNMP 请求判断）
if [ "${SKIP_SNMP:-0}" -eq 0 ]; then
  if [ -z "$COMMUNITY" ]; then
    bad "未设置 community（配置文件 SNMP_RW_COMMUNITY 为空）"
    info "NMC 打开 SNMP 但未设 community 时，端口不会回应任何请求"
    info "→ 请登录 https://$NMC_IP 的网络/SNMP 设置中填写 community"
    fail
  else
    info "使用 community：$(echo "$COMMUNITY" | sed 's/./*/g')（已隐藏）"

    # RFC1628 的 upsOutputSource（1.3.6.1.2.1.33.1.4.1.0），最基础的只读 OID
    RESULT=$(snmpget -v2c -c "$COMMUNITY" -t 3 -r 1 -Oqv "$NMC_IP" \
             1.3.6.1.2.1.33.1.4.1.0 2>&1)
    RC=$?

    if [ $RC -eq 0 ] && [ -n "$RESULT" ]; then
      ok "SNMP 读取成功：upsOutputSource = $RESULT"
      info "（3=市电正常，5=电池供电）"
    else
      case "$RC" in
        1) bad "超时无响应"
           info "可能原因（按概率排序）："
           info "  ① community 不正确"
           info "  ② NMC 的 SNMP 访问控制里没有放行本机 IP（$(hostname -I 2>/dev/null | awk '{print $1}')）"
           info "  ③ NMC 只启用了 SNMPv3，未开 v2c"
           info "  ④ SNMP 服务实际未保存生效" ;;
        2) bad "community 错误（Timeout within Timeout）" ;;
        *) bad "读取失败（返回码 $RC）：$RESULT" ;;
      esac
      fail
    fi
  fi
fi

# ------------------------------------------------------------
hdr "3. RFC1628 关键 OID"

if [ "${SKIP_SNMP:-0}" -eq 0 ] && [ -n "$COMMUNITY" ]; then
  # 编排与面板真正依赖的字段
  declare -a OIDS=(
    "1.3.6.1.2.1.33.1.1.2.0|upsIdentModel|型号"
    "1.3.6.1.2.1.33.1.2.1.0|upsBatteryStatus|电池状态(2=正常)"
    "1.3.6.1.2.1.33.1.2.3.0|upsBatteryCharge|电量%"
    "1.3.6.1.2.1.33.1.2.4.0|upsBatteryRuntime|剩余续航(秒)"
    "1.3.6.1.2.1.33.1.3.3.1.2.1|upsInputVoltage|输入电压"
    "1.3.6.1.2.1.33.1.3.4.1.2.1|upsOutputVoltage|输出电压"
    "1.3.6.1.2.1.33.1.4.4.1.5.1|upsOutputPercentLoad|负载%"
    "1.3.6.1.2.1.33.1.4.1.0|upsOutputSource|输出源"
  )
  read_ok=0
  for entry in "${OIDS[@]}"; do
    oid="${entry%%|*}"
    rest="${entry#*|}"
    name="${rest%%|*}"
    label="${rest##*|}"
    v=$(snmpget -v2c -c "$COMMUNITY" -t 2 -r 1 -Oqv "$NMC_IP" "$oid" 2>/dev/null | tr -d '"')
    if [ -n "$v" ] && ! echo "$v" | grep -qiE "no such|timeout"; then
      printf "    %-22s %-18s %s\n" "$label" "$name" "$v"
      read_ok=$((read_ok+1))
    else
      printf "    %-22s %-18s ${Y}读取失败${N}\n" "$label" "$name"
    fi
  done
  echo
  if [ "$read_ok" -ge 6 ]; then
    ok "关键字段读取 $read_ok/${#OIDS[@]} —— 编排所需数据基本齐备"
  elif [ "$read_ok" -gt 0 ]; then
    warn "仅读取 $read_ok/${#OIDS[@]} —— 部分机型 MIB 实现不同，不影响主流程"
  else
    bad "全部读取失败 —— 说明第 2 步的问题仍未解决"
    fail
  fi
else
  warn "跳过（community 未配置或工具缺失）"
fi

# ------------------------------------------------------------
hdr "4. 写权限（关 UPS 输出需要）"

if [ "${SKIP_SNMP:-0}" -eq 0 ] && [ -n "$COMMUNITY" ]; then
  # 用 setupOID（.1.3.6.1.4.1.534.1.9.0，山特私有）确认可写方法
  info "本方案通过 NMC 私有 OID 预约关输出，需要读写权限的 community。"
  info "只读 community 能读到状态，但无法关输出。"
  echo
  info "实测方式（会真的关输出，谨慎）："
  info "  snmpset -v2c -c \$COMMUNITY $NMC_IP <关输出OID> i 1"
  info "建议等演练通过后再测写权限。"
else
  warn "跳过"
fi

# ------------------------------------------------------------
hdr "5. NUT 服务（本机）"

if command -v upsc >/dev/null 2>&1; then
  if upsc "$UPS_NAME" >/dev/null 2>&1; then
    ok "NUT 能连上 $UPS_NAME"
    upsc "$UPS_NAME" 2>/dev/null | grep -E "ups\.(status|load|battery\.charge|battery\.runtime)" | sed 's/^/      /'
  else
    bad "NUT 无法读取 $UPS_NAME"
    info "检查：systemctl status nut-server；/etc/nut/ups.conf 里的 driver 与 port"
  fi
else
  warn "未安装 NUT（nut-client）。编排主机就位后再装"
fi

# ------------------------------------------------------------
echo
echo "============================================================"
if [ "$FAIL" -eq 0 ]; then
  echo " ${G}诊断完成：未发现问题${N}"
  echo " 下一步可进行演练：UPS_DRYRUN=1 ups-orchestrated-shutdown"
else
  echo " ${R}诊断完成：$FAIL 项需要处理${N}"
  echo " 按上面 ✗ 的提示逐项解决后重跑"
fi
echo "============================================================"

exit $([ "$FAIL" -eq 0 ] && echo 0 || echo 1)
