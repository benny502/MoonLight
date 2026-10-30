import io
p = r"internal\jyproto\chardata_patch.go"
s = open(p, encoding="utf-8").read()
print(s[:2600])
