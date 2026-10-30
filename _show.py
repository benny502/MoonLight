import io, re
p = r"cmd\jyserver\handlers.go"
s = open(p, encoding="utf-8").read()
i = s.find("nearestMaster(uint16(mapID), px, py)")
print(s[max(0,i-700):i+700])
