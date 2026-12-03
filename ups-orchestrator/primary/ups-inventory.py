#!/usr/bin/env python3
# -*- coding: utf-8 -*-
"""
UPS 编排 · 资产快照工具

作用
----
编排需要一个"关哪些机器、按什么顺序关"的清单。这份清单不该手工维护，
而应由 FSU（或 CMDB）定期导出成本地快照文件，编排只读本地副本。

这样既有单一数据源，又保住断电时完全离线可用。

用法
----
  ups-inventory validate [文件]    校验快照格式与内容
  ups-inventory show [文件]        以人类可读格式显示
  ups-inventory gen-conf [文件]    从快照生成 ups-orchestrator.conf 片段
  ups-inventory export-env [文件]  输出 shell 变量（供编排脚本 source）

默认快照路径：/var/lib/ups-orchestrator/inventory.json
"""

import json
import os
import sys
from datetime import datetime

DEFAULT_PATH = "/var/lib/ups-orchestrator/inventory.json"

# 编排脚本认得的关机类别
VALID_CLASSES = {
    "gpu", "generic_linux", "isolated_pve",
    "ceph_node", "nas", "nvr",
    # 非节点类，出现在 shutdown_plan 里但不对应具体机器
    "ceph_guests", "ceph_verify", "ceph_flags", "ups_output",
}
NODE_CLASSES = {"gpu", "generic_linux", "isolated_pve", "ceph_node"}


def load(path):
    with open(path, encoding="utf-8") as f:
        return json.load(f)


# ------------------------------------------------------------------ 校验

def validate(data):
    errors, warns = [], []

    # 版本
    if data.get("$schema") != "ups-inventory-v1":
        errors.append(f"$schema 应为 ups-inventory-v1，实际 {data.get('$schema')!r}")

    # meta
    meta = data.get("meta") or {}
    if not meta.get("generated_at"):
        errors.append("meta.generated_at 缺失（无法判断快照新旧）")
    else:
        try:
            ts = datetime.fromisoformat(meta["generated_at"])
            age = (datetime.now(ts.tzinfo) - ts).days
            if age > 7:
                warns.append(f"快照已 {age} 天未更新，编排会照常使用但建议刷新")
        except Exception:
            warns.append(f"meta.generated_at 时间格式无法解析：{meta.get('generated_at')}")

    # UPS
    ups_list = data.get("ups") or []
    if not ups_list:
        errors.append("ups 为空：编排需要知道 UPS 容量与电池配置")
    for u in ups_list:
        for k in ("id", "capacity_va", "capacity_w"):
            if k not in u:
                errors.append(f"ups[{u.get('id','?')}] 缺少字段 {k}")
        bat = u.get("battery") or {}
        if not bat.get("capacity_ah"):
            warns.append(f"ups[{u.get('id')}] 未提供 battery.capacity_ah，续航无法估算")

    # 节点
    nodes = data.get("nodes") or []
    if not nodes:
        errors.append("nodes 为空：没有可关的机器，快照无意义")

    seen_ids = set()
    for n in nodes:
        nid = n.get("id")
        if not nid:
            errors.append("存在缺少 id 的节点")
            continue
        if nid in seen_ids:
            errors.append(f"节点 id 重复：{nid}")
        seen_ids.add(nid)

        cls = n.get("shutdown_class")
        if cls not in VALID_CLASSES:
            errors.append(f"节点 {nid} 的 shutdown_class={cls!r} 不合法")
        elif cls not in NODE_CLASSES:
            errors.append(f"节点 {nid} 的 shutdown_class={cls!r} 不是机器类（应属 shutdown_plan）")

        if cls == "isolated_pve":
            bmc = n.get("bmc") or {}
            if not bmc.get("address"):
                errors.append(f"隔离 PVE 节点 {nid} 缺少 bmc.address（无法带外关机）")
        elif not n.get("mgmt_ip"):
            warns.append(f"节点 {nid} 无 mgmt_ip，将无法通过 SSH 关机")

        if n.get("ceph_flag_node") and cls != "ceph_node":
            warns.append(f"节点 {nid} 标记为 ceph_flag_node 但类别不是 ceph_node")

    # MON 检查
    mon_nodes = [n["id"] for n in nodes if n.get("mon")]
    ceph_nodes = [n["id"] for n in nodes if n.get("shutdown_class") == "ceph_node"]
    if ceph_nodes and not mon_nodes:
        warns.append("没有节点标记 mon=true：MON 保护将失效，请确认")

    # 存储 / 录像
    for s in (data.get("storage") or []):
        if not s.get("ssh_host"):
            warns.append(f"storage[{s.get('id')}] 无 ssh_host，无法远程关机")

    # 关机计划
    plan = (data.get("shutdown_plan") or {}).get("sequence") or []
    if not plan:
        warns.append("shutdown_plan.sequence 为空，面板无法展示顺序")
    else:
        orders = [p.get("order") for p in plan]
        if len(set(orders)) != len(orders):
            errors.append("shutdown_plan 中 order 有重复")
        cp = (data.get("shutdown_plan") or {}).get("commit_point_after")
        if cp is not None and not any(p.get("order") == cp for p in plan):
            errors.append(f"commit_point_after={cp} 在 sequence 中找不到对应 order")

    return errors, warns


# ------------------------------------------------------------------ 呈现

def show(data):
    meta = data.get("meta") or {}
    site = data.get("site") or {}
    print(f"站点：{site.get('name','?')}  位置：{site.get('location','?')}")
    print(f"生成：{meta.get('generated_at','?')}  来源：{meta.get('source','?')}")
    print(f"供电：{site.get('power_path','?')}")
    print()

    for u in (data.get("ups") or []):
        b = u.get("battery") or {}
        print(f"UPS  {u.get('name')}  {u.get('capacity_va')}VA/{u.get('capacity_w')}W")
        print(f"     电池 {b.get('cells')}×{b.get('voltage_per_cell')}V "
              f"{b.get('capacity_ah')}Ah = {b.get('dc_bus_v')}V")
        print(f"     NUT 名称：{u.get('nut_name')}")
        print()

    print("节点：")
    print(f"  {'ID':<12}{'主机名':<14}{'类别':<16}{'IP':<16}{'MON':<5}")
    print("  " + "-" * 66)
    for n in (data.get("nodes") or []):
        print(f"  {n.get('id',''):<12}{n.get('hostname',''):<14}"
              f"{n.get('shutdown_class',''):<16}"
              f"{str(n.get('mgmt_ip') or '-'):<16}"
              f"{'是' if n.get('mon') else '':<5}")

    for s in (data.get("storage") or []):
        print(f"\n存储：{s.get('name')}  {s.get('ssh_host')}")
    for r in (data.get("recorders") or []):
        print(f"录像：{r.get('name')}  关机命令：{'已配置' if r.get('shutdown_cmd') else '未配置'}")

    plan = (data.get("shutdown_plan") or {}).get("sequence") or []
    if plan:
        cp = (data.get("shutdown_plan") or {}).get("commit_point_after")
        print("\n关机顺序：")
        for p in sorted(plan, key=lambda x: x.get("order", 0)):
            mark = "  ← 提交点" if p.get("order") == cp else ""
            abort = "（可中止）" if p.get("abortable") else ""
            print(f"  {p.get('order'):>2}. {p.get('label','')}{abort}{mark}")


# ------------------------------------------------------------------ 导出

def export_env(data):
    """输出 shell 变量，供编排脚本 source，逐步替代手写主机名。"""
    nodes = data.get("nodes") or []
    by_class = {}
    for n in nodes:
        by_class.setdefault(n.get("shutdown_class"), []).append(n.get("id"))

    def q(lst):
        return " ".join(lst or [])

    print("# 由 ups-inventory export-env 生成，请勿手工编辑")
    print(f"# 快照时间：{(data.get('meta') or {}).get('generated_at','?')}")

    print(f'GPU_NODES="{q(by_class.get("gpu"))}"')
    print(f'LINUX_NODES="{q(by_class.get("generic_linux"))}"')
    print(f'CEPH_NODES="{q(by_class.get("ceph_node"))}"')

    # 带 MON 的节点（供 PROTECT_MON 逻辑参考；编排仍会自行探测，这是冗余校验）
    mon = [n["id"] for n in nodes if n.get("mon")]
    print(f'INVENTORY_MON_NODES="{q(mon)}"')

    flag = [n["id"] for n in nodes if n.get("ceph_flag_node")]
    if flag:
        print(f'CEPH_FLAG_NODE="{flag[0]}"')

    # 隔离 PVE：name|bmc_ip|user|pass（密码从 secrets 读）
    iso = []
    for n in nodes:
        if n.get("shutdown_class") == "isolated_pve":
            bmc = n.get("bmc") or {}
            iso.append(f"{n.get('id')}|{bmc.get('address','')}|{bmc.get('user','root')}|"
                       f"$(cat /etc/ups-secrets/{n.get('id')}.pass 2>/dev/null)")
    print(f'ISOLATED_PVE="{";".join(iso)}"')

    for s in (data.get("storage") or []):
        print(f'NAS_SSH_HOST="{s.get("ssh_host","")}"')
        print(f'NAS_SSH_USER="{s.get("ssh_user","admin")}"')
        break

    for r in (data.get("recorders") or []):
        print(f'NVR_SHUTDOWN_CMD="{r.get("shutdown_cmd","")}"')
        break

    ups = (data.get("ups") or [{}])[0]
    if ups.get("nut_name"):
        print(f'UPS_NAME="{ups["nut_name"]}"')
    if ups.get("nmc_ip"):
        print(f'NMC_IP="{ups["nmc_ip"]}"')
    delay = (ups.get("shutdown_policy") or {}).get("output_off_delay_s")
    if delay:
        print(f'UPS_OUTPUT_DELAY={delay}')


# ------------------------------------------------------------------ 入口

def main():
    args = sys.argv[1:]
    if not args or args[0] in ("-h", "--help"):
        print(__doc__)
        return 0

    cmd = args[0]
    path = args[1] if len(args) > 1 else DEFAULT_PATH

    if not os.path.exists(path):
        print(f"错误：快照文件不存在：{path}", file=sys.stderr)
        print("提示：先用 inventory.example.json 作为模板创建", file=sys.stderr)
        return 2

    try:
        data = load(path)
    except json.JSONDecodeError as e:
        print(f"错误：JSON 解析失败：{e}", file=sys.stderr)
        return 2

    if cmd == "validate":
        errors, warns = validate(data)
        for w in warns:
            print(f"⚠  {w}")
        for e in errors:
            print(f"✗  {e}")
        if errors:
            print(f"\n校验失败：{len(errors)} 个错误，{len(warns)} 个警告")
            return 1
        print(f"\n校验通过（{len(warns)} 个警告）")
        return 0

    if cmd == "show":
        show(data)
        return 0

    if cmd == "export-env":
        export_env(data)
        return 0

    if cmd == "gen-conf":
        print("# 以下内容由快照生成，可合并进 /etc/ups-orchestrator.conf")
        export_env(data)
        return 0

    print(f"未知命令：{cmd}", file=sys.stderr)
    return 2


if __name__ == "__main__":
    sys.exit(main())
