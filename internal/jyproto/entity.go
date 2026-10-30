package jyproto

// 场景实体（cmd 0x40）的解析与构造。
//
// 布局由客户端 handler 反推，并用 MOD 剧本里那个真实的 0x40 包验证过：
// 80 字节恰好解出 3 个实体、残余 0 字节。
//
// 链路：FUN_0065e15c（0x40 handler）
//         └ 循环 { u32 实体id ; FUN_007d0f60 取/建对象 ; FUN_007d0b18 }
//              └ FUN_007d0684（单实体解析）
//
// 单个实体（FUN_007d0684 的实际读取顺序）：
//
//	u32  id            （小端，包级读取在 FUN_0065e15c 里）
//	u8   len1
//	     名字 len1 字节  → obj+0x08（16 字节槽，Big5）
//	u8   len2
//	     串2  len2 字节  → obj+0x19（16 字节槽，Big5；样本里是称号）
//	u8   b1            → obj+0x58
//	u8   b2            → obj+0x59
//	u16  u1            → obj+0x2A（大端，随后查表 FUN_007d3638）
//	u16  u2            → obj+0x3E（大端，随后查表 FUN_007d3724）
//	u16  u3            → obj+0x56（大端，样本里未参与查表）
//
// 也就是说**实体长度是自描述的**（两个长度前缀 + 固定 8 字节），
// 所以服务端可以自己拼 NPC 列表，不必重放抓包。

import (
	"encoding/binary"
	"fmt"
)

// Entity 是 0x40 场景包里的一个实体。
type Entity struct {
	ID    uint32
	Name  string // Big5 原始字节
	Title string // Big5 原始字节
	B1    byte
	B2    byte
	U1    uint16 // 大端
	U2    uint16 // 大端
	U3    uint16 // 大端
}

// entityFixedTail 是两个长度前缀串之后的固定字节数：2 + 6。
const entityFixedTail = 8

// entTruncated 描述实体数据在某个偏移处不够长。
type entTruncated struct {
	Off, Need, Have int
	What            string
}

func (e entTruncated) Error() string {
	return fmt.Sprintf("场景实体在参数偏移 0x%X 处不完整：%s 需要 %d 字节，只剩 %d",
		e.Off, e.What, e.Need, e.Have)
}

// ParseEntities 解析 cmd=0x40 的参数（不含包头与命令字）。
//
// 结构是「重复到包尾」，条目数由包长决定；参数为空时返回空切片（合法）。
func ParseEntities(p []byte) ([]Entity, error) {
	out := make([]Entity, 0, 8)
	o := 0
	for o < len(p) {
		start := o
		if len(p)-o < 4 {
			return out, entTruncated{start, 4, len(p) - o, "实体 id"}
		}
		var e Entity
		e.ID = binary.LittleEndian.Uint32(p[o:])
		o += 4

		name, n, err := readLenPrefixed(p, o, "名字")
		if err != nil {
			return out, err
		}
		e.Name = name
		o += n

		title, n, err := readLenPrefixed(p, o, "串2")
		if err != nil {
			return out, err
		}
		e.Title = title
		o += n

		if len(p)-o < entityFixedTail {
			return out, entTruncated{o, entityFixedTail, len(p) - o, "固定尾（2+6 字节）"}
		}
		e.B1, e.B2 = p[o], p[o+1]
		e.U1 = binary.BigEndian.Uint16(p[o+2:])
		e.U2 = binary.BigEndian.Uint16(p[o+4:])
		e.U3 = binary.BigEndian.Uint16(p[o+6:])
		o += entityFixedTail

		out = append(out, e)
	}
	return out, nil
}

// readLenPrefixed 读「1 字节长度 + 数据」，返回数据与消耗的字节数。
func readLenPrefixed(p []byte, o int, what string) (string, int, error) {
	if o >= len(p) {
		return "", 0, entTruncated{o, 1, 0, what + " 的长度字节"}
	}
	n := int(p[o])
	if len(p)-o-1 < n {
		return "", 0, entTruncated{o, n + 1, len(p) - o, what}
	}
	return string(p[o+1 : o+1+n]), n + 1, nil
}

// BuildEntities 把实体列表拼回 cmd=0x40 的参数。
//
// 名字/称号超过 255 字节会返回错误（长度前缀只有 1 字节）；
// 空名字是允许的（长度 0），但通常会写 0。
func BuildEntities(ents []Entity) ([]byte, error) {
	n := 0
	for i, e := range ents {
		if len(e.Name) > 255 {
			return nil, fmt.Errorf("第 %d 个实体的名字 %d 字节，超过 255", i, len(e.Name))
		}
		if len(e.Title) > 255 {
			return nil, fmt.Errorf("第 %d 个实体的串2 %d 字节，超过 255", i, len(e.Title))
		}
		n += 4 + 1 + len(e.Name) + 1 + len(e.Title) + entityFixedTail
	}
	out := make([]byte, 0, n)
	for _, e := range ents {
		var b4 [4]byte
		binary.LittleEndian.PutUint32(b4[:], e.ID)
		out = append(out, b4[:]...)
		out = append(out, byte(len(e.Name)))
		out = append(out, e.Name...)
		out = append(out, byte(len(e.Title)))
		out = append(out, e.Title...)
		out = append(out, e.B1, e.B2)
		var b2 [2]byte
		binary.BigEndian.PutUint16(b2[:], e.U1)
		out = append(out, b2[:]...)
		binary.BigEndian.PutUint16(b2[:], e.U2)
		out = append(out, b2[:]...)
		binary.BigEndian.PutUint16(b2[:], e.U3)
		out = append(out, b2[:]...)
	}
	return out, nil
}
