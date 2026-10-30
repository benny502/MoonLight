import io
# setup.xymap 类型改成 map[[2]uint16][]mapLink
p = r"cmd\jyserver\handlers.go"
s = open(p, encoding="utf-8").read()
s = s.replace("xymap           map[[2]uint16]mapLink // 板块移动表（源地图,目标地图）→ 落点",
              "xymap           map[[2]uint16][]mapLink // 板块移动表（源地图,目标地图）→ 多条落点（按触发点择近）")
open(p, "w", encoding="utf-8", newline="\n").write(s)

# resolveLanding 里 cands 的类型错误：确认 replace 是否生效
p2 = r"cmd\jyserver\xymap.go"
t = open(p2, encoding="utf-8").read()
import re
i = t.find("func resolveLanding")
print("resolveLanding 片段：")
print(t[i:i+700])
