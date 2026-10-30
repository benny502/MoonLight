package jyproto

// 已知 S2C 命令字的载荷布局（静态导出，非猜测）。
//
// 来源：客户端 handler 里的「读包原语」序列 —— 全 186 个 handler 已由
// _re/ghidra_scripts/JYPayloadIO.java 批量抽取，明细见
// _re/out/jy_payload_io.csv 与 _re/out/decomp2/s2c_*.c，
// 结论整理在 逆向分析-12-S2C载荷布局.md。
//
// Delphi 两个原语（__fastcall，EAX/EDX/ECX 传参）：
//
//	FUN_004054c8(str, index, count, out)  取子串（index 从 1 开始）
//	FUN_00405508(&str, index, count)      删除前 count 个字符 = 游标前进
//
// 所以 handler 里的调用序列就是字段序列。

var s2cPayload = map[byte]string{
	0x02: "重复 96 字节 {u32 实体id, u16 地图, 90 字节状态块(x@+0,y@+2)}；空载荷即无操作",
	0x1E: "1字节 + u32 + u16 条数；再在偏移 (条数*5 + 0x30) 处取 0x32 字节",
	0x40: "重复 {u32 实体id + 该实体变长数据} 直到包尾",
	0x7B: "5 字节 + 6 字节（属性三连）",
	0x89: "1字节子命令：1 → u32(@2)；2 → 无参数",
	0x99: "1字节子命令 1..6；5/6 → u32 实体id + 1 字节值(@4)",
	0x9D: "12 字节（关系表一项）",
	0xA9: "1字节子命令：1 → 10字节@2 + 10字节@0xC；2 → 文本；3..214 → 二级分发表",
	0xBC: "1字节子命令 + 文本",
	0x14: "1字节子命令 + 若干变长字段（系统讯息）",
}

// S2CPayloadSpec 返回该命令字已知的载荷布局；未知返回空串。
func S2CPayloadSpec(cmd byte) string {
	return s2cPayload[cmd]
}

// s2cSpecSuffix 供 S2CDescribe 拼接布局信息。
func s2cSpecSuffix(cmd byte) string {
	if s := s2cPayload[cmd]; s != "" {
		return " | 布局: " + s
	}
	return ""
}
