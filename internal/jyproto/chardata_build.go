package jyproto

// 角色数据包（cmd 0x1E）的**构造**。
//
// 策略：以一份真实的包作为模板，覆盖已知字段，保留尚未解明的区域。
// 只要字段没被改动，就能做到**逐字节还原**（有往返测试保证）。
//
// 已学武功那段是「固定容量 + 零填充」：背包长算出槽位数，写 N 条有效记录、
// 其余槽位清零，尾部原样搬。因此**增减武功条数也是安全的**（包长不变），
// 不需要再依赖模板里原有的条数。

import (
	_ "embed"
	"encoding/binary"
	"errors"
	"fmt"
)

//go:embed testdata/char_1e.bin
var charTemplatePacket []byte

// 当前客户端（免费服）使用的是 1413 字节新布局的 0x1E。
// 旧 1199 字节模板 char_1e.bin 的字段整体少了 0x155，金钱/名字/坐标都会错位，
// 面板会显示「金錢 0」。新布局必须走 PatchCharData（end-relative 槽）。
//
//go:embed testdata/char_1e_1413.bin
var charTemplateNewPacket []byte

// CharTemplate 返回旧模板（1199 字节包，去掉 5 字节包头）的参数部分。
// 仅留给 BuildCharData/ParseCharData 的往返测试使用，不要用于下发。
func CharTemplate() []byte {
	if len(charTemplatePacket) < 5 {
		return nil
	}
	out := make([]byte, len(charTemplatePacket)-5)
	copy(out, charTemplatePacket[5:])
	return out
}

// CharTemplateNew 返回当前客户端的 1413 字节 0x1E 载荷模板（不含包头）。
// 每次返回副本，调用方可安全交给 PatchCharData 改写。
func CharTemplateNew() []byte {
	out := make([]byte, len(charTemplateNewPacket))
	copy(out, charTemplateNewPacket)
	return out
}

func put16(b []byte, o int, v uint16) { binary.LittleEndian.PutUint16(b[o:], v) }
func put32(b []byte, o int, v uint32) { binary.LittleEndian.PutUint32(b[o:], v) }

func putCStr(b []byte, o, n int, s string) {
	for i := 0; i < n; i++ {
		b[o+i] = 0
	}
	if len(s) > n {
		s = s[:n]
	}
	copy(b[o:], s)
}

// BuildCharData 把 CharData 拼回 cmd=0x1E 的参数（不含包头与命令字）。
//
// c.Raw 为模板来源；为空时使用内置模板。未修改的字段会原样保留。
func BuildCharData(c *CharData) ([]byte, error) {
	if c == nil {
		return nil, errors.New("CharData 为空")
	}
	tmpl := c.Raw
	if len(tmpl) == 0 {
		tmpl = CharTemplate()
	}
	if len(tmpl) < offSkillList {
		return nil, errors.New("模板太短，无法构造角色数据包")
	}

	// 武功区**没有条数字段**（见 chardata.go 的说明），所以容量只能取模板里
	// 实际存在的条数。写满容量后，后面的字节（0x29D 起是 5 字节记录数组）
	// 必须原样接上，不能因为条数变化而整体平移。
	slots := c.SkillSlots
	if slots <= 0 {
		slots = len(c.Learned)
	}
	if tail := c.TailStart; tail > offSkillList && tail <= len(tmpl) {
		if n := (tail - offSkillList) / learnedSize; n > slots {
			slots = n
		}
	}
	if slots <= 0 {
		return nil, errors.New("无法确定武功区容量（模板里没有有效武功记录）")
	}
	if len(c.Learned) > slots {
		return nil, fmt.Errorf("武功条数 %d 超过容量 %d：0x1E 没有条数字段，超出会挤掉后面的数据",
			len(c.Learned), slots)
	}
	tailLen := len(tmpl) - offSkillList - slots*learnedSize
	if tailLen < 0 {
		return nil, errors.New("模板长度与武功区容量不匹配")
	}

	prefix := make([]byte, offSkillList)
	copy(prefix, tmpl[:offSkillList])

	// 覆盖已知字段
	putCStr(prefix, offName, 16, c.Name)
	putCStr(prefix, offTitle, 16, c.Title)
	put16(prefix, offMap, c.Map)
	put16(prefix, offX, c.X)
	put16(prefix, offY, c.Y)
	put16(prefix, offHP, c.HP[0])
	put16(prefix, offHP+2, c.HP[1])
	put32(prefix, offMP, c.MP[0])
	put32(prefix, offMP+4, c.MP[1])
	put16(prefix, offSP, c.SP[0])
	put16(prefix, offSP+2, c.SP[1])
	put32(prefix, offInner, c.Inner[0])
	put32(prefix, offInner+4, c.Inner[1])
	copy(prefix[offAttrs:offAttrs+7], c.Attrs[:])
	put16(prefix, offStudyPts, c.StudyPts)
	put32(prefix, offCombatExp, c.CombatExp)
	put16(prefix, offAttack, c.Attack)
	put16(prefix, offDefense, c.Defense)
	prefix[offFood] = c.Food
	put16(prefix, offLoad, c.Load)
	prefix[offWater] = c.Water
	put32(prefix, offMoney, c.Money)
	put16(prefix, offMaster, c.Master)
	put16(prefix, offSectSkill, c.SectSkill)
	put16(prefix, offCurUlt1, c.CurUlt[0])
	put16(prefix, offCurUlt2, c.CurUlt[1])
	put16(prefix, offCurUlt3, c.CurUlt[2])
	put16(prefix, offCurInner, c.CurInner)
	put16(prefix, offCurLight, c.CurLight)

	// 生活技能：固定 17 项
	for i := 0; i < lifeSkillCount; i++ {
		o := offLifeSkill + i*lifeSkillSize
		if i < len(c.Life) {
			put16(prefix, o, c.Life[i].Level)
			put32(prefix, o+2, c.Life[i].Exp)
		} else {
			put16(prefix, o, 0)
			put32(prefix, o+2, 0)
		}
	}

	// 已学武功
	skills := make([]byte, 0, len(c.Learned)*learnedSize)
	for _, s := range c.Learned {
		var rec [learnedSize]byte
		put16(rec[:], 0, s.Level)
		put32(rec[:], 2, s.Exp)
		put16(rec[:], 6, s.ID)
		rec[8] = s.Tail
		skills = append(skills, rec[:]...)
	}

	out := make([]byte, 0, len(prefix)+slots*learnedSize+tailLen)
	out = append(out, prefix...)
	out = append(out, skills...) // N 条有效记录
	// 其余槽位清零（缩短条数时用零槽补齐，保证后面的数据不平移）
	out = append(out, make([]byte, (slots-len(c.Learned))*learnedSize)...)
	// 容量之后的字节原样搬（样本 0x29D 起是 5 字节记录数组）
	out = append(out, tmpl[len(tmpl)-tailLen:]...)
	return out, nil
}

// BuildCharPacket 直接产出完整的 0x1E 包（含包头、已异或）
func BuildCharPacket(c *CharData, key byte) ([]byte, error) {
	payload, err := BuildCharData(c)
	if err != nil {
		return nil, err
	}
	return BuildFrame(0x1E, payload, key)
}

// NewCharData 返回一份以模板为底的数据，字段已按模板解出
func NewCharData() (*CharData, error) {
	return ParseCharData(CharTemplate())
}
