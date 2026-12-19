package jyproto

import (
	"encoding/binary"
	"fmt"
)

// charMoneyFromEnd 是 0x1E 载荷里金钱（u32 小端）距**包尾**的字节数。
//
// 定法（2026-10-30 用游戏内角色面板反推，13 个字段逐一核对）：
//
//	1413 模板 → 0x27B     1413-778 = 635 = 0x27B
//	1428 官服 → 0x28A     1428-778 = 650 = 0x28A
//
// 之前用的绝对偏移 0x0126 是错的：整套字段其实整体偏移了 0x155，
// 实测 `旧偏移 + 0x155` 后 13 个字段里 12 个精确吻合：
//
//	offFood 0x115→0x26A=100   offHP    0xD3→0x228=260
//	offWater 0x118→0x26D=100  offMP    0xD7→0x22C=108
//	offKillAura 0x119→0x26E=1 offInner 0xE3→0x238=1
//	offAttrs 0xEB→0x240=[17,24,26,19,19,20,20]
//	offStudyPts 0xF3→0x248=100  offMoney 0x126→0x27B
const charMoneyFromEnd = 778

// 1413 字节新布局（免费服当前版本）里几个**定宽槽**的偏移。
//
// 全部取自官服真实 0x1E 包（internal/jyproto/testdata/char_1e_1413.bin）实测：
//
//	0x1FA  名称槽 17 字节 = 1 字节长度 + 16 字节数据（最多 8 个汉字）
//	0x20B  外号槽 11 字节 = 1 字节长度 + 10 字节数据（最多 5 个汉字）
//	0x21C  地图 u32 │ X u32 │ Y u32
//
// 三条硬约束（改坏了客户端会卡死，实测过两次）：
//  1. 块总长绝对不能变 —— 槽是定宽的，只改槽内字节与长度字节
//  2. 槽内多余字节必须用 0x00 填充（用空格会显示成 '$'）
//  3. 长度字节要跟着实际字节数改
//
// 关键：这些槽的位置是**相对包末尾**固定的，不是绝对偏移。
//
// 0x1E 里有一段长度可变的「列表」（实测每条 5 字节 = u32 值 + 0xC8），
// 角色身上东西越多，这段越长，后面的名字/称号/坐标就整体后移。
// 官服实测：1413 字节的角色坐标在 540；1428 字节的角色坐标在 555；
// 两者都是「距末尾 873 字节」。
const (
	// CharGameTimeOff 是 0x1E 载荷里游戏时间计数器的偏移（u32 LE）。
	//
	// 客户端 S→C 0x1E handler FUN_00661734 从偏移 1 读 4 字节
	// （FUN_004054c8(local_8,1,4) → FUN_00534dfc → FUN_00717074）设为全局时钟初值；
	// 计数单位 = 刻，1 刻 = 75000ms（FUN_00717074 的 uVar1*75000），
	// 96 刻 = 1 游戏日 = 2 小时真实时间（客户端串「遊戲時間1日等於真實時間2小時」）。
	// 真模板 char_1e_1413.bin 此值为 3403575 = 6月24日 戌时7刻，与用户观察一致。
	CharGameTimeOff = 1

	// 距末尾的偏移（从尾部倒着数）
	CharPosFromEnd   = 873 // 坐标：len-873
	CharTitleFromEnd = 890 // 外号：len-890  (1413-0x20B)
	CharNameFromEnd  = 907 // 名称：len-907  (1413-0x1FA)

	// 兼容旧代码的绝对偏移（仅在 1413 字节包上成立）
	CharNameSlotOff  = 0x1FA
	CharNameDataLen  = 16 // 数据区，不含长度字节
	CharTitleSlotOff = 0x20B
	CharTitleDataLen = 10
	CharPosOff       = 0x21C

	// MinCharDataNew 是能安全打补丁的最小长度。
	//
	// 取 1400 而不是"刚好覆盖坐标字段"（552）：因为旧布局也有 1199 字节，
	// 用 552 挡不住它；实测三种长度是 1189/1358/1413，只有 1413 这套能用本文件的偏移。
	MinCharDataNew = 1400

	// 下面几个字段同样按**距包尾**定位，与包总长无关。定宽块顺序见
	// docs/登录流程.md「0x1E 新布局」：七维 len-837 → 自宫 1 → 学点 u16 →
	// 00×8 → 实战 u32(len-819) → … → 金钱 u32(len-778) → 名声 u32 →
	// 00×42 → 上线时间 → 月 → 日 → 2B → 性别(len-720) → 门派 1 → 00 →
	// 师承 u16 → 00×6 → 历练 u32 → … → 门技 1 → 门技经验 u32。
	//
	// 官服样本 char_1e_official_1428.bin 实测读出：学点 98、门派 23（全真）、
	// 师承 23005（丘处机）、门技 1，与 cmd/jyserver/data/师傅.csv 的 23000 段吻合。
	// 旧布局（1199 字节）没有这套距尾偏移，读取前必须过 MinCharDataStatus。
	CharStudyPtsFromEnd  = 829
	CharSectFromEnd      = 719
	CharMasterFromEnd    = 717
	CharDoorSkillFromEnd = 699 // 门技等级 u8
	CharDoorExpFromEnd   = 698 // 门技熟练度 u32

	// MinCharDataStatus 是读门派/师承/学点的最小载荷长度。
	// 官服新布局实测最短 1358 字节，取 1300 可挡住 1199 字节旧布局。
	MinCharDataStatus = 1300
)

// CharPatch 描述要改哪些字段；零值表示不动。
type CharPatch struct {
	Name     []byte  // Big5 原始字节；nil = 不改
	Title    []byte  // Big5 原始字节；nil = 不改
	Map      *uint32 // nil = 不改
	X, Y     *uint32
	Money    *uint32 // 金钱（偏移 0x0126，u32）；nil = 不改
	GameTime *uint32 // 游戏时间计数器（偏移 1，u32 LE，单位「刻」）；nil = 不改
}

// Empty 报告这次补丁是否什么都没改。
func (p CharPatch) Empty() bool {
	return p.Name == nil && p.Title == nil && p.Map == nil && p.X == nil && p.Y == nil && p.Money == nil && p.GameTime == nil
}

// PatchCharData 在 0x1E 载荷上打补丁，返回**新切片**（不修改传入的模板）。
//
// 布局必须已经是新布局（长度 ≥ MinCharDataNew）；旧布局请走 BuildCharData。
func PatchCharData(raw []byte, p CharPatch) ([]byte, error) {
	if len(raw) < MinCharDataNew {
		return nil, fmt.Errorf("载荷只有 %d 字节，新布局至少要 %d 字节（旧布局 1199/1358 请用 BuildCharData）",
			len(raw), MinCharDataNew)
	}
	out := make([]byte, len(raw))
	copy(out, raw)

	// 游戏时间计数器在载荷开头，绝对偏移 1，不受中段变长列表影响。
	if p.GameTime != nil {
		binary.LittleEndian.PutUint32(out[CharGameTimeOff:], *p.GameTime)
	}

	// 按包长动态算槽位：长度可变的列表会把后面整体推后
	nameOff := len(out) - CharNameFromEnd
	titleOff := len(out) - CharTitleFromEnd
	posOff := len(out) - CharPosFromEnd
	if nameOff < 0 || titleOff < 0 || posOff < 0 {
		return nil, fmt.Errorf("载荷 %d 字节太短，无法定位槽位", len(out))
	}

	if p.Name != nil {
		if err := writeSlot(out, nameOff, CharNameDataLen, p.Name); err != nil {
			return nil, fmt.Errorf("名称: %w", err)
		}
	}
	if p.Title != nil {
		if err := writeSlot(out, titleOff, CharTitleDataLen, p.Title); err != nil {
			return nil, fmt.Errorf("外号: %w", err)
		}
	}
	if p.Money != nil {
		off := len(out) - charMoneyFromEnd
		if off >= 0 && off+4 <= len(out) {
			binary.LittleEndian.PutUint32(out[off:], *p.Money)
		}
	}
	if p.Map != nil {
		putU32LE(out, posOff, *p.Map)
	}
	if p.X != nil {
		putU32LE(out, posOff+4, *p.X)
	}
	if p.Y != nil {
		putU32LE(out, posOff+8, *p.Y)
	}
	return out, nil
}

// writeSlot 写一个「1 字节长度 + 定宽数据」的槽，空余部分用 0x00 填。
func writeSlot(buf []byte, off, dataLen int, data []byte) error {
	if len(data) > dataLen {
		return fmt.Errorf("最多 %d 字节（%d 个汉字），实际 %d 字节",
			dataLen, dataLen/2, len(data))
	}
	if off+1+dataLen > len(buf) {
		return fmt.Errorf("偏移 0x%X 越界（载荷 %d 字节）", off, len(buf))
	}
	buf[off] = byte(len(data))
	for i := 0; i < dataLen; i++ {
		if i < len(data) {
			buf[off+1+i] = data[i]
		} else {
			buf[off+1+i] = 0x00 // 约束 2：必须补 0，不能补空格
		}
	}
	return nil
}

func putU32LE(buf []byte, off int, v uint32) {
	buf[off] = byte(v)
	buf[off+1] = byte(v >> 8)
	buf[off+2] = byte(v >> 16)
	buf[off+3] = byte(v >> 24)
}

// ReadCharSlots 读回名称/外号/地图坐标，用于自检与测试。
//
// 槽位位置一律按**包尾相对偏移**定位：0x1E 中段有一段随角色变化的变长列表，
// 1413/1428/1488 字节的包名字槽并不在同一个绝对偏移，但距包尾恒为 907/890/873。
func ReadCharSlots(raw []byte) (name, title string, mapID, x, y uint32, err error) {
	if len(raw) < MinCharDataNew {
		return "", "", 0, 0, 0, fmt.Errorf("载荷太短（%d 字节）", len(raw))
	}
	nameOff := len(raw) - CharNameFromEnd
	titleOff := len(raw) - CharTitleFromEnd
	posOff := len(raw) - CharPosFromEnd
	if nameOff < 0 || titleOff < 0 || posOff < 0 ||
		nameOff+1 > titleOff || titleOff+1 > posOff || posOff+12 > len(raw) {
		return "", "", 0, 0, 0, fmt.Errorf("载荷 %d 字节无法定位角色槽位", len(raw))
	}
	nl := int(raw[nameOff])
	if nameOff+1+nl > titleOff {
		return "", "", 0, 0, 0, fmt.Errorf("名称长度 %d 越界", nl)
	}
	name = string(raw[nameOff+1 : nameOff+1+nl])
	tl := int(raw[titleOff])
	if titleOff+1+tl > posOff {
		return "", "", 0, 0, 0, fmt.Errorf("外号长度 %d 越界", tl)
	}
	title = string(raw[titleOff+1 : titleOff+1+tl])
	mapID = getU32LE(raw, posOff)
	x = getU32LE(raw, posOff+4)
	y = getU32LE(raw, posOff+8)
	return name, title, mapID, x, y, nil
}

func getU32LE(buf []byte, off int) uint32 {
	return uint32(buf[off]) | uint32(buf[off+1])<<8 |
		uint32(buf[off+2])<<16 | uint32(buf[off+3])<<24
}

// CharStatus 是 0x1E 里与消点前置条件相关的角色状态。
//
// 门派/师承来自服务端角色数据，不做 ID 名称映射；门派 23 对应全真、
// 师承 23005 丘处机 / 23006 王处一，可由 cmd/jyserver/data/师傅.csv 对照。
type CharStatus struct {
	StudyPts  uint16 // 学识点数
	Sect      byte   // 门派；0 = 无门派
	Master    uint16 // 师承；0 = 无师承
	DoorSkill byte   // 门技等级
	DoorExp   uint32 // 门技熟练度
}

// ReadCharStatus 从新布局 0x1E 载荷读取门派/师承/学点等字段。
// 字段距包尾定位，因此中段变长物品区不会影响偏移；旧布局直接报错。
func ReadCharStatus(raw []byte) (CharStatus, error) {
	if len(raw) < MinCharDataStatus {
		return CharStatus{}, fmt.Errorf("载荷太短（%d 字节，新布局至少 %d）", len(raw), MinCharDataStatus)
	}
	n := len(raw)
	return CharStatus{
		StudyPts:  binary.LittleEndian.Uint16(raw[n-CharStudyPtsFromEnd:]),
		Sect:      raw[n-CharSectFromEnd],
		Master:    binary.LittleEndian.Uint16(raw[n-CharMasterFromEnd:]),
		DoorSkill: raw[n-CharDoorSkillFromEnd],
		DoorExp:   binary.LittleEndian.Uint32(raw[n-CharDoorExpFromEnd:]),
	}, nil
}
