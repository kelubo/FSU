#!/usr/bin/env python3
# -*- coding: utf-8 -*-
"""
UPS 编排 · 资产快照工具

作用
----
编排需要"关哪些机器、按什么顺序关"。这份清单由 FSU/CMDB 导出成本地快照，
编排只读本地副本，断电时完全不联网。

两种存储后端
------------
  .db / .sqlite / .sqlite3   → SQLite（推荐，结构化、可查询）
  .json                      → JSON（人可读、便于 diff 与手工修改）

SQLite 是主存储；需要人工查看或做 diff 时用 `export-json` 导出。

用法
----
  ups-inventory init        <文件.db> [--from 来源.json]   建库
  ups-inventory import      <文件.db> <来源.json>          从 JSON 导入
  ups-inventory export-json <文件.db> [输出.json]          导出为 JSON
  ups-inventory validate    [文件]                         校验格式与内容
  ups-inventory show        [文件]                         人类可读展示
  ups-inventory export-env  [文件]                         输出 shell 变量

默认路径：/var/lib/ups-orchestrator/inventory.db
"""

import json
import os
import sqlite3
import sys
from datetime import datetime

DEFAULT_PATH = "/var/lib/ups-orchestrator/inventory.db"

SQLITE_EXTS = (".db", ".sqlite", ".sqlite3")

VALID_CLASSES = {
    "gpu", "generic_linux", "isolated_pve",
    "ceph_node", "nas", "nvr",
    "ceph_guests", "ceph_verify", "ceph_flags", "ups_output",
}
NODE_CLASSES = {"gpu", "generic_linux", "isolated_pve", "ceph_node"}

# 建表语句
# 设计原则：
#   - 字段与 inventory.json 一一对应，便于互转
#   - 不加外键：数据来自外部导出，坏数据在 import/validate 阶段拦
#   - 存 generated_at，用于判断快照新旧
SCHEMA = """
CREATE TABLE IF NOT EXISTS meta (
    key   TEXT PRIMARY KEY,
    value TEXT
);

CREATE TABLE IF NOT EXISTS ups (
    id              TEXT PRIMARY KEY,
    name            TEXT,
    model           TEXT,
    capacity_va     INTEGER,
    capacity_w      INTEGER,
    power_factor    REAL,
    nmc_ip          TEXT,
    nut_name        TEXT,
    output_segments INTEGER DEFAULT 0,
    output_note     TEXT,
    bat_cells           INTEGER,
    bat_vpercell        INTEGER,
    bat_ah              INTEGER,
    bat_dcbus_v         INTEGER,
    bat_energy_wh       INTEGER,
    low_battery_percent INTEGER,
    output_off_delay_s  INTEGER
);

CREATE TABLE IF NOT EXISTS rooms (
    id       TEXT PRIMARY KEY,
    name     TEXT,
    building TEXT,
    floor    TEXT,
    ups_id   TEXT
);

CREATE TABLE IF NOT EXISTS racks (
    id        TEXT PRIMARY KEY,
    code      TEXT,
    room_id   TEXT,
    height_u  INTEGER,
    note      TEXT
);

CREATE TABLE IF NOT EXISTS nodes (
    id              TEXT PRIMARY KEY,
    hostname        TEXT,
    mgmt_ip         TEXT,
    role            TEXT,
    shutdown_class  TEXT NOT NULL,
    rack_id         TEXT,
    rack_u          INTEGER,
    ups_id          TEXT,
    mon             INTEGER DEFAULT 0,
    ceph_flag_node  INTEGER DEFAULT 0,
    os              TEXT,
    notes           TEXT,
    bmc_type        TEXT,
    bmc_address     TEXT,
    bmc_user        TEXT,
    bmc_auth_ref    TEXT
);

CREATE TABLE IF NOT EXISTS storage (
    id           TEXT PRIMARY KEY,
    name         TEXT,
    role         TEXT,
    ssh_host     TEXT,
    ssh_user     TEXT,
    rack_id      TEXT,
    ups_id       TEXT,
    shutdown_cmd TEXT,
    notes        TEXT
);

CREATE TABLE IF NOT EXISTS recorders (
    id           TEXT PRIMARY KEY,
    name         TEXT,
    role         TEXT,
    rack_id      TEXT,
    ups_id       TEXT,
    shutdown_cmd TEXT,
    notes        TEXT
);

CREATE TABLE IF NOT EXISTS shutdown_plan (
    seq_order  INTEGER PRIMARY KEY,
    class      TEXT,
    label      TEXT,
    abortable  INTEGER DEFAULT 0
);

CREATE INDEX IF NOT EXISTS idx_nodes_class ON nodes(shutdown_class);
CREATE INDEX IF NOT EXISTS idx_nodes_mon   ON nodes(mon);
CREATE INDEX IF NOT EXISTS idx_nodes_rack  ON nodes(rack_id);
CREATE INDEX IF NOT EXISTS idx_nodes_ups   ON nodes(ups_id);
"""


# ============================================================ 后端判定

def is_sqlite(path):
    return path.lower().endswith(SQLITE_EXTS)


def load_json(path):
    with open(path, encoding="utf-8") as f:
        return json.load(f)


def load_sqlite(path):
    """从 SQLite 读回与 JSON 同构的 dict，复用同一套校验与展示逻辑。"""
    conn = sqlite3.connect(f"file:{path}?mode=ro", uri=True)
    conn.row_factory = sqlite3.Row
    try:
        data = {"$schema": "ups-inventory-v1"}

        meta = {r["key"]: r["value"] for r in conn.execute("SELECT key,value FROM meta")}

        # site 以 site_ 前缀存在 meta 里
        site = {}
        for k in [k for k in meta if k.startswith("site_")]:
            site[k[5:]] = meta.pop(k)
        data["site"] = site
        data["meta"] = meta

        ups_list = []
        for r in conn.execute("SELECT * FROM ups"):
            ups_list.append({
                "id": r["id"], "name": r["name"], "model": r["model"],
                "capacity_va": r["capacity_va"], "capacity_w": r["capacity_w"],
                "power_factor": r["power_factor"],
                "nmc_ip": r["nmc_ip"], "nut_name": r["nut_name"],
                "output_segments": bool(r["output_segments"]),
                "output_note": r["output_note"],
                "battery": {
                    "cells": r["bat_cells"], "voltage_per_cell": r["bat_vpercell"],
                    "capacity_ah": r["bat_ah"], "dc_bus_v": r["bat_dcbus_v"],
                    "energy_wh": r["bat_energy_wh"],
                },
                "shutdown_policy": {
                    "low_battery_percent": r["low_battery_percent"],
                    "output_off_delay_s": r["output_off_delay_s"],
                },
            })
        data["ups"] = ups_list

        data["rooms"] = [
            {"id": r["id"], "name": r["name"], "building": r["building"],
             "floor": r["floor"], "ups_id": r["ups_id"]}
            for r in conn.execute("SELECT * FROM rooms")
        ]

        data["racks"] = [
            {"id": r["id"], "code": r["code"], "room_id": r["room_id"],
             "height_u": r["height_u"], "note": r["note"]}
            for r in conn.execute("SELECT * FROM racks")
        ]

        nodes = []
        for r in conn.execute("SELECT * FROM nodes"):
            n = {
                "id": r["id"], "hostname": r["hostname"], "mgmt_ip": r["mgmt_ip"],
                "role": r["role"], "shutdown_class": r["shutdown_class"],
                "rack_id": r["rack_id"], "rack_u": r["rack_u"], "ups_id": r["ups_id"],
                "mon": bool(r["mon"]), "ceph_flag_node": bool(r["ceph_flag_node"]),
                "os": r["os"], "notes": r["notes"],
            }
            if r["bmc_address"]:
                n["bmc"] = {
                    "type": r["bmc_type"], "address": r["bmc_address"],
                    "user": r["bmc_user"], "auth_ref": r["bmc_auth_ref"],
                }
            nodes.append(n)
        data["nodes"] = nodes

        data["storage"] = [
            {"id": r["id"], "name": r["name"], "role": r["role"],
             "ssh_host": r["ssh_host"], "ssh_user": r["ssh_user"],
             "rack_id": r["rack_id"], "ups_id": r["ups_id"],
             "shutdown_cmd": r["shutdown_cmd"], "notes": r["notes"]}
            for r in conn.execute("SELECT * FROM storage")
        ]

        data["recorders"] = [
            {"id": r["id"], "name": r["name"], "role": r["role"],
             "rack_id": r["rack_id"], "ups_id": r["ups_id"],
             "shutdown_cmd": r["shutdown_cmd"], "notes": r["notes"]}
            for r in conn.execute("SELECT * FROM recorders")
        ]

        seq = [
            {"order": r["seq_order"], "class": r["class"],
             "label": r["label"], "abortable": bool(r["abortable"])}
            for r in conn.execute("SELECT * FROM shutdown_plan ORDER BY seq_order")
        ]
        cp_raw = data["meta"].pop("commit_point_after", None)
        data["shutdown_plan"] = {
            "sequence": seq,
            "commit_point_after": int(cp_raw) if cp_raw not in (None, "") else None,
        }
        return data
    finally:
        conn.close()


def load(path):
    return load_sqlite(path) if is_sqlite(path) else load_json(path)


# ============================================================ 写入 SQLite

def write_sqlite(path, data):
    """把 JSON 结构写入 SQLite（全量覆盖）。"""
    parent = os.path.dirname(os.path.abspath(path))
    if parent:
        os.makedirs(parent, exist_ok=True)

    conn = sqlite3.connect(path)
    try:
        conn.executescript(SCHEMA)

        for t in ("meta", "ups", "rooms", "racks", "nodes",
                  "storage", "recorders", "shutdown_plan"):
            conn.execute(f"DELETE FROM {t}")

        meta = dict(data.get("meta") or {})
        meta.setdefault("generated_at",
                        datetime.now().astimezone().isoformat(timespec="seconds"))
        meta.setdefault("generator", "ups-inventory")

        # meta.site 与顶层 site 重复，去掉免得导出时出现两份
        meta.pop("site", None)
        for k, v in (data.get("site") or {}).items():
            meta[f"site_{k}"] = "" if v is None else str(v)

        plan = data.get("shutdown_plan") or {}
        if plan.get("commit_point_after") is not None:
            meta["commit_point_after"] = str(plan["commit_point_after"])

        conn.executemany(
            "INSERT INTO meta(key,value) VALUES(?,?)",
            [(k, "" if v is None else str(v)) for k, v in meta.items()],
        )

        for u in (data.get("ups") or []):
            b = u.get("battery") or {}
            sp = u.get("shutdown_policy") or {}
            conn.execute(
                """INSERT INTO ups(id,name,model,capacity_va,capacity_w,power_factor,
                       nmc_ip,nut_name,output_segments,output_note,
                       bat_cells,bat_vpercell,bat_ah,bat_dcbus_v,bat_energy_wh,
                       low_battery_percent,output_off_delay_s)
                   VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)""",
                (u.get("id"), u.get("name"), u.get("model"),
                 u.get("capacity_va"), u.get("capacity_w"), u.get("power_factor"),
                 u.get("nmc_ip"), u.get("nut_name"),
                 1 if u.get("output_segments") else 0, u.get("output_note"),
                 b.get("cells"), b.get("voltage_per_cell"), b.get("capacity_ah"),
                 b.get("dc_bus_v"), b.get("energy_wh"),
                 sp.get("low_battery_percent"), sp.get("output_off_delay_s")),
            )

        for r in (data.get("rooms") or []):
            conn.execute(
                "INSERT INTO rooms(id,name,building,floor,ups_id) VALUES(?,?,?,?,?)",
                (r.get("id"), r.get("name"), r.get("building"),
                 None if r.get("floor") is None else str(r.get("floor")),
                 r.get("ups_id")))

        for r in (data.get("racks") or []):
            conn.execute(
                "INSERT INTO racks(id,code,room_id,height_u,note) VALUES(?,?,?,?,?)",
                (r.get("id"), r.get("code"), r.get("room_id"),
                 r.get("height_u"), r.get("note")))

        for n in (data.get("nodes") or []):
            bmc = n.get("bmc") or {}
            conn.execute(
                """INSERT INTO nodes(id,hostname,mgmt_ip,role,shutdown_class,rack_id,rack_u,
                       ups_id,mon,ceph_flag_node,os,notes,bmc_type,bmc_address,bmc_user,bmc_auth_ref)
                   VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)""",
                (n.get("id"), n.get("hostname"), n.get("mgmt_ip"), n.get("role"),
                 n.get("shutdown_class"), n.get("rack_id"), n.get("rack_u"),
                 n.get("ups_id"), 1 if n.get("mon") else 0,
                 1 if n.get("ceph_flag_node") else 0, n.get("os"), n.get("notes"),
                 bmc.get("type"), bmc.get("address"), bmc.get("user"), bmc.get("auth_ref")),
            )

        for s in (data.get("storage") or []):
            conn.execute(
                """INSERT INTO storage(id,name,role,ssh_host,ssh_user,rack_id,ups_id,shutdown_cmd,notes)
                   VALUES(?,?,?,?,?,?,?,?,?)""",
                (s.get("id"), s.get("name"), s.get("role"), s.get("ssh_host"),
                 s.get("ssh_user"), s.get("rack_id"), s.get("ups_id"),
                 s.get("shutdown_cmd"), s.get("notes")),
            )

        for x in (data.get("recorders") or []):
            conn.execute(
                "INSERT INTO recorders(id,name,role,rack_id,ups_id,shutdown_cmd,notes) VALUES(?,?,?,?,?,?,?)",
                (x.get("id"), x.get("name"), x.get("role"), x.get("rack_id"),
                 x.get("ups_id"), x.get("shutdown_cmd"), x.get("notes")),
            )

        for p in (plan.get("sequence") or []):
            conn.execute(
                "INSERT INTO shutdown_plan(seq_order,class,label,abortable) VALUES(?,?,?,?)",
                (p.get("order"), p.get("class"), p.get("label"),
                 1 if p.get("abortable") else 0),
            )

        conn.commit()
    finally:
        conn.close()


# ============================================================ 校验

def validate(data):
    errors, warns = [], []

    if data.get("$schema") != "ups-inventory-v1":
        errors.append(f"$schema 应为 ups-inventory-v1，实际 {data.get('$schema')!r}")

    meta = data.get("meta") or {}
    if not meta.get("generated_at"):
        errors.append("meta.generated_at 缺失（无法判断快照新旧）")
    else:
        try:
            ts = datetime.fromisoformat(str(meta["generated_at"]))
            age = (datetime.now(ts.tzinfo) - ts).days
            if age > 7:
                warns.append(f"快照已 {age} 天未更新，编排会照常使用但建议刷新")
        except Exception:
            warns.append(f"meta.generated_at 时间格式无法解析：{meta.get('generated_at')}")

    ups_list = data.get("ups") or []
    if not ups_list:
        errors.append("ups 为空：编排需要知道 UPS 容量与电池配置")
    for u in ups_list:
        for k in ("id", "capacity_va", "capacity_w"):
            if not u.get(k):
                errors.append(f"ups[{u.get('id','?')}] 缺少字段 {k}")
        bat = u.get("battery") or {}
        if not bat.get("capacity_ah"):
            warns.append(f"ups[{u.get('id')}] 未提供 battery.capacity_ah，续航无法估算")

    nodes = data.get("nodes") or []
    if not nodes:
        errors.append("nodes 为空：没有可关的机器，快照无意义")

    seen = set()
    for n in nodes:
        nid = n.get("id")
        if not nid:
            errors.append("存在缺少 id 的节点")
            continue
        if nid in seen:
            errors.append(f"节点 id 重复：{nid}")
        seen.add(nid)

        cls = n.get("shutdown_class")
        if cls not in VALID_CLASSES:
            errors.append(f"节点 {nid} 的 shutdown_class={cls!r} 不合法")
        elif cls not in NODE_CLASSES:
            errors.append(f"节点 {nid} 的 shutdown_class={cls!r} 不是机器类")

        if cls == "isolated_pve":
            if not (n.get("bmc") or {}).get("address"):
                errors.append(f"隔离 PVE 节点 {nid} 缺少 bmc.address（无法带外关机）")
        elif not n.get("mgmt_ip"):
            warns.append(f"节点 {nid} 无 mgmt_ip，将无法通过 SSH 关机")

        if n.get("ceph_flag_node") and cls != "ceph_node":
            warns.append(f"节点 {nid} 标记 ceph_flag_node 但类别不是 ceph_node")

    ceph_nodes = [n["id"] for n in nodes if n.get("shutdown_class") == "ceph_node"]
    mon_nodes = [n["id"] for n in nodes if n.get("mon")]
    if ceph_nodes and not mon_nodes:
        warns.append("没有节点标记 mon=true：MON 保护将失效，请确认")

    for s in (data.get("storage") or []):
        if not s.get("ssh_host"):
            warns.append(f"storage[{s.get('id')}] 无 ssh_host，无法远程关机")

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


# ============================================================ 呈现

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


def export_env(data):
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

    mon = [n["id"] for n in nodes if n.get("mon")]
    print(f'INVENTORY_MON_NODES="{q(mon)}"')

    flag = [n["id"] for n in nodes if n.get("ceph_flag_node")]
    if flag:
        print(f'CEPH_FLAG_NODE="{flag[0]}"')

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


# ============================================================ 入口

def main():
    args = sys.argv[1:]
    if not args or args[0] in ("-h", "--help"):
        print(__doc__)
        return 0

    cmd = args[0]

    if cmd == "init":
        if len(args) < 2:
            print("用法：ups-inventory init <文件.db> [--from 来源.json]", file=sys.stderr)
            return 2
        target = args[1]
        src = None
        if "--from" in args:
            i = args.index("--from")
            if i + 1 < len(args):
                src = args[i + 1]
        if src:
            if not os.path.exists(src):
                print(f"错误：来源不存在：{src}", file=sys.stderr)
                return 2
            data = load_json(src)
        else:
            data = {
                "$schema": "ups-inventory-v1",
                "meta": {"generated_at":
                         datetime.now().astimezone().isoformat(timespec="seconds"),
                         "generator": "ups-inventory-init",
                         "source": "manual", "site": "主机房"},
                "site": {"name": "主机房", "location": ""},
                "ups": [], "rooms": [], "racks": [], "nodes": [],
                "storage": [], "recorders": [],
                "shutdown_plan": {"sequence": [], "commit_point_after": None},
            }
        write_sqlite(target, data)
        print(f"已创建：{target}")
        print(f"节点数：{len(data.get('nodes') or [])}")
        return 0

    if cmd == "import":
        if len(args) < 3:
            print("用法：ups-inventory import <目标.db> <来源.json>", file=sys.stderr)
            return 2
        target, src = args[1], args[2]
        if not os.path.exists(src):
            print(f"错误：来源不存在：{src}", file=sys.stderr)
            return 2
        data = load_json(src)
        write_sqlite(target, data)
        print(f"已导入 {src} → {target}")
        print(f"节点数：{len(data.get('nodes') or [])}")
        return 0

    if cmd in ("export-json", "export"):
        path = args[1] if len(args) > 1 else DEFAULT_PATH
        if not os.path.exists(path):
            print(f"错误：文件不存在：{path}", file=sys.stderr)
            return 2
        data = load(path)
        out = json.dumps(data, ensure_ascii=False, indent=2)
        if len(args) > 2:
            with open(args[2], "w", encoding="utf-8", newline="\n") as f:
                f.write(out + "\n")
            print(f"已导出：{args[2]}")
        else:
            print(out)
        return 0

    path = args[1] if len(args) > 1 else DEFAULT_PATH
    if not os.path.exists(path):
        print(f"错误：快照文件不存在：{path}", file=sys.stderr)
        print("提示：ups-inventory init <文件.db> --from inventory.example.json",
              file=sys.stderr)
        return 2

    try:
        data = load(path)
    except json.JSONDecodeError as e:
        print(f"错误：JSON 解析失败：{e}", file=sys.stderr)
        return 2
    except sqlite3.DatabaseError as e:
        print(f"错误：SQLite 读取失败：{e}", file=sys.stderr)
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
