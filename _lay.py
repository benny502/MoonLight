import io, struct, sys
sys.stdout = io.TextIOWrapper(sys.stdout.buffer, encoding="utf-8", errors="replace")
b = open(r"internal\jyproto\testdata\char_1e_1413.bin","rb").read()
print("模板长度:", len(b))
def u8(o): return b[o]
def u16(o): return struct.unpack_from("<H", b, o)[0]
def u32(o): return struct.unpack_from("<I", b, o)[0]
checks = [
    ("offFood 0x115 u8  (飽食度 100)", u8(0x115), 100),
    ("offWater 0x118 u8 (飲水度 100)", u8(0x118), 100),
    ("offKillAura 0x119 (殺氣 1)", u8(0x119), 1),
    ("offMoney 0x126 u32 (金錢 0)", u32(0x126), 0),
    ("offStudyPts 0xF3 u16 (學習點數 100)", u16(0xF3), 100),
    ("offCombatExp 0xFD u32 (實戰經驗 0)", u32(0xFD), 0),
    ("offHP 0xD3 u16 (精 260)", u16(0xD3), 260),
    ("offMP 0xD7 u32 (氣 108)", u32(0xD7), 108),
    ("offSP 0xDF u16 (神 300)", u16(0xDF), 300),
    ("offInner 0xE3 u32 (內力 1)", u32(0xE3), 1),
    ("offAttack 0x10D u16 (武器強度 0)", u16(0x10D), 0),
    ("offDefense 0x10F u16 (防具強度 0)", u16(0x10F), 0),
]
for name, got, want in checks:
    print("  %s %-40s 实际=%-8d 期望=%d" % ("OK " if got==want else "XX ", name, got, want))
print("\noffAttrs 0xEB 实际:", [u8(0xEB+i) for i in range(7)], " 期望: [17,24,26,19,19,20,20]")
print("\n0x120..0x140:")
for o in range(0x120, 0x140, 16):
    print("  0x%03X  %s" % (o, " ".join("%02X" % x for x in b[o:o+16])))
