import io, struct, sys
sys.stdout = io.TextIOWrapper(sys.stdout.buffer, encoding="utf-8", errors="replace")
b = open(r"internal\jyproto\testdata\char_1e_1413.bin","rb").read()
def u8(o): return b[o]
def u16(o): return struct.unpack_from("<H", b, o)[0]
def u32(o): return struct.unpack_from("<I", b, o)[0]
print("==== 新布局 nOff* 验证 ====")
checks = [
    ("nOffMap 0x1E5 u32", u32(0x1E5), "地图(启动日志写的是2801)"),
    ("nOffX 0x1E9 u32", u32(0x1E9), "X(3306 或存档)"),
    ("nOffY 0x1ED u32", u32(0x1ED), "Y(976 或存档)"),
    ("nOffHP 0x1F1 u16", u16(0x1F1), "精 260"),
    ("nOffMP 0x1F5 u32", u32(0x1F5), "气 108"),
    ("nOffSP 0x1FD u16", u16(0x1FD), "神 300"),
    ("nOffInner 0x201 u32", u32(0x201), "内力 1"),
]
for n, v, want in checks:
    print("  %-22s = %-12d 期望 %s" % (n, v, want))
print("\n==== 0x1B0 .. 0x215 全 dump ====")
for o in range(0x1B0, 0x216, 16):
    print("  0x%03X  %s" % (o, " ".join("%02X" % x for x in b[o:o+16])))
print("\n==== 面板值在模板里全文搜索 ====")
import struct as st
for name, val, width in [("精260", 260, 2), ("气108", 108, 4), ("神300", 300, 2), ("内力1", 1, 4), ("学点100", 100, 2), ("杀气1", 1, 1)]:
    hits = []
    pat = st.pack("<" + ("H" if width==2 else "I" if width==4 else "B"), val)
    i = 0
    while len(hits) < 6:
        i = b.find(pat, i)
        if i < 0: break
        hits.append(hex(i)); i += 1
    print("  %-8s 出现于: %s" % (name, ", ".join(hits)))
