import io, struct
off = open(r"..\dump\official_1e_1428.bin","rb").read()
tpl = open(r"internal\jyproto\testdata\char_1e_1413.bin","rb").read()
for name, b in (("模板", tpl), ("官服", off)):
    print("==== %s（%d 字节）头部 16 字节 ====" % (name, len(b)))
    print("   ", b[:16].hex(" "))
    print("    偏移4(u16)=%d  偏移6(u16)=%d  偏移0=%d" % (
        struct.unpack_from("<H", b, 4)[0], struct.unpack_from("<H", b, 6)[0], b[0]))
    # 从偏移 8 起按 5 字节看记录
    print("    从 8 起前 6 条 (u32,u8):", [(struct.unpack_from("<I", b, 8+i*5)[0], b[8+i*5+4]) for i in range(6)])
    # 找坐标位置（用距末尾 873）
    p = len(b) - 873
    print("    距末尾 873 → 偏移 %d: 地图=%d X=%d Y=%d" % (p, *struct.unpack_from("<3I", b, p)))
