#!/bin/bash
# ============================================================
# UPS 编排 · 一键部署
# ------------------------------------------------------------
# 在一台干净的 Ubuntu / Debian / Raspberry Pi OS 上部署全部组件。
#
# 设计要点
#   · NMC IP 只从 ups-orchestrator.conf 读一处，自动注入 ups.conf
#     （改 IP 只需改主配置，再跑一次本脚本）
#   · 幂等：重复运行安全，不会覆盖已有配置（除非加 --force-conf）
#   · 默认交互确认，--yes 全自动
#
# 用法：
#   sudo ./ups-deploy.sh                    # 部署 + 交互确认
#   sudo ./ups-deploy.sh --check            # 只检查环境，不安装
#   sudo ./ups-deploy.sh --yes              # 全自动
#   sudo ./ups-deploy.sh --hostname fsu-orch01   # 顺带设置主机名
# ============================================================

set -u

# ---------- 路径 ----------
SRC_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
if [ -d "$SRC_DIR/primary" ]; then
  SRC="$SRC_DIR/primary"
else
  SRC="$SRC_DIR"
fi

BIN_DIR=/usr/local/bin
ETC_DIR=/etc
NUT_DIR=/etc/nut
DATA_DIR=/var/lib/ups-orchestrator
SECRET_DIR=/etc/ups-secrets

CONF_MAIN="$ETC_DIR/ups-orchestrator.conf"
CONF_NOTIFY="$ETC_DIR/ups-notify.conf"

# ---------- 参数 ----------
ASSUME_YES=0
CHECK_ONLY=0
FORCE_CONF=0
NEW_HOSTNAME=""

while [ $# -gt 0 ]; do
  case "$1" in
    --yes|-y)          ASSUME_YES=1 ;;
    --check)           CHECK_ONLY=1 ;;
    --force-conf)      FORCE_CONF=1 ;;
    --hostname)        shift; NEW_HOSTNAME="${1:-}" ;;
    --hostname=*)      NEW_HOSTNAME="${1#--hostname=}" ;;
    -h|--help)         sed -n '2,22p' "$0" | sed 's/^# \{0,1\}//'; exit 0 ;;
    *) echo "未知参数：$1" >&2; exit 2 ;;
  esac
  shift
done

if [ -t 1 ]; then
  G=$'\033[32m'; R=$'\033[31m'; Y=$'\033[33m'; B=$'\033[36m'; D=$'\033[2m'; N=$'\033[0m'
else
  G=""; R=""; Y=""; B=""; D=""; N=""
fi
ok(){   echo "  ${G}✓${N} $*"; }
bad(){  echo "  ${R}✗${N} $*"; }
warn(){ echo "  ${Y}!${N} $*"; }
info(){ echo "    ${D}$*${N}"; }
hdr(){  echo; echo "${B}【$*】${N}"; }

FAIL=0
die(){ echo; echo "${R}$*${N}" >&2; exit 1; }

confirm(){
  [ "$ASSUME_YES" -eq 1 ] && return 0
  printf "    %s [y/N] " "$1"
  read -r ans </dev/tty 2>/dev/null || ans="n"
  case "$ans" in y|Y|yes|YES) return 0 ;; *) return 1 ;; esac
}

if [ "$CHECK_ONLY" -eq 0 ] && [ "$(id -u)" -ne 0 ]; then
  die "需要 root 权限：sudo $0"
fi

echo "============================================================"
echo " UPS 编排 · 部署"
echo " 源码：$SRC"
echo " 主机：$(hostname)  $(uname -m)"
[ -r /etc/os-release ] && echo " 系统：$(. /etc/os-release; echo "$PRETTY_NAME")"
echo "============================================================"

# ============================================================
# 0. 前置检查
# ============================================================
hdr "0. 前置检查"

[ -r "$SRC/ups-orchestrated-shutdown" ] || die "找不到源码目录（缺 ups-orchestrated-shutdown）。请从仓库 primary/ 目录运行本脚本。"
ok "源码目录可用"

for f in ups-orchestrator.conf ups-notify.conf ups.conf upsd.conf upsd.users upsmon.conf upssched.conf \
         ups-orchestrated-shutdown ups-emergency-shutdown ups-shutdown upssched-cmd ups-notify.sh \
         ups-state.sh ups-heartbeat.sh ups-inventory.py; do
  [ -r "$SRC/$f" ] || { bad "缺少文件：$f"; FAIL=$((FAIL+1)); }
done
[ "$FAIL" -eq 0 ] && ok "全部源文件齐备"

# 主机名
if [ -n "$NEW_HOSTNAME" ]; then
  info "将把主机名设为：$NEW_HOSTNAME"
fi

# ============================================================
# 1. 安装依赖
# ============================================================
hdr "1. 安装系统依赖"

PKGS="nut-client nut-server nut-snmp snmp curl python3"
MISSING=""
for p in $PKGS; do
  dpkg -s "$p" >/dev/null 2>&1 || MISSING="$MISSING $p"
done

if [ -z "$MISSING" ]; then
  ok "依赖已全部安装"
elif [ "$CHECK_ONLY" -eq 1 ]; then
  warn "缺少：$MISSING"
  info "安装命令：sudo apt install -y$MISSING"
else
  info "缺少：$MISSING"
  if confirm "现在安装？"; then
    apt-get update -qq || warn "apt update 有警告，继续"
    # shellcheck disable=SC2086
    DEBIAN_FRONTEND=noninteractive apt-get install -y $MISSING \
      || die "依赖安装失败，请检查网络或软件源"
    ok "依赖安装完成"
  else
    warn "跳过安装，后续步骤可能失败"
  fi
fi

if [ "$CHECK_ONLY" -eq 1 ]; then
  echo
  echo "${B}检查模式结束（未做任何修改）${N}"
  exit $([ "$FAIL" -eq 0 ] && echo 0 || echo 1)
fi

# ============================================================
# 2. 主机名
# ============================================================
hdr "2. 主机名"

if [ -n "$NEW_HOSTNAME" ]; then
  cur=$(hostname)
  if [ "$cur" = "$NEW_HOSTNAME" ]; then
    ok "已是 $NEW_HOSTNAME"
  else
    if confirm "把主机名从 $cur 改为 $NEW_HOSTNAME？"; then
      hostnamectl set-hostname "$NEW_HOSTNAME" 2>/dev/null || hostname "$NEW_HOSTNAME"
      if grep -qE '^127\.0\.1\.1' /etc/hosts; then
        sed -i "s/^127\.0\.1\.1.*/127.0.1.1\t$NEW_HOSTNAME/" /etc/hosts
      else
        printf '127.0.1.1\t%s\n' "$NEW_HOSTNAME" >> /etc/hosts
      fi
      ok "主机名已设为 $NEW_HOSTNAME（重新登录后提示符会变）"
    fi
  fi
else
  info "当前：$(hostname)（未指定 --hostname，保持不变）"
fi

# ============================================================
# 3. 主配置
# ============================================================
hdr "3. 主配置 $CONF_MAIN"

if [ -f "$CONF_MAIN" ] && [ "$FORCE_CONF" -eq 0 ]; then
  ok "已存在，保留（加 --force-conf 可覆盖）"
  . "$CONF_MAIN"
else
  cp "$SRC/ups-orchestrator.conf" "$CONF_MAIN"
  chown root:root "$CONF_MAIN"; chmod 600 "$CONF_MAIN"
  ok "已部署模板"
  warn "需要编辑此文件填写 NMC_IP 与 SNMP_RW_COMMUNITY"
  . "$CONF_MAIN"
fi

# 校验关键项
if [ -z "${NMC_IP:-}" ] || [ "$NMC_IP" = "192.168.1.20" ]; then
  warn "NMC_IP 未填写或仍是示例值：${NMC_IP:-<空>}"
fi
case "${SNMP_RW_COMMUNITY:-}" in
  ""|"请改成一个强口令")
    warn "SNMP_RW_COMMUNITY 未填写（NMC 里也需设置同样的口令）" ;;
esac

info "NMC_IP = ${NMC_IP:-<空>}"
info "UPS 名称 = ${UPS_NAME:-c10ks@localhost}"

# ============================================================
# 4. 生成 NUT 配置（NMC IP 从这里注入）
# ============================================================
hdr "4. NUT 配置 $NUT_DIR"

mkdir -p "$NUT_DIR"

UPS_SEC="${UPS_NAME%@*}"          # c10ks@localhost → c10ks
NMC_PORT="${NMC_IP:-<NMC_IP>}"
# ups.conf 只需只读团体名；旧配置只有 SNMP_RW_COMMUNITY 时兼容沿用
COMMUNITY="${SNMP_RO_COMMUNITY:-${SNMP_RW_COMMUNITY:-<community>}}"

# --- ups.conf：从模板生成，替换 port 与 community ---
if [ -f "$NUT_DIR/ups.conf" ] && [ "$FORCE_CONF" -eq 0 ]; then
  ok "ups.conf 已存在，保留"
  # 但仍检查 port 是否与主配置一致
  cur_port=$(awk -F'=' '/^[[:space:]]*port[[:space:]]*=/{gsub(/[[:space:]]/,"",$2); print $2; exit}' "$NUT_DIR/ups.conf")
  if [ -n "$cur_port" ] && [ "$cur_port" != "$NMC_PORT" ]; then
    warn "ups.conf 的 port=$cur_port 与主配置 NMC_IP=$NMC_PORT 不一致！"
    if confirm "自动同步为 $NMC_PORT？"; then
      sed -i "s|^\([[:space:]]*port[[:space:]]*=\).*|\1 $NMC_PORT|" "$NUT_DIR/ups.conf"
      ok "已同步"
    fi
  fi
else
  sed -e "s|<NMC_IP>|$NMC_PORT|" -e "s|community = public|community = $COMMUNITY|" \
      "$SRC/ups.conf" > "$NUT_DIR/ups.conf"
  chmod 640 "$NUT_DIR/ups.conf"; chown root:nut "$NUT_DIR/ups.conf" 2>/dev/null || true
  ok "ups.conf 已生成（port=$NMC_PORT）"
fi

# --- upsd.conf ---
if [ -f "$NUT_DIR/upsd.conf" ] && [ "$FORCE_CONF" -eq 0 ]; then
  ok "upsd.conf 已存在，保留"
else
  cp "$SRC/upsd.conf" "$NUT_DIR/upsd.conf"
  ok "upsd.conf 已部署（LISTEN 0.0.0.0 3493）"
  warn "只读访问 NUT 默认免认证，若不需要外部访问请改成 127.0.0.1"
fi

# --- upsd.users：生成随机密码 ---
MON_PASS=""
if [ -f "$NUT_DIR/upsd.users" ] && [ "$FORCE_CONF" -eq 0 ]; then
  ok "upsd.users 已存在，保留"
  MON_PASS=$(awk -F'=' '/^[[:space:]]*password[[:space:]]*=/{gsub(/^[[:space:]]+|[[:space:]]+$/,"",$2); gsub(/"/,"",$2); print $2; exit}' "$NUT_DIR/upsd.users")
else
  MON_PASS=$(head -c 18 /dev/urandom | base64 | tr -d '/+=' | head -c 20)
  cat > "$NUT_DIR/upsd.users" <<EOC
# 由 ups-deploy.sh 生成
# 修改后必须重启 upsd：systemctl restart nut-server

[upsmon]
    password = "$MON_PASS"
    upsmon primary

[admin]
    password = "$(head -c 18 /dev/urandom | base64 | tr -d '/+=' | head -c 20)"
    actions = SET
    instcmds = ALL
EOC
  chmod 640 "$NUT_DIR/upsd.users"; chown root:nut "$NUT_DIR/upsd.users" 2>/dev/null || true
  ok "upsd.users 已生成（密码随机）"
  info "监控密码：$MON_PASS"
  info "（已写入 $NUT_DIR/upsd.users，upsmon 会自动读取）"
fi

# --- upsmon.conf：注入密码 ---
if [ -f "$NUT_DIR/upsmon.conf" ] && [ "$FORCE_CONF" -eq 0 ]; then
  ok "upsmon.conf 已存在，保留"
else
  sed "s|<强密码>|$MON_PASS|" "$SRC/upsmon.conf" > "$NUT_DIR/upsmon.conf"
  chmod 640 "$NUT_DIR/upsmon.conf"; chown root:nut "$NUT_DIR/upsmon.conf" 2>/dev/null || true
  ok "upsmon.conf 已生成"
fi

# --- upssched.conf ---
if [ -f "$NUT_DIR/upssched.conf" ] && [ "$FORCE_CONF" -eq 0 ]; then
  ok "upssched.conf 已存在，保留"
else
  cp "$SRC/upssched.conf" "$NUT_DIR/upssched.conf"
  ok "upssched.conf 已部署"
fi

# --- 目录权限（NUT 要求） ---
mkdir -p /run/nut 2>/dev/null || true
chown nut:nut /run/nut 2>/dev/null || true
chmod 770 /run/nut 2>/dev/null || true

# 修正 upssched-cmd 的路径（模板写的是 /usr/bin/，我们放 /usr/local/bin/）
if grep -q "CMDSCRIPT /usr/bin/upssched-cmd" "$NUT_DIR/upssched.conf" 2>/dev/null; then
  if [ -x "$BIN_DIR/upssched-cmd" ]; then
    sed -i "s|CMDSCRIPT /usr/bin/upssched-cmd|CMDSCRIPT $BIN_DIR/upssched-cmd|" "$NUT_DIR/upssched.conf"
    ok "upssched.conf 的 CMDSCRIPT 路径已修正为 $BIN_DIR/upssched-cmd"
  fi
fi

# mode=standalone，否则 upsmon 拒绝启动
NUT_MODE=/etc/nut/nut.conf
if [ -f "$NUT_MODE" ]; then
  if grep -qE '^\s*MODE=none' "$NUT_MODE"; then
    sed -i 's/^\s*MODE=none/MODE=standalone/' "$NUT_MODE"
    ok "nut.conf 已设为 MODE=standalone"
  elif grep -qE '^\s*MODE=standalone' "$NUT_MODE"; then
    ok "nut.conf 已是 standalone"
  else
    warn "nut.conf 的 MODE 不是 standalone，检查：$NUT_MODE"
  fi
else
  printf 'MODE=standalone\n' > "$NUT_MODE"
  ok "已创建 $NUT_MODE（standalone）"
fi

# ============================================================
# 5. 部署脚本
# ============================================================
hdr "5. 部署可执行脚本到 $BIN_DIR"

for f in ups-orchestrated-shutdown ups-emergency-shutdown ups-shutdown upssched-cmd \
         ups-notify.sh ups-state.sh ups-heartbeat.sh ups-snmp-check.sh ups-host-harden.sh; do
  if [ -r "$SRC/$f" ]; then
    install -m 755 "$SRC/$f" "$BIN_DIR/$f"
  fi
done
install -m 755 "$SRC/ups-inventory.py" "$BIN_DIR/ups-inventory.py"
ok "已部署 $(ls "$BIN_DIR"/ups-* 2>/dev/null | wc -l) 个脚本"

# ============================================================
# 6. 告警配置
# ============================================================
hdr "6. 告警配置 $CONF_NOTIFY"

if [ -f "$CONF_NOTIFY" ] && [ "$FORCE_CONF" -eq 0 ]; then
  ok "已存在，保留"
else
  cp "$SRC/ups-notify.conf" "$CONF_NOTIFY"
  chmod 600 "$CONF_NOTIFY"; chown root:root "$CONF_NOTIFY"
  ok "已部署模板"
  warn "需要编辑此文件填 Webhook，并把对应 *_ENABLED 改为 1"
fi

# ============================================================
# 7. 资产快照
# ============================================================
hdr "7. 资产快照 $DATA_DIR"

mkdir -p "$DATA_DIR"
DB="$DATA_DIR/inventory.db"
if [ -f "$DB" ]; then
  ok "快照已存在：$DB"
else
  if [ -r "$SRC/inventory.example.json" ]; then
    python3 "$BIN_DIR/ups-inventory.py" init "$DB" --from "$SRC/inventory.example.json" >/dev/null 2>&1 \
      && ok "已创建快照（来自示例）" || warn "快照创建失败"
    chown root:nut "$DB" 2>/dev/null || true
    chmod 640 "$DB" 2>/dev/null || true
    warn "示例里的节点是占位数据，需按实际机房修改后重新导入"
  else
    warn "缺少 inventory.example.json，未创建快照"
  fi
fi

# ============================================================
# 8. 目录与密钥
# ============================================================
hdr "8. 运行目录"

mkdir -p /var/lib/ups-notify/spool
chmod 750 /var/lib/ups-notify /var/lib/ups-notify/spool 2>/dev/null || true
ok "/var/lib/ups-notify/spool 就绪"

mkdir -p "$SECRET_DIR"
chmod 700 "$SECRET_DIR"
ok "$SECRET_DIR 就绪（放 iDRAC 密码等）"

# ============================================================
# 9. 启动服务
# ============================================================
hdr "9. 启动服务"

if confirm "现在启动 NUT 服务？"; then
  # 驱动必须显式实例化：Debian/Ubuntu 的 nut-server 不会自动拉起 nut-driver@c10ks
  # （2026-12-08 fsu-orch01 手工部署实测：只 restart nut-server 时 upsc 报 Driver not connected）
  systemctl enable --now "nut-driver@$UPS_SEC" >/dev/null 2>&1 \
    && ok "nut-driver@$UPS_SEC 已启用" \
    || { bad "nut-driver@$UPS_SEC 启动失败"; FAIL=$((FAIL+1)); }
  systemctl enable nut-server nut-monitor >/dev/null 2>&1
  systemctl restart nut-server >/dev/null 2>&1
  sleep 2
  systemctl restart nut-monitor >/dev/null 2>&1
  sleep 1

  srv=$(systemctl is-active nut-server 2>/dev/null)
  mon=$(systemctl is-active nut-monitor 2>/dev/null)
  [ "$srv" = "active" ] && ok "nut-server 运行中" || { bad "nut-server 未运行"; FAIL=$((FAIL+1)); }
  [ "$mon" = "active" ] && ok "nut-monitor 运行中" || { bad "nut-monitor 未运行"; FAIL=$((FAIL+1)); }

  # 心跳定时器
  if [ -r "$SRC/ups-heartbeat.service" ] && [ -r "$SRC/ups-heartbeat.timer" ]; then
    install -m 644 "$SRC/ups-heartbeat.service" /etc/systemd/system/
    install -m 644 "$SRC/ups-heartbeat.timer"   /etc/systemd/system/
    systemctl daemon-reload
    systemctl enable --now ups-heartbeat.timer >/dev/null 2>&1 \
      && ok "心跳定时器已启用（每天 8:00）" || warn "心跳定时器启用失败"
  fi
else
  warn "跳过启动"
fi

# ============================================================
# 10. 验证
# ============================================================
hdr "10. 验证"

sleep 3
if command -v upsc >/dev/null 2>&1; then
  if upsc "$UPS_SEC" >/dev/null 2>&1; then
    st=$(upsc "$UPS_SEC" ups.status 2>/dev/null)
    ok "能读取 UPS 状态：$st"
    upsc "$UPS_SEC" 2>/dev/null | grep -E "^(battery\.charge|battery\.runtime|ups\.load|input\.voltage):" \
      | sed 's/^/      /'
  else
    bad "读不到 UPS（upsc $UPS_SEC 失败）"
    info "按此顺序排查：① 驱动是否在跑：systemctl status nut-driver@$UPS_SEC"
    info "  ② 驱动包是否装了：dpkg -L nut-snmp（缺则 apt install nut-snmp）"
    info "  ③ NMC IP / community / 白名单：sudo $BIN_DIR/ups-snmp-check.sh"
    info "排查：sudo $BIN_DIR/ups-snmp-check.sh"
    FAIL=$((FAIL+1))
  fi
fi

# ============================================================
echo
echo "============================================================"
if [ "$FAIL" -eq 0 ]; then
  echo " ${G}部署完成${N}"
else
  echo " ${Y}部署完成，但有 $FAIL 项需要注意${N}"
fi
cat <<EOF

 ${B}接下来${N}
   1) 填配置（若还没填）：
        sudo nano $CONF_MAIN        # NMC_IP、SNMP_RO_COMMUNITY（关 UPS 输出另需 SNMP_RW_COMMUNITY）
        sudo nano $CONF_NOTIFY      # Webhook 地址
      改完 NMC_IP 后重跑本脚本即可同步到 ups.conf

   2) 测试告警通道：
        sudo $BIN_DIR/ups-notify.sh test

   3) 完整诊断：
        sudo $BIN_DIR/ups-snmp-check.sh

   4) 演练（不动真设备）：
        sudo UPS_DRYRUN=1 $BIN_DIR/ups-orchestrated-shutdown

EOF
echo "============================================================"

exit $([ "$FAIL" -eq 0 ] && echo 0 || echo 1)
