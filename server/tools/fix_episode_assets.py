#!/usr/bin/env python3
# -*- coding: utf-8 -*-
"""存量项目分集资产补齐（幂等）。

背景：r50 之前 finish 的 assets 分支是 `episode.assetIds = ids`（覆盖语义），
所以老项目里往往只有做过识别的那一集有 assetIds，其余分集是 []。
新代码只在「下次识别」时才传播，老数据不补的话用户切到第 2 集仍是空白。

规则（与新代码 accumulateAssetIDs 保持一致）：
  分集按顺序遍历，维护 inheritable（前面分集已建立的资产）；
  对每个分集：
    - 已确认 assetsConfirmed=true → 保留原样，但仍把它的资产并入 inheritable
    - assetIds 非空 → 视为本集已有内容，保留（并入 inheritable）
    - assetIds 为空且未确认 → 用 inheritable 补齐
  全程剔除 removedAssetIds 与已归档资产。

只用 stdin/stdout，不引第三方库；连接参数走环境变量。
"""
import io
import json
import os
import subprocess
import sys

DB = os.environ.get("QF_DB", "qianfilm_import_test")
MYSQL = os.environ.get(
    "QF_MYSQL", r"C:\Program Files\MySQL\MySQL Server 8.0\bin\mysql.exe"
)
APPLY = "--apply" in sys.argv


def mysql(sql):
    p = subprocess.run(
        [MYSQL, "-uroot", "-p123456", "--default-character-set=utf8mb4", "-N", "--raw", "-e", sql],
        capture_output=True,
    )
    if p.returncode != 0:
        raise SystemExit(p.stderr.decode("utf-8", "replace"))
    return p.stdout.decode("utf-8", "replace")


def main():
    rows = mysql(
        "SELECT id, HEX(CAST(data AS BINARY)) FROM `%s`.projects" % DB
    ).splitlines()
    total = fixed = 0
    updates = []
    for line in rows:
        line = line.rstrip("\n")
        if not line.strip():
            continue
        pid, hexdata = line.split("\t", 1)
        total += 1
        raw = bytes.fromhex(hexdata)
        try:
            project = json.loads(raw.decode("utf-8"))
        except Exception as e:
            print("skip (bad json)", pid, e, file=sys.stderr)
            continue
        eps = project.get("episodes") or []
        assets = {a.get("id"): a for a in (project.get("assets") or []) if isinstance(a, dict)}
        archived = {aid for aid, a in assets.items() if a.get("archived")}

        inheritable = []
        changed = False
        for ep in eps:
            if not isinstance(ep, dict):
                continue
            removed = set(ep.get("removedAssetIds") or [])
            own = [x for x in (ep.get("assetIds") or []) if x in assets and x not in archived]
            confirmed = bool(ep.get("assetsConfirmed"))

            def merged_ok(ids):
                seen, out = set(), []
                for i in ids:
                    if i in seen or i in removed or i in archived or i not in assets:
                        continue
                    seen.add(i)
                    out.append(i)
                return out

            if own:
                ep["assetIds"] = merged_ok(own)
                if ep["assetIds"] != own:
                    changed = True
                inheritable = merged_ok(inheritable + ep["assetIds"])
            elif confirmed:
                pass
            else:
                # 空且未确认 → 继承
                fill = merged_ok(inheritable)
                if fill:
                    ep["assetIds"] = fill
                    changed = True
                    inheritable = merged_ok(inheritable + fill)

        if changed:
            fixed += 1
            payload = json.dumps(project, ensure_ascii=False, separators=(",", ":"))
            payload = payload.replace("\\", "\\\\").replace("'", "\\'")
            updates.append(
                "UPDATE `%s`.projects SET data='%s', version=version+1 WHERE id='%s';"
                % (DB, payload, pid)
            )
            print("fix", pid, project.get("title", "")[:30])

    print("总计项目 %d，需要补齐 %d" % (total, fixed))
    if not updates:
        return
    out = os.path.join(os.path.dirname(os.path.abspath(__file__)), "_fix_episode_assets.sql")
    with io.open(out, "w", encoding="utf-8", newline="\n") as f:
        f.write("\n".join(updates) + "\n")
    print("SQL 已写入", out, "(行数 %d)" % len(updates))
    if APPLY:
        p = subprocess.run(
            [MYSQL, "-uroot", "-p123456", "--default-character-set=utf8mb4", DB],
            stdin=open(out, "rb"),
            capture_output=True,
        )
        if p.returncode != 0:
            raise SystemExit(p.stderr.decode("utf-8", "replace"))
        print("已执行 UPDATE")
    else:
        print("演练模式，未写库；加 --apply 执行")


if __name__ == "__main__":
    main()