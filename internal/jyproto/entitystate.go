package jyproto

// 实体状态（cmd 0x02）的解析与构造 —— **坐标就在这里**。
//
// 链路（客户端侧）：
//   FUN_0065e03c（0x02 handler）
//     循环 { u32 id ; u16 地图id ; FUN_007e302c 吃掉 0x5A=90 字节状态块 }
//   FUN_007e302c 把 90 字节整块 memcpy 到栈上，然后：
//     头 2 字节 → FUN_007e24e8 → 屏幕 X（内部 = 值 + 对象+0x30 的瓦片宽偏置）
//     次 2 字节 → FUN_007e24f8 → 屏幕 Y（内部 = 值 + 对象+0x4c × 3 的偏置）
//     第 5 字节起是名字等字段
//     最后一个字节 → FUN_007e29c0（尺寸/缩放，不是朝向）
//
// 实证：official_snap1 里那个 0x02 参数 288 字节 = 恰好 3×96，
//   id=60621  地图=2802  x=643 y=365
//   id=262847 地图=2802  x=110 y=370
//   id=66868  地图=2802  x=244 y=348
// 其中 2802 与 0x1E 里玩家的地图一致（京城）。

import (
	_ "embed"
	"encoding/binary"
	"fmt"
)

//go:embed testdata/entity_02.bin
var entity02Sample []byte

// EntityStateSample 返回内置的 0x02 三实体样本（参数部分，288 字节）。
func EntityStateSample() []byte {
	out := make([]byte, len(entity02Sample))
	copy(out, entity02Sample)
	return out
}

// 一条状态记录的固定长度：4(id) + 2(地图) + 90(状态块)。
const (
	entityStateLen    = 96
	entityStateBlock  = 90 // 状态块长度
	entityStateHeadXY = 4  // 状态块里 X/Y 占的字节数
)

// EntityState 是 0x02 里的一个实体状态。
//
// X/Y 是地图格子坐标；Rest 是状态块里 X/Y 之后的 86 字节（名字、外观、数值等），
// 原样保留 —— 想改坐标只动 X/Y，不必理解其余字段。
type EntityState struct {
	ID   uint32
	Map  uint16
	X, Y uint16
	Rest [entityStateBlock - entityStateHeadXY]byte
}

// ParseEntityStates 解析 cmd=0x02 的参数。
//
// 参数必须正好是 96 字节的整数倍；空参数合法（返回空切片）。
func ParseEntityStates(p []byte) ([]EntityState, error) {
	if len(p)%entityStateLen != 0 {
		return nil, fmt.Errorf("0x02 参数长度 %d 不是 %d 的整数倍（多出 %d 字节）",
			len(p), entityStateLen, len(p)%entityStateLen)
	}
	out := make([]EntityState, 0, len(p)/entityStateLen)
	for o := 0; o+entityStateLen <= len(p); o += entityStateLen {
		var e EntityState
		r := p[o:]
		e.ID = binary.LittleEndian.Uint32(r)
		e.Map = binary.LittleEndian.Uint16(r[4:])
		b := r[6:]
		e.X = binary.LittleEndian.Uint16(b)
		e.Y = binary.LittleEndian.Uint16(b[2:])
		copy(e.Rest[:], b[entityStateHeadXY:entityStateBlock])
		out = append(out, e)
	}
	return out, nil
}

// BuildEntityStates 把状态列表拼回 cmd=0x02 的参数。
func BuildEntityStates(list []EntityState) []byte {
	out := make([]byte, 0, len(list)*entityStateLen)
	for _, e := range list {
		var b4 [4]byte
		binary.LittleEndian.PutUint32(b4[:], e.ID)
		out = append(out, b4[:]...)
		var b2 [2]byte
		binary.LittleEndian.PutUint16(b2[:], e.Map)
		out = append(out, b2[:]...)
		binary.LittleEndian.PutUint16(b2[:], e.X)
		out = append(out, b2[:]...)
		binary.LittleEndian.PutUint16(b2[:], e.Y)
		out = append(out, b2[:]...)
		out = append(out, e.Rest[:]...)
	}
	return out
}

// 状态块里名字窗口的位置（相对状态块起点，即 Rest 的 -4 偏移）：
//
//	块+4  = 1 字节（客户端写到对象 +0x5d，含义未定）
//	块+5  = 1 字节长度，三份样本都是 8
//	块+6  = 16 字节窗口，客户端整块拷进名字槽（MOV CL,0x10）
//
// 依据（FUN_007e302c 汇编）：
//
//	007e3087  LEA EDX,[EBP-0x5e]   ; memcpy 目标 = 状态块起点
//	007e308a  MOV ECX,0x5a         ; 90 字节
//	007e30bb  MOV AL,[EBP-0x5a]    ; 块+4
//	007e30c7  LEA EDX,[EBP-0x59]   ; 块+5 → 名字源
//	007e310c  MOV CL,0x10          ; 16 字节拷贝进 ESI+8
const (
	restNameLen    = 1  // Rest 内：长度字节（块+5）
	restNameWindow = 2  // Rest 内：16 字节窗口起点（块+6）
	nameWindowSize = 16 //
	maxNameBytes   = 8  // 窗口里「名字」那一半（另 8 字节是称号）
)

// SetNameWindow 改写状态块里的名字窗口。
//
// name / title 都按 8 字节上限写入（Big5 原始字节），不足补 0；
// 超长返回错误而不是截断——截断会切坏 Big5 双字节。
//
// ⚠️ 这是**按样本形状**实现的：三份真实样本的块+5 都是 8，窗口里是
// 「4 字名字 + 4 字称号」。客户端到底按长度字节读还是按固定 16 字节读，
// 目前无法从静态代码完全确定，需要在客户端里实测一次（见 逆向分析-17 第四节）。
func (e *EntityState) SetNameWindow(name, title []byte) error {
	if len(name) > maxNameBytes {
		return fmt.Errorf("名字 %d 字节，超过窗口一半（%d 字节 / 4 个 Big5 字）",
			len(name), maxNameBytes)
	}
	if len(title) > maxNameBytes {
		return fmt.Errorf("称号 %d 字节，超过窗口一半（%d 字节 / 4 个 Big5 字）",
			len(title), maxNameBytes)
	}
	e.Rest[restNameLen] = maxNameBytes // 与样本一致
	for i := 0; i < nameWindowSize; i++ {
		e.Rest[restNameWindow+i] = 0
	}
	copy(e.Rest[restNameWindow:], name)
	copy(e.Rest[restNameWindow+maxNameBytes:], title)
	return nil
}

// NameWindow 返回当前状态块里的名字窗口（16 字节）。
func (e *EntityState) NameWindow() []byte {
	out := make([]byte, nameWindowSize)
	copy(out, e.Rest[restNameWindow:restNameWindow+nameWindowSize])
	return out
}

// 状态块（90 字节）的完整字段表 —— 全部由 FUN_007e302c 的汇编逐条对出。
//
// 「块偏移」是相对状态块起点（= Rest 的 -4）；「对象偏移」是客户端写在实体对象上的位置。
// 语义一列：✅ = 已由数据/调用链确认，？ = 推断，未解 = 只知其去向。
//
//	块偏移  宽度  对象偏移        语义
//	0x00    u16   —              ✅ 屏幕 X（+瓦片偏置 obj+0x30）
//	0x02    u16   —              ✅ 屏幕 Y（+偏置 obj+0x4c×3）
//	0x04    u8    obj+0x5d       ？
//	0x05    1+16  子对象+0x08     ✅ 名字窗口（长度 + 名字/称号）
//	0x16    16    子对象+0x19     ？原样拷贝（不走字符串转换）
//	0x27    u16   子对象+0x2a     ？查表→8 字节串→子对象+0x2c（像外观资源名）
//	0x29    u16   子对象+0x3e     ？查表→20 字节串→子对象+0x40
//	0x2b    u16   子对象+0x56     ？
//	0x2d    u8    子对象+0x58     ？
//	0x2e    u8    子对象+0x59     ？
//	0x2f    u16   obj+0x134       ？
//	0x31    u16   obj+0x139       ？
//	0x33    u16   obj+0x13e       ？
//	0x35    u16   obj+0x70（-2000）？像「年」（样本 3000 → 1000）
//	0x37    u8    obj+0x74        ？像「月」
//	0x38    u8    obj+0x14c       ？
//	0x39    u8    obj+0x14d       ？
//	0x3a    u8    obj+0x14e       ？
//	0x3b    u8    obj+0x14f       ？
//	0x3c    u16   obj+0x170 子对象 ？非 0 才建（带 id 的 UI 子对象）
//	0x3e    u8    obj+0xa4/0xa8   ？只对别人设（像阵营/关系颜色）
//	0x3f    u16   obj+0x174 子对象 ？
//	0x41    11    （字符串）      ？非 0 时作为上面那个子对象的文本
//	0x4c    u16   obj+0x184 子对象 ？
//	0x4e    11    （字符串）      ？非 0 时作为上面那个子对象的文本
//	0x59    u8    obj+0x44/0x0c   ✅ 尺寸：obj+0x44=(v-20)*14+260，obj+0xc=26000/尺寸（上限 100）
//
// 另有两处常量写入：obj+0x148 = 100，末尾 FUN_007e25fc(obj,0,0,100,8)。
const (
	StateOffX        = 0x00
	StateOffY        = 0x02
	StateOffB4       = 0x04
	StateOffNameLen  = 0x05
	StateOffRaw16    = 0x16
	StateOffLook1    = 0x27
	StateOffLook2    = 0x29
	StateOffLook3    = 0x2B
	StateOffB2D      = 0x2D
	StateOffB2E      = 0x2E
	StateOffV2F      = 0x2F
	StateOffV31      = 0x31
	StateOffV33      = 0x33
	StateOffYear     = 0x35 // 客户端减 2000 后存 obj+0x70
	StateOffMonth    = 0x37
	StateOffAttr0    = 0x38 // 4 个 u8 连续
	StateOffWidgetA  = 0x3C
	StateOffRelation = 0x3E
	StateOffWidgetB  = 0x3F
	StateOffStrB     = 0x41 // 11 字节窗口
	StateOffWidgetC  = 0x4C
	StateOffStrC     = 0x4E // 11 字节窗口
	StateOffSize     = 0x59
)

// stateBlockLen 是状态块长度；Rest 从块+4 开始，所以 Rest 内的下标 = 块偏移 - 4。
const stateBlockLen = entityStateBlock

// blockAt 返回状态块的第 off 字节（越界返回 0 并报告 false）。
func (e *EntityState) blockAt(off int) (byte, bool) {
	if off < entityStateHeadXY {
		// X/Y 在结构体字段里，不在 Rest 里
		switch off {
		case 0:
			return byte(e.X), true
		case 1:
			return byte(e.X >> 8), true
		case 2:
			return byte(e.Y), true
		case 3:
			return byte(e.Y >> 8), true
		}
		return 0, false
	}
	if off >= stateBlockLen {
		return 0, false
	}
	return e.Rest[off-entityStateHeadXY], true
}

// At 返回状态块第 off 字节；越界返回 0。
func (e *EntityState) At(off int) byte {
	b, _ := e.blockAt(off)
	return b
}

// SetAt 写状态块第 off 字节；越界返回错误。
func (e *EntityState) SetAt(off int, v byte) error {
	if off < entityStateHeadXY || off >= stateBlockLen {
		return fmt.Errorf("状态块偏移 0x%02X 越界（X/Y 请用 X、Y 字段，或 0x04..0x%02X）",
			off, stateBlockLen-1)
	}
	e.Rest[off-entityStateHeadXY] = v
	return nil
}

// U16At 读状态块的小端 u16。
func (e *EntityState) U16At(off int) uint16 {
	lo, _ := e.blockAt(off)
	hi, _ := e.blockAt(off + 1)
	return uint16(lo) | uint16(hi)<<8
}

// SetU16At 写状态块的小端 u16。
func (e *EntityState) SetU16At(off int, v uint16) error {
	if err := e.SetAt(off, byte(v)); err != nil {
		return err
	}
	return e.SetAt(off+1, byte(v>>8))
}
