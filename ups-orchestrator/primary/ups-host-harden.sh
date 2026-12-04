#!/bin/bash
# ============================================================
# UPS 编排 · 编排主机系统加固
# ------------------------------------------------------------
# 让 Linux 主机适合"频繁断电"的运行环境。
#
# 设计原则：
#   1. 默认只预览（DRY-RUN），加 --apply 才真正执行
#   2. 幂等：重复运行安全
#   3. 每步都能单独跳过：--only services,log,watchdog,swap
#   4. 不碰与加固无关的系统配置
#
# 用法：
#   sudo ./ups-host-harden.sh                 预览全部动作
#   sudo ./ups-host-harden.sh --apply         真正执行
#   sudo ./ups-host-harden.sh --apply --only log,watchdog
#   sudo ./ups-host-harden.sh --check         只做体检，不做任何修改
# ============================================================

set -u

APPLY=0
CHECK_ONLY=0
ONLY="services,log,watchdog,swap"

while [ $# -gt 0 ]; do
  case "$1" in
    --apply)   APPLY=1 ;;
    --check)   CHECK_ONLY=1 ;;
    --only)    shift; ONLY="${1:-$ONLY}" ;;
    --only=*)  ONLY="${1#--only=}" ;;
    -h|--help)
      sed -n '2,22p' "$0" | sed 's/^# \{0,1\}//'
      exit 0 ;;
    *) echo "未知参数：$1" >&2; exit 2 ;;
  esac
  shift
done

if [ -t 1 ]; then
  G=$'\033[32m'; R=$'\033[31m'; Y=$'\033[33m'; B=$'\033[36m'; D=$'\033[2m'; N=$'\033[0m'
else
  G=""; R=""; Y=""; B=""; D=""; N=""
fi

want(){ case ",$ONLY," in *",$1,"*) return 0 ;; *) return 1 ;; esac; }

hdr(){ echo; echo "${B}【$*】${N}"; }
act(){ echo "  ${G}→${N} $*"; }
skip(){ echo "  ${D}— $*（跳过）${N}"; }
note(){ echo "    ${D}$*${N}"; }
warn(){ echo "  ${Y}!${N} $*"; }

# 执行封套：预览时只打印
run(){
  if [ "$APPLY" -eq 1 ]; then
    "$@" >/dev/null 2>&1
    return $?
  fi
  echo "    ${D}\$ $*${N}"
  return 0
}

# 写文件封套
write_file(){
  local path="$1" content="$2"
  if [ "$APPLY" -eq 1 ]; then
    mkdir -p "$(dirname "$path")" 2>/dev/null
    printf '%s\n' "$content" > "$path"
    echo "    ${G}已写入${N} $path"
  else
    echo "    ${D}将写入 $path：${N}"
    printf '%s\n' "$content" | sed 's/^/      /'
  fi
}

if [ "$(id -u)" -ne 0 ] && [ "$APPLY" -eq 1 ]; then
  echo "${R}需要 root：sudo $0 --apply${N}" >&2
  exit 1
fi

echo "============================================================"
echo " 编排主机系统加固"
if [ "$CHECK_ONLY" -eq 1 ]; then
  echo " 模式：只体检（不做任何修改）"
elif [ "$APPLY" -eq 1 ]; then
  echo " 模式：${R}实际执行${N}"
else
  echo " 模式：预览（加 --apply 才会真正执行）"
fi
echo " 主机：$(hostname)   $(uname -m)"
[ -r /etc/os-release ] && echo " 系统：$(. /etc/os-release; echo "$PRETTY_NAME")"
echo "============================================================"

# ============================================================
# 0. 硬件体检：是不是在 SD 卡上跑
# ============================================================
hdr "0. 磁盘检查（SD 卡是最大隐患）"

ROOT_SRC=$(findmnt -no SOURCE / 2>/dev/null)
ROOT_TRAN=$(lsblk -no TRAN "$ROOT_SRC" 2>/dev/null | head -1)
ROOT_NAME=$(lsblk -no NAME "$ROOT_SRC" 2>/dev/null | head -1)

if [ "$ROOT_TRAN" = "mmc" ] || echo "$ROOT_NAME" | grep -q '^mmcblk'; then
  warn "根文件系统在 SD 卡上（$ROOT_SRC）"
  warn "SD 卡在突然断电时容易损坏，而本系统每次断电都是强制断电"
  note "建议：改用 USB SSD 启动；若只能用 SD 卡，请选工业级高耐久卡"
  SD_RISK=1
elif [ -n "$ROOT_TRAN" ]; then
  echo "  ${G}✓${N} 根文件系统：$ROOT_SRC（$ROOT_TRAN）—— 不是 SD 卡"
  SD_RISK=0
else
  warn "无法判断根磁盘类型（$ROOT_SRC）"
  SD_RISK=0
fi

# ============================================================
# 1. 关闭无用服务
# ============================================================
if want services && [ "$CHECK_ONLY" -eq 0 ]; then
  hdr "1. 关闭与编排无关的服务"

  # 名称|原因
  SERVICES=(
    "bluetooth.service|蓝牙，机房不用"
    "hciuart.service|蓝牙串口，同上"
    "avahi-daemon.service|mDNS 发现，用 IP 直连即可"
    "avahi-daemon.socket|同上"
    "cups.service|打印服务，完全无关"
    "cups-browsed.service|同上"
    "triggerhappy.service|GPIO 按键响应，不用物理按键"
    "serial-getty@ttyAMA0.service|串口登录，不用"
    "ModemManager.service|移动网络管理，不用"
    "rpi-swap.service|树莓派自动扩容 swap，改用固定策略"
  )

  for entry in "${SERVICES[@]}"; do
    svc="${entry%%|*}"
    why="${entry#*|}"
    if ! systemctl list-unit-files "$svc" 2>/dev/null | grep -q "$svc"; then
      skip "$svc 不存在"
      continue
    fi
    state=$(systemctl is-enabled "$svc" 2>/dev/null || echo "unknown")
    active=$(systemctl is-active "$svc" 2>/dev/null || echo "unknown")
    if [ "$state" = "disabled" ] && [ "$active" = "inactive" ]; then
      skip "$svc 已是关闭状态"
      continue
    fi
    act "停用 $svc —— $why"
    run systemctl disable --now "$svc"
  done
else
  want services || skip "关闭服务（--only 未包含）"
fi

# ============================================================
# 2. 日志转内存
# ============================================================
if want log; then
  hdr "2. 日志写入内存（减少磁盘磨损）"

  if [ "$CHECK_ONLY" -eq 1 ]; then
    if [ -f /etc/systemd/journald.conf.d/volatile.conf ]; then
      echo "  ${G}✓${N} 已配置 volatil（配置存在）"
    else
      warn "未配置，日志仍在写磁盘"
    fi
  else
    cur=$(grep -h '^Storage=' /etc/systemd/journald.conf /etc/systemd/journald.conf.d/*.conf 2>/dev/null | tail -1)
    if [ "$cur" = "Storage=volatile" ]; then
      skip "已是 Storage=volatile"
    else
      act "设置 journald 为 volatile（只写内存）"
      note "代价：断电后看不到当时的日志。编排自身日志本来就随断电丢失。"
      write_file /etc/systemd/journald.conf.d/volatile.conf "$(cat <<'EOC'
# 由 ups-host-harden.sh 写入
# 日志只写内存：减少 SD/SSD 磨损，且断电后日志本就丢失
[Journal]
Storage=volatile
RuntimeMaxUse=64M
SystemMaxUse=64M
EOC
)"
      run systemctl restart systemd-journald
    fi
  fi
else
  skip "日志配置（--only 未包含）"
fi

# ============================================================
# 3. 看门狗
# ============================================================
if want watchdog; then
  hdr "3. 硬件看门狗（脚本卡死时自动重启）"

  # 树莓派：需要在 config.txt 打开
  BOOTCFG=""
  for p in /boot/firmware/config.txt /boot/config.txt; do
    [ -f "$p" ] && BOOTCFG="$p" && break
  done

  if [ -n "$BOOTCFG" ]; then
    if grep -q '^dtparam=watchdog=on' "$BOOTCFG" 2>/dev/null; then
      skip "config.txt 已开启 watchdog"
    elif [ "$CHECK_ONLY" -eq 1 ]; then
      warn "config.txt 未开启 watchdog（需重启生效）"
    else
      act "在 $BOOTCFG 开启 dtparam=watchdog=on"
      if [ "$APPLY" -eq 1 ]; then
        echo "dtparam=watchdog=on" >> "$BOOTCFG"
        echo "    ${Y}注意：需重启后生效${N}"
      else
        echo "    ${D}将追加到 $BOOTCFG：dtparam=watchdog=on${N}"
      fi
    fi
  else
    note "非树莓派，跳过 config.txt（x86 一般自带 TCO 看门狗）"
  fi

  if [ "$CHECK_ONLY" -eq 0 ]; then
    if command -v wdctl >/dev/null 2>&1 || dpkg -l watchdog 2>/dev/null | grep -q '^ii'; then
      skip "watchdog 软件包已安装"
    else
      act "安装 watchdog"
      run apt-get install -y watchdog
    fi

    if [ -f /etc/watchdog.conf ]; then
      if grep -q '^max-load-1' /etc/watchdog.conf 2>/dev/null; then
        skip "watchdog.conf 已配置"
      else
        act "配置 watchdog.conf"
        note "max-load-1 = 24：系统负载异常时触发"
        write_file /etc/watchdog.conf.d/ups.conf "$(cat <<'EOC'
# 由 ups-host-harden.sh 写入
watchdog-device = /dev/watchdog
watchdog-timeout = 15
max-load-1 = 24
realtime = yes
priority = 1
EOC
)"
        run systemctl enable watchdog
        run systemctl restart watchdog
      fi
    fi
  fi
else
  skip "看门狗（--only 未包含）"
fi

# ============================================================
# 4. swap 策略
# ============================================================
if want swap; then
  hdr "4. swap 策略"

  SWAP_ON_MMC=0
  while read -r line; do
    dev=$(echo "$line" | awk '{print $1}')
    case "$dev" in
      /dev/mmcblk*|/dev/zram*) [ "${dev#/dev/zram}" = "$dev" ] && SWAP_ON_MMC=1 ;;
    esac
  done < <(swapon --show=NAME --noheadings 2>/dev/null)

  if [ "$SD_RISK" -eq 1 ] && [ "$SWAP_ON_MMC" -eq 1 ]; then
    warn "swap 在 SD 卡上，会加速磨损"
    if [ "$CHECK_ONLY" -eq 0 ]; then
      act "关闭 SD 卡上的 swap"
      note "编排工作集很小，无需 swap；内存不足时宁愿 OOM 重启"
      run swapoff -a
      if [ -f /etc/dphys-swapfile ]; then
        act "禁用 dphys-swapfile"
        run systemctl disable --now dphys-swapfile
      fi
    fi
  else
    echo "  ${G}✓${N} swap 不在 SD 卡上（或未启用），无需处理"
  fi
else
  skip "swap（--only 未包含）"
fi

# ============================================================
# 5. 时间同步（编排依赖准确时间）
# ============================================================
hdr "5. 时间同步"

if timedatectl status 2>/dev/null | grep -q "System clock synchronized: yes"; then
  echo "  ${G}✓${N} NTP 已同步"
  tz=$(timedatectl status 2>/dev/null | awk -F': ' '/Time zone/{print $2}')
  echo "    时区：${tz:-未知}"
  case "$tz" in
    Asia/Shanghai*) : ;;
    *) warn "时区不是 Asia/Shanghai，日志时间会对不上：sudo timedatectl set-timezone Asia/Shanghai" ;;
  esac
else
  warn "NTP 未同步 —— 告警时间戳会不准"
  note "sudo timedatectl set-ntp true"
fi

# ============================================================
echo
echo "============================================================"
if [ "$CHECK_ONLY" -eq 1 ]; then
  echo " 体检完成（未做任何修改）"
elif [ "$APPLY" -eq 0 ]; then
  echo " 预览完成。确认无误后执行："
  echo "   ${B}sudo $0 --apply${N}"
else
  echo " ${G}加固完成${N}"
  echo " 建议重启使看门狗生效：sudo reboot"
fi
echo "============================================================"
