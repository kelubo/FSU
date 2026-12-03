#!/bin/bash
# ============================================================
# UPS 编排 · 告警发送模块
# ------------------------------------------------------------
# 由 ups-orchestrated-shutdown / ups-health-check 等脚本 `source` 引入，
# 也可单独调用做测试：ups-notify test
#
# 设计要点（务必理解，否则会做出"发不出去"的告警）：
#   1. 【立即投递】断电时树莓派随时可能断电，告警必须事发即发，
#      不能攒到最后统一发——那时可能已经断网或已关机。
#   2. 【超时短】所有网络调用都有硬超时（默认 5 秒），
#      绝不能因为告警发不出去而拖住关机流程。
#   3. 【失败落盘】发不出去的告警写入 spool 目录，
#      来电后由 ups-notify-flush 补发，保证"不漏"。
#   4. 【绝不阻塞】任何失败都返回 0，告警是附加能力，
#      不能让它影响关机这件主线任务。
# ============================================================

NOTIFY_CONF="${NOTIFY_CONF:-/etc/ups-notify.conf}"
NOTIFY_SPOOL="${NOTIFY_SPOOL:-/var/lib/ups-notify/spool}"
NOTIFY_STATE_DIR="${NOTIFY_STATE_DIR:-/var/lib/ups-notify}"
NOTIFY_TIMEOUT="${NOTIFY_TIMEOUT:-5}"          # 单次网络调用超时（秒）
NOTIFY_DEDUP_WINDOW="${NOTIFY_DEDUP_WINDOW:-300}"  # 同类事件去重窗口（秒）
NOTIFY_MAX_SPOOL="${NOTIFY_MAX_SPOOL:-200}"    # spool 最多保留条数

# 通道开关（配置文件可覆盖）
NOTIFY_WECOM_ENABLED=0
NOTIFY_WECOM_WEBHOOK=""
NOTIFY_DINGTALK_ENABLED=0
NOTIFY_DINGTALK_WEBHOOK=""
NOTIFY_FEISHU_ENABLED=0
NOTIFY_FEISHU_WEBHOOK=""
NOTIFY_WEBHOOK_ENABLED=0
NOTIFY_WEBHOOK_URL=""
NOTIFY_MAIL_ENABLED=0
NOTIFY_MAIL_TO=""

# 站点名称（出现在消息标题里，多机房时便于区分）
NOTIFY_SITE="机房"

_load_notify_conf(){
  [ -r "$NOTIFY_CONF" ] || return 0
  # 防御：告警配置绝不能与编排配置是同一个文件。
  # 若相同，source 会覆盖编排刚加载的节点清单等变量，
  # 导致"看起来加载了快照，实际被重置为空"这类隐蔽故障。
  if [ -n "${UPS_ORCHESTRATOR_CONF:-}" ] && \
     [ "$(readlink -f "$NOTIFY_CONF" 2>/dev/null || echo "$NOTIFY_CONF")" = \
       "$(readlink -f "$UPS_ORCHESTRATOR_CONF" 2>/dev/null || echo "$UPS_ORCHESTRATOR_CONF")" ]; then
    echo "错误：NOTIFY_CONF 与 UPS_ORCHESTRATOR_CONF 指向同一文件（$NOTIFY_CONF）" >&2
    echo "      告警配置必须独立，否则会覆盖编排的节点清单等变量。" >&2
    return 1
  fi
  # shellcheck disable=SC1090
  . "$NOTIFY_CONF"
}

_load_notify_conf

_nlog(){
  # 告警自身的日志单独一份，便于排查"为什么没收到告警"
  local f="${NOTIFY_STATE_DIR}/notify.log"
  mkdir -p "$NOTIFY_STATE_DIR" 2>/dev/null
  echo "$(date '+%F %T') $*" >> "$f" 2>/dev/null
  return 0
}

# ------------------------------------------------------------
# 去重：同一事件在窗口期内只发一次（避免 NUT 反复触发刷屏）
# 用法：_dedup_ok <key>   返回 0 表示应发送
# ------------------------------------------------------------
_dedup_ok(){
  local key="$1"
  mkdir -p "$NOTIFY_STATE_DIR" 2>/dev/null   # 首次调用时目录可能还不存在
  local f="${NOTIFY_STATE_DIR}/.dedup.$(echo "$key" | md5sum | cut -c1-16)"
  local now; now=$(date +%s)
  if [ -f "$f" ]; then
    local last; last=$(cat "$f" 2>/dev/null || echo 0)
    if [ $(( now - last )) -lt "$NOTIFY_DEDUP_WINDOW" ]; then
      return 1
    fi
  fi
  echo "$now" > "$f" 2>/dev/null
  return 0
}

# ------------------------------------------------------------
# 通道 1：企业微信群机器人
# ------------------------------------------------------------
_send_wecom(){
  local title="$1" body="$2"
  [ "$NOTIFY_WECOM_ENABLED" -eq 1 ] || return 0
  [ -n "$NOTIFY_WECOM_WEBHOOK" ] || return 0
  local payload
  payload=$(python3 - "$title" "$body" <<'PY'
import json,sys
title,body=sys.argv[1],sys.argv[2]
content=f"**{title}**\n{body}"
print(json.dumps({"msgtype":"markdown","markdown":{"content":content}},ensure_ascii=False))
PY
)
  curl -sS --max-time "$NOTIFY_TIMEOUT" -H 'Content-Type: application/json' \
       -d "$payload" "$NOTIFY_WECOM_WEBHOOK" >/dev/null 2>&1 \
    && { _nlog "wecom OK: $title"; return 0; } \
    || { _nlog "wecom FAIL: $title"; return 1; }
}

# ------------------------------------------------------------
# 通道 2：钉钉机器人
# ------------------------------------------------------------
_send_dingtalk(){
  local title="$1" body="$2"
  [ "$NOTIFY_DINGTALK_ENABLED" -eq 1 ] || return 0
  [ -n "$NOTIFY_DINGTALK_WEBHOOK" ] || return 0
  local payload
  payload=$(python3 - "$title" "$body" <<'PY'
import json,sys
title,body=sys.argv[1],sys.argv[2]
print(json.dumps({"msgtype":"markdown","markdown":{"title":title,
      "text":f"### {title}\n{body}"}},ensure_ascii=False))
PY
)
  curl -sS --max-time "$NOTIFY_TIMEOUT" -H 'Content-Type: application/json' \
       -d "$payload" "$NOTIFY_DINGTALK_WEBHOOK" >/dev/null 2>&1 \
    && { _nlog "dingtalk OK: $title"; return 0; } \
    || { _nlog "dingtalk FAIL: $title"; return 1; }
}

# ------------------------------------------------------------
# 通道 3：飞书机器人
# ------------------------------------------------------------
_send_feishu(){
  local title="$1" body="$2"
  [ "$NOTIFY_FEISHU_ENABLED" -eq 1 ] || return 0
  [ -n "$NOTIFY_FEISHU_WEBHOOK" ] || return 0
  local payload
  payload=$(python3 - "$title" "$body" <<'PY'
import json,sys
title,body=sys.argv[1],sys.argv[2]
print(json.dumps({"msg_type":"text",
      "content":{"text":f"{title}\n{body}"}},ensure_ascii=False))
PY
)
  curl -sS --max-time "$NOTIFY_TIMEOUT" -H 'Content-Type: application/json' \
       -d "$payload" "$NOTIFY_FEISHU_WEBHOOK" >/dev/null 2>&1 \
    && { _nlog "feishu OK: $title"; return 0; } \
    || { _nlog "feishu FAIL: $title"; return 1; }
}

# ------------------------------------------------------------
# 通道 4：通用 Webhook（POST JSON，便于自建转发服务）
# ------------------------------------------------------------
_send_webhook(){
  local title="$1" body="$2" level="${3:-info}"
  [ "$NOTIFY_WEBHOOK_ENABLED" -eq 1 ] || return 0
  [ -n "$NOTIFY_WEBHOOK_URL" ] || return 0
  local payload
  payload=$(python3 - "$title" "$body" "$level" "$NOTIFY_SITE" <<'PY'
import json,sys
title,body,level,site=sys.argv[1:5]
print(json.dumps({"site":site,"level":level,"title":title,"body":body,
      "ts":__import__("datetime").datetime.now().isoformat()},ensure_ascii=False))
PY
)
  curl -sS --max-time "$NOTIFY_TIMEOUT" -H 'Content-Type: application/json' \
       -d "$payload" "$NOTIFY_WEBHOOK_URL" >/dev/null 2>&1 \
    && { _nlog "webhook OK: $title"; return 0; } \
    || { _nlog "webhook FAIL: $title"; return 1; }
}

# ------------------------------------------------------------
# 通道 5：邮件（依赖本机已配置好的 mail/sendmail 或 msmtp）
# ------------------------------------------------------------
_send_mail(){
  local title="$1" body="$2"
  [ "$NOTIFY_MAIL_ENABLED" -eq 1 ] || return 0
  [ -n "$NOTIFY_MAIL_TO" ] || return 0
  if command -v msmtp >/dev/null 2>&1; then
    printf 'Subject: %s\nFrom: ups@%s\nTo: %s\nContent-Type: text/plain; charset=UTF-8\n\n%s\n' \
      "$title" "$(hostname)" "$NOTIFY_MAIL_TO" "$body" \
      | timeout "$NOTIFY_TIMEOUT" msmtp "$NOTIFY_MAIL_TO" >/dev/null 2>&1 \
      && { _nlog "mail OK: $title"; return 0; } \
      || { _nlog "mail FAIL: $title"; return 1; }
  elif command -v mail >/dev/null 2>&1; then
    printf '%s\n' "$body" | timeout "$NOTIFY_TIMEOUT" \
      mail -s "$title" "$NOTIFY_MAIL_TO" >/dev/null 2>&1 \
      && { _nlog "mail OK: $title"; return 0; } \
      || { _nlog "mail FAIL: $title"; return 1; }
  else
    _nlog "mail SKIP: 未安装 msmtp 或 mail"
    return 1
  fi
}

# ------------------------------------------------------------
# 对外主函数：发送一条告警
# 用法：notify_send <级别> <标题> <正文> [去重键]
#   级别：info | warn | critical
# ------------------------------------------------------------
notify_send(){
  local level="${1:-info}" title="$2" body="$3" dedup_key="${4:-}"
  local full_title="[${NOTIFY_SITE}] ${title}"

  if [ -n "$dedup_key" ] && ! _dedup_ok "$dedup_key"; then
    _nlog "dedup SKIP: $title"
    return 0
  fi

  local ts; ts=$(date '+%F %T')
  local full_body
  full_body=$(printf '时间：%s\n主机：%s\n%s' "$ts" "$(hostname)" "$body")

  # 只统计"被启用的"通道，未启用不算失败
  local attempted=0 ok=0
  _count_try(){ attempted=$((attempted+1)); }
  _count_ok(){  ok=$((ok+1)); }

  if [ "$NOTIFY_WECOM_ENABLED" -eq 1 ]    && [ -n "$NOTIFY_WECOM_WEBHOOK" ]; then
    _count_try; _send_wecom    "$full_title" "$full_body" && _count_ok
  fi
  if [ "$NOTIFY_DINGTALK_ENABLED" -eq 1 ] && [ -n "$NOTIFY_DINGTALK_WEBHOOK" ]; then
    _count_try; _send_dingtalk "$full_title" "$full_body" && _count_ok
  fi
  if [ "$NOTIFY_FEISHU_ENABLED" -eq 1 ]   && [ -n "$NOTIFY_FEISHU_WEBHOOK" ]; then
    _count_try; _send_feishu   "$full_title" "$full_body" && _count_ok
  fi
  if [ "$NOTIFY_WEBHOOK_ENABLED" -eq 1 ]  && [ -n "$NOTIFY_WEBHOOK_URL" ]; then
    _count_try; _send_webhook  "$full_title" "$full_body" "$level" && _count_ok
  fi
  if [ "$NOTIFY_MAIL_ENABLED" -eq 1 ]     && [ -n "$NOTIFY_MAIL_TO" ]; then
    _count_try; _send_mail     "$full_title" "$full_body" && _count_ok
  fi

  _nlog "sent(${level}): $title | 尝试=${attempted} 成功=${ok}"

  # 没有任何通道被启用 → 落盘（否则消息彻底丢失）
  # 或全部尝试都失败 → 落盘，等待来电后补发
  if [ "$attempted" -eq 0 ]; then
    _spool_write "$level" "$full_title" "$full_body"
    _nlog "无可用通道，已落盘"
  elif [ "$ok" -eq 0 ]; then
    _spool_write "$level" "$full_title" "$full_body"
  fi
  return 0   # 永不因告警失败而影响调用方
}

# ------------------------------------------------------------
# 失败落盘（spool）：来电后由 ups-notify-flush 补发
# ------------------------------------------------------------
_spool_write(){
  local level="$1" title="$2" body="$3"
  mkdir -p "$NOTIFY_SPOOL" 2>/dev/null || return 0
  local f
  f="${NOTIFY_SPOOL}/$(date +%s%N)-$$.json"
  python3 - "$f" "$level" "$title" "$body" <<'PY' 2>/dev/null
import json,sys
path,level,title,body=sys.argv[1:5]
with open(path,'w',encoding='utf-8') as fp:
    json.dump({"level":level,"title":title,"body":body},fp,ensure_ascii=False)
PY
  # 限制条数，防止磁盘被写满
  local cnt
  cnt=$(ls -1 "$NOTIFY_SPOOL"/*.json 2>/dev/null | wc -l)
  if [ "$cnt" -gt "$NOTIFY_MAX_SPOOL" ]; then
    ls -1tr "$NOTIFY_SPOOL"/*.json 2>/dev/null \
      | head -n $((cnt - NOTIFY_MAX_SPOOL)) | xargs -r rm -f 2>/dev/null
  fi
  _nlog "spooled: $title"
  return 0
}

# ------------------------------------------------------------
# 补发 spool 中的积压告警（来电后调用）
# ------------------------------------------------------------
notify_flush(){
  [ -d "$NOTIFY_SPOOL" ] || return 0
  local n=0
  for f in "$NOTIFY_SPOOL"/*.json; do
    [ -e "$f" ] || continue
    local level title body
    level=$(python3 -c "import json,sys;print(json.load(open(sys.argv[1],encoding='utf-8'))['level'])" "$f" 2>/dev/null)
    title=$(python3 -c "import json,sys;print(json.load(open(sys.argv[1],encoding='utf-8'))['title'])" "$f" 2>/dev/null)
    body=$(python3 -c "import json,sys;print(json.load(open(sys.argv[1],encoding='utf-8'))['body'])" "$f" 2>/dev/null)
    if [ -n "$title" ]; then
      # 补发时跳过去重（积压消息本来就该送达）
      local full_body="${body}
（此为断电期间积压的告警，来电后补发）"
      _send_wecom    "$title" "$full_body" \
      || _send_dingtalk "$title" "$full_body" \
      || _send_feishu "$title" "$full_body" \
      || _send_webhook "$title" "$full_body" "$level" \
      || _send_mail "$title" "$full_body" \
      || { _nlog "flush FAIL 保留: $title"; continue; }
    fi
    rm -f "$f" 2>/dev/null
    n=$((n+1))
  done
  [ "$n" -gt 0 ] && _nlog "flush 完成，补发 $n 条"
  return 0
}


# ------------------------------------------------------------
# 按事件开关发送（供编排脚本与心跳脚本共用）
# 用法：notify_event <开关变量名> <级别> <标题> <正文> [去重键]
#   开关变量在 ups-notify.conf 中定义（NOTIFY_ON_*），1=发
#   未定义时默认发送（宁可多发，不可漏发）
# ------------------------------------------------------------
notify_event(){
  local flag="$1"; shift
  local level="$1" title="$2" body="$3" dedup="${4:-}"
  local enabled
  eval "enabled=\${$flag:-1}"
  [ "$enabled" -eq 1 ] || return 0
  if [ "${DRYRUN:-0}" -eq 1 ]; then
    notify_send "$level" "[演练] $title" "$body" "$dedup"
  else
    notify_send "$level" "$title" "$body" "$dedup"
  fi
  return 0
}

# ------------------------------------------------------------
# 命令行自测：ups-notify test
# ------------------------------------------------------------
if [ "${BASH_SOURCE[0]}" = "$0" ]; then
  case "${1:-}" in
    test)
      echo "使用配置：$NOTIFY_CONF"
      echo "站点：$NOTIFY_SITE"
      notify_send info "告警通道测试" "这是一条测试消息，收到即表示通道可用。"
      echo "已发送，请检查各通道是否收到；详情见 ${NOTIFY_STATE_DIR}/notify.log"
      ;;
    flush)
      notify_flush
      echo "补发完成"
      ;;
    *)
      echo "用法：$0 test|flush"
      ;;
  esac
fi
