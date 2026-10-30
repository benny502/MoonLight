import io, struct, sys
sys.stdout = io.TextIOWrapper(sys.stdout.buffer, encoding="utf-8", errors="replace")
b = open(r"internal\jyproto\testdata\char_1e_1413.bin","rb").read()
S = 0x155
def u8(o): return b[o]
def u16(o): return struct.unpack_from("<H", b, o)[0]
def u32(o): return struct.unpack_from("<I", b, o)[0]
print("==== 旧偏移 + 0x155 后的验证 ====")
tbl = [
 ("offFood   0x115", 0x115, "u8", 100),
 ("offWater  0x118", 0x118, "u8", 100),
 ("offKillAura 0x119", 0x119, "u8", 1),
 ("offMoney  0x126", 0x126, "u32", 0),
 ("offAttrs  0xEB", 0xEB, "7u8", [17,24,26,19,19,20,20]),
 ("offStudyPts 0xF3", 0xF3, "u16", 100),
 ("offCombatExp 0xFD", 0xFD, "u32", 0),
 ("offHP     0xD3", 0xD3, "u16", 260),
 ("offMP     0xD7", 0xD7, "u32", 108),
 ("offSP     0xDF", 0xDF, "u16", 300),
 ("offInner  0xE3", 0xE3, "u32", 1),
 ("offAttack 0x10D", 0x10D, "u16", 0),
 ("offDefense 0x10F", 0x10F, "u16", 0),
]
for name, off, kind, want in tbl:
    o = off + S
    if kind == "u8":   got = u8(o)
    elif kind == "u16": got = u16(o)
    elif kind == "u32": got = u32(o)
    else: got = [u8(o+i) for i in range(7)]
    ok = "OK " if got == want else "XX "
    print("  %s %-20s @0x%03X  实际=%-26s 期望=%s" % (ok, name, o, got, want))
print("\n==== 0x270..0x290 dump ====")
for o in range(0x270, 0x290, 16):
    print("  0x%03X  %s" % (o, " ".join("%02X" % x for x in b[o:o+16])))
