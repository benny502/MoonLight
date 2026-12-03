package jyproto

// 角色数据包（cmd 0x1E，长包）的解析与构造。
//
// 字段偏移全部来自实测：见 逆向分析-05-命令字表.md §8，
// 黄金样本 internal/jyproto/testdata/char_1e.bin（1199 字节）。
//
// 偏移从「命令字之后」算起。

import (
	"encoding/binary"
	"strings"
)

// 关键偏移常量
//
// 存在两套 0x1E 布局，按块长度区分：
//
//	旧布局（免费服，约 1199 字节）：名称/外号是 16 字节定长槽
//	新布局（至尊服，约 1358 字节）：名称/外号是长度前缀，坐标/数值为 u32
const (
	// —— 新布局：已用 1358 字节真实 0x1E 逐项验证 ——
	// 验证依据：客户端面板 精260/260 气108/108 神308/308 内力0/1 坐标400,300
	nOffJYID    = 0x01BF // u32 账号 ID
	nOffNameLen = 0x01C3 // u8  名称字节长度
	nOffName    = 0x01C4 // 名称数据（Big5）
	nOffNickLen = 0x01D4 // u8  外号字节长度
	nOffNick    = 0x01D5 // 外号数据（Big5）
	nOffMap     = 0x01E5 // u32 地图 ID（京城=2802）
	nOffX       = 0x01E9 // u32 X
	nOffY       = 0x01ED // u32 Y
	nOffHP      = 0x01F1 // u16 精
	nOffMP      = 0x01F5 // u32 气
	nOffSP      = 0x01FD // u16 神
	nOffInner   = 0x0201 // u32 内力

	// 新布局阈值：超过此长度按新布局解析
	newLayoutMin = 1300

	// OffAttrsFromEnd 是「七维 7×u8」相对**包尾**的偏移（顺序：臂力 胆识 悟性 富源 定力 机敏 根骨）。
	//
	// 新布局不能按固定头偏移读：中段的已学武功条数随角色变化，整段会前后挪动。
	// 实测三份样本（文档 71 §2.1）：
	//
	//	1413B 免费服模板  七维@0x240   1413-576=837
	//	1518B 官服登录    七维@0x2A9   1518-681=837
	//	1998B 官服战斗    七维@0x489   1998-1161=837
	//
	// 三份都读出 [17 24 27 19 19 20 20]（1413 模板悟性 26，差 1 是免费服旧档）。
	OffAttrsFromEnd = 837

	// —— 旧布局（免费服 1199 字节样本）——
	offName      = 0x00A6 // 16 字节，Big5
	offTitle     = 0x00B7 // 16 字节，Big5
	offMap       = 0x00C7 // u16
	offX         = 0x00CB // u16
	offY         = 0x00CF // u16
	offHP        = 0x00D3 // u16 当前, u16 上限
	offMP        = 0x00D7 // u32 当前, u32 上限
	offSP        = 0x00DF // u16 当前, u16 上限
	offInner     = 0x00E3 // u32 当前, u32 上限
	offAttrs     = 0x00EB // 7 个 u8：臂力 胆识 悟性 富源 定力 机敏 根骨
	offStudyPts  = 0x00F3 // u16 学点
	offCombatExp = 0x00FD // u32 实战
	offAttack    = 0x010D // u16
	offDefense   = 0x010F // u16
	offFood      = 0x0115 // u8 食饱
	offLoad      = 0x0116 // u16 负重
	offWater     = 0x0118 // u8 饮水
	offKillAura  = 0x0119 // 3 字节 杀气
	offMoney     = 0x0126 // u32 钱
	offFame      = 0x012A // 3 字节 名声
	offMaster    = 0x0163 // u16 师傅
	offExp       = 0x016B // 3 字节 历练
	offSectSkill = 0x0175 // u16 门派技能
	offCurUlt1   = 0x0186 // u16 当前绝学 1
	offCurUlt2   = 0x018A // u16 当前绝学 2
	offCurUlt3   = 0x018E // u16 当前绝学 3
	offCurInner  = 0x0190 // u16 当前绝内
	offCurLight  = 0x0194 // u16 当前轻功
	offLifeSkill = 0x01A4 // 17 项 × 6 字节
	offSkillList = 0x020D // N 条 × 9 字节

	lifeSkillCount = 17
	lifeSkillSize  = 6
	learnedSize    = 9
)

// 生活技能名称，顺序与包内一致
var LifeSkillNames = []string{
	"刀法", "枪法", "剑法", "鞭法", "棍法", "内功", "刺术", "身法", "毒术",
	"医术", "阵法", "搏击", "闪躲", "拆招", "暗器", "读书", "交易",
}

// LifeSkill 一项生活技能
type LifeSkill struct {
	Name  string
	Level uint16
	Exp   uint32
}

// LearnedSkill 已学武功
type LearnedSkill struct {
	Level uint16
	Exp   uint32
	ID    uint16
	Tail  byte
}

// CharData 是一个角色数据包解析后的结果
type CharData struct {
	Raw       []byte
	Name      string // Big5
	Title     string // Big5
	Map       uint16
	X, Y      uint16
	HP        [2]uint16 // 当前, 上限
	MP        [2]uint32
	SP        [2]uint16
	Inner     [2]uint32
	Attrs     [7]uint8 // 臂力 胆识 悟性 富源 定力 机敏 根骨
	StudyPts  uint16
	CombatExp uint32
	Attack    uint16
	Defense   uint16
	Food      uint8
	Load      uint16
	Water     uint8
	Money     uint32
	Master    uint16
	SectSkill uint16
	CurUlt    [3]uint16
	CurInner  uint16
	CurLight  uint16
	Life      []LifeSkill
	Learned   []LearnedSkill

	// SkillListStart / TailStart 记录武功记录区在参数里的起止，
	// 构造时用来把「前缀 + 武功记录 + 尾部」三段拼回去。
	SkillListStart int
	TailStart      int

	// SkillSlots 是武功记录区的**固定容量**（槽位数），由包长推出：
	//   样本 1199 字节 → 参数 1194 = 525(前缀) + 74×9(武功槽) + 3(尾巴)
	// 客户端按固定槽位读这段区域，所以增减条数时必须「写 N 条 + 零填充」，
	// 不能改变后面内容的偏移（见 逆向分析-13-0x1E武功区与条数.md）。
	SkillSlots int
}

var AttrNames = [7]string{"臂力", "胆识", "悟性", "富源", "定力", "机敏", "根骨"}

func u16(b []byte, o int) uint16 { return binary.LittleEndian.Uint16(b[o:]) }
func u32(b []byte, o int) uint32 { return binary.LittleEndian.Uint32(b[o:]) }

func cstr(b []byte) string {
	if i := strings.IndexByte(string(b), 0); i >= 0 {
		b = b[:i]
	}
	return string(b)
}

// lpstr 读取「长度前缀」字符串：lenOff 处 1 字节长度，数据紧随其后。
func lpstr(p []byte, lenOff int) string {
	if lenOff < 0 || lenOff >= len(p) {
		return ""
	}
	n := int(p[lenOff])
	if n <= 0 || lenOff+1+n > len(p) {
		return ""
	}
	return string(p[lenOff+1 : lenOff+1+n])
}

// ParseCharData 解析 cmd=0x1E 的参数（不含包头与命令字）。
// 按块长度自动区分两套布局：>=1300 字节用至尊服新布局，否则用免费服旧布局。
func ParseCharData(p []byte) (*CharData, error) {
	if len(p) >= newLayoutMin {
		return parseCharDataNew(p)
	}
	if len(p) < offInner+8 {
		return nil, errTooShort(len(p), offInner+8)
	}
	c := &CharData{Raw: p}
	c.Name = cstr(p[offName : offName+16])
	c.Title = cstr(p[offTitle : offTitle+16])
	c.Map, c.X, c.Y = u16(p, offMap), u16(p, offX), u16(p, offY)
	c.HP = [2]uint16{u16(p, offHP), u16(p, offHP+2)}
	c.MP = [2]uint32{u32(p, offMP), u32(p, offMP+4)}
	c.SP = [2]uint16{u16(p, offSP), u16(p, offSP+2)}
	c.Inner = [2]uint32{u32(p, offInner), u32(p, offInner+4)}
	copy(c.Attrs[:], p[offAttrs:offAttrs+7])
	c.StudyPts = u16(p, offStudyPts)
	c.CombatExp = u32(p, offCombatExp)
	c.Attack, c.Defense = u16(p, offAttack), u16(p, offDefense)
	c.Food, c.Load, c.Water = p[offFood], u16(p, offLoad), p[offWater]
	c.Money = u32(p, offMoney)
	c.Master = u16(p, offMaster)
	c.SectSkill = u16(p, offSectSkill)
	c.CurUlt = [3]uint16{u16(p, offCurUlt1), u16(p, offCurUlt2), u16(p, offCurUlt3)}
	c.CurInner = u16(p, offCurInner)
	c.CurLight = u16(p, offCurLight)

	c.Life = make([]LifeSkill, 0, lifeSkillCount)
	for i := 0; i < lifeSkillCount; i++ {
		o := offLifeSkill + i*lifeSkillSize
		if o+lifeSkillSize > len(p) {
			break
		}
		c.Life = append(c.Life, LifeSkill{
			Name:  LifeSkillNames[i],
			Level: u16(p, o),
			Exp:   u32(p, o+2),
		})
	}

	// 已学武功：9 字节一条。
	//
	// 重要：全包扫描**找不到**显式的「武功条数」字段（没有任何 u16 等于 16 或 22），
	// 而 0x20D 起 16 条之后，0x29D 立刻变成另一种结构（5 字节记录数组
	// `01 00 00 00 01` 重复）。也就是说这段区域是**按位置**定界的，不是按计数。
	// 所以容量只能取「模板里实际有的条数」，代码见 逆向分析-13-0x1E结构全图.md。
	c.SkillListStart = offSkillList
	c.TailStart = offSkillList
	c.SkillSlots = 0
	for i := 0; offSkillList+i*learnedSize+learnedSize <= len(p); i++ {
		o := offSkillList + i*learnedSize
		lv := u16(p, o)
		exp := u32(p, o+2)
		id := u16(p, o+6)
		if id == 0 && lv == 0 && exp == 0 {
			continue
		}
		if id < 0x0400 || id > 0x9000 {
			break
		}
		c.Learned = append(c.Learned, LearnedSkill{
			Level: lv, Exp: exp, ID: id, Tail: p[o+8],
		})
		c.TailStart = o + learnedSize
		c.SkillSlots = len(c.Learned)
	}
	return c, nil
}

type offsetError struct {
	got, want int
}

func (e offsetError) Error() string {
	return "角色数据太短：需要至少 " + itoa(e.want) + " 字节，实际 " + itoa(e.got)
}

func errTooShort(got, want int) error { return offsetError{got, want} }

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[i:])
}

// parseCharDataNew 解析新布局（至尊服，约 1358 字节）。
// 偏移已用真实样本逐项验证：精260/260 气108/108 神308/308 内力0/1 坐标400,300。
// 其余字段（属性/学点/装备/武学）的新布局偏移尚未验证，暂不填充。
func parseCharDataNew(p []byte) (*CharData, error) {
	if len(p) < nOffInner+8 {
		return nil, errTooShort(len(p), nOffInner+8)
	}
	c := &CharData{Raw: p}
	c.Name = lpstr(p, nOffNameLen)
	c.Title = lpstr(p, nOffNickLen)
	c.Map = uint16(u32(p, nOffMap))
	c.X = uint16(u32(p, nOffX))
	c.Y = uint16(u32(p, nOffY))
	c.HP = [2]uint16{u16(p, nOffHP), u16(p, nOffHP+2)}
	c.MP = [2]uint32{u32(p, nOffMP), u32(p, nOffMP+4)}
	c.SP = [2]uint16{u16(p, nOffSP), u16(p, nOffSP+2)}
	c.Inner = [2]uint32{u32(p, nOffInner), u32(p, nOffInner+4)}
	// 七维：新布局里位置**随包长漂移**（中段已学武功条数不定），必须用尾部相对偏移。
	// 三份样本零例外：1413 字节模板 @0x240、1518 字节 @0x2A9、1998 字节 @0x489，
	// 三者 包长−偏移 恒等于 837（文档 71 §2.1）。
	if o := len(p) - OffAttrsFromEnd; o >= 0 && o+7 <= len(p) {
		copy(c.Attrs[:], p[o:o+7])
	}
	return c, nil
}
