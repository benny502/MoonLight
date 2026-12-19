package main

// S3 · 属性/物品变更下发；S4 依 C1 战斗抓包校正 0x7B 语义。
//
// 真值依据：
//   - 0x7B 是**属性绝对值批量刷新**（C1 抓包 39 条，六项 attr id 与 DB 逐字节相等），
//     每条 6 字节 <u8 attrID><u8 01><u32 值>，可连排多条。旧解读「医疗 funcCode 316 /
//     flag 1499」是把 `3c 01` 误读成 u16 的产物，已废弃。
//   - 0x1E 角色数据仍是客户端面板的权威来源；金钱槽在 len-778（end-relative，
//     已由 1413/1428 两个真实样本钉死）。可变长物品区会把后续字段整体推后，
//     因此绝不写绝对偏移。
//   - 物品槽位（0x1E 里的 5 字节记录数组）布局未定案（文档 13），
//     不强行改写；物品变更写进 evState.Items，用 0x14 系统讯息反馈。
//
// 白名单仍全空：这些函数只有被 handler 显式调用才会产生副作用。

import (
	"fmt"
	"math"
	"sort"
	"strings"

	"jyserver/internal/jydata"
	"jyserver/internal/jyevents"
	"jyserver/internal/jyproto"
)

// attrFromEnd 是 0x1E 载荷里各属性距包尾的字节数（end-relative）。
//
// 来源：私服 `窗口1程序集.ecode:3330` 的 0x1E 拼接串（2026-12-07 核对，逐字段对得上）：
//
//	... zigong16 + xuedian16(2) + 00×8 + shizhan16(4) + 00×12 + 武器强度 + 防具强度
//	  + 8A 00 00 00 + yinshi16(4) + 9B 00 + yinshui16(4) + shaqi16(4) + pk16(1)
//	  + 0F 00 00 00 00 00 00 00 + jinqian16(4) + mingsheng16(4)
//
// 即 **学点(2B) 与 实战(4B) 只隔 8 个 0 字节**，杀气(4)+PK(1)+8 常量 = 13 字节，
// 正好 791 − 13 = 778（金钱，已被 1413/1428 两个真样本钉死）。
// 这条链在 Go 服 1418 载荷上逐字节验过：学点 off589=`64 00`、杀气 off627=`01 00 00 00`、
// 常量 off632=`0c 00…`（官服是 0C，私服写 0F）、金钱 off640=`a0 86 01 00`。
//
// 宽度以私服源码为准（shaqi/mingsheng/lilian 都是 4 字节，不是 3）。
type attrSlot struct {
	FromEnd int
	Width   int // 2=u16, 4=u32
	Signed  bool
}

var attrSlots = map[string]attrSlot{
	"金钱":            {778, 4, false},
	"钱":             {778, 4, false},
	"money":         {778, 4, false},
	"名声":            {774, 4, true},
	"名聲":            {774, 4, true},
	"fame":          {774, 4, true},
	"历练":            {709, 4, true},
	"歷練":            {709, 4, true},
	"exp":           {709, 4, true},
	"杀气":            {791, 4, true},
	"殺氣":            {791, 4, true},
	"kill":          {791, 4, true},
	attrStudyPoints: {829, 2, false},
	"學點":            {829, 2, false},
	"study":         {829, 2, false},
	"实战经验":          {819, 4, false},
	"实战":            {819, 4, false},
	"combat":        {819, 4, false},

	// 武器/防具强度：0x1E 拼接串里紧跟在实战后的两个 u16（私服
	// `窗口1程序集.ecode:3132/3136` 填的是「总共武器强度 / 总共防具强度」）。
	// 距尾从学点链推：学点 -829(2) → 00×8 → 实战 -819(4) → 00×12
	// → 武器强度 -803(2) → 防具强度 -801(2) → 4B 常量 → 饱食 → 饮水 → 杀气 -791。
	// 1413 模板这两处都是 0，不写的话客户端「装备界面」的功防一直显示 0。
	"武器强度": {803, 2, false},
	"防具强度": {801, 2, false},
	// 最大负重：0x1E 距尾 794 的 u16（1413 模板该处 0x91 0x00 = 145，对应模板臂力 17，
	// 与「60 + 5×臂力」吻合；用户 2026-12-17 实测 17 臂力 145 复证）。
	// 当前负重在同一段距尾 799（模板 104），本服暂未计算，不写。
	"最大负重": {794, 2, false},

	// 七维：0x1E 里从 len-837 起连续 7 个 u8，顺序 臂力 胆识 悟性 富源 定力 机敏 根骨。
	// 依据：官服 1493 字节新号包的 len-837..len-831 与它 0x19 建角载荷里的七维
	// **逐字节相同**（文档 72 §33），1413 模板同位置是 [17 24 26 19 19 20 20]。
	// 客户端把这段当角色资质显示，所以要按玩家摇出来的值写。
	"臂力": {837, 1, false},
	"胆识": {836, 1, false},
	"悟性": {835, 1, false},
	"富源": {834, 1, false},
	"定力": {833, 1, false},
	"机敏": {832, 1, false},
	"根骨": {831, 1, false},

	// 外观：建角页选的头像/造型/生日，必须回写进 0x1E，否则客户端一律按
	// 模板里的默认值显示成男角色（2026-12-08 实测：选女角色，创号后仍是男）。
	//
	// 三份官服模板互证（1413 / 1428 / 1358，同一角色不同物品数），
	// 两种算法算出的绝对下标完全一致：
	//
	//	字段    距尾    1413→下标  账号+偏移(账号=0x1F6)
	//	头像    349     1064       562
	//	造型    348     1065       563
	//	性别    720     693        191
	//	生日月  724     689        187
	//	生日日  723     690        188
	//
	// 结构来源（逐段对齐验证过，中段零偏差）：
	//
	//	七维(7) → 自宫(1) → 学点 u16 → 00×8 → 实战 u32 → 00×12 → 武器强度 u16
	//	→ 防具强度 u16 → 4B 常量 → 饱食(1) → 2B 常量 → 饮水(1) → 杀气 u32
	//	→ PK(1) → 8B 常量 → 金钱 u32（=len-778，文档已钉死）→ 名声 u32 → 00×42
	//	→ 上线时间 u32 → 月(1) → 日(1) → 2B 常量 → 性别(1) → 门派(1) → 00
	//	→ 师承 u16 → 00×6 → 历练 u32 → 善恶 u16 → 组织 u16 → 00 00 → 门技(1)
	//	→ 门技经验 4B → 12B 常量 → 装备武功 15×2 → 基本状态 17×6 → 0A
	//	→ 武功数量 u16 → 已学武功 143 → 生活技能 11×5 → 头像(1) → 造型(1)
	//
	// 用距尾而不是「账号+偏移」：插物品（patchCharDataMarks）会把账号之后的
	// 内容整体后移，距尾距离不变；客户端解析这一段也是按定宽块顺序走的。
	"头像":  {349, 1, false},
	"造型":  {348, 1, false},
	"性别":  {720, 1, false},
	"生日月": {724, 1, false},
	"生日日": {723, 1, false},

	// 门派/师承：加入门派事件（如灵鹫宫 5101/55）写入 school/master 后，登录 0x1E
	// 必须带上这两个字段，角色面板的门派/师承栏才会显示真实值——否则重登后仍是「无」。
	// 与武馆拜师（标记 50505，面板保持无、靠 0x77 翻对话树）是两条独立链路，勿混。
	//
	// 偏移由 0x1E 字段链逐段对齐钉死（docs/登录流程.md §字段链、逆向分析-72 §32/§33）：
	//   性别(720,1) → 门派(719,1) → 00 → 师承(717,u16) → 00×6 → 历练(709,u32)。
	// 锚点：性别 720、历练 709 是三份真模板互证的定宽槽；中间只有门派/师承能自洽填满，
	// 1413 真模板同段 `01 03 01 00 00 00...` 与「新号无门派」一致。宽度按本客户端字段链
	// （门派 u8 / 师承 u16），不是已拜师号 1518 字节包里的 u32——那是不同布局，勿套。
	"门派": {719, 1, false},
	"师承": {717, 2, false},
}

// appearanceAttrKeys 是外观相关的 0x1E 槽位键，顺序固定（日志稳定）。
var appearanceAttrKeys = []string{"头像", "造型", "性别", "生日月", "生日日"}

// patchCharAttrs 在 0x1E 载荷上按 end-relative 偏移写属性，返回新切片。
// 只写 attrs 里出现且已定义槽位的属性；未知属性名返回错误（防止静默漏改）。
func patchCharAttrs(raw []byte, attrs map[string]int) ([]byte, error) {
	if len(raw) < jyproto.MinCharDataNew {
		return nil, fmt.Errorf("0x1E 载荷 %d 字节，新布局至少 %d", len(raw), jyproto.MinCharDataNew)
	}
	out := make([]byte, len(raw))
	copy(out, raw)
	for name, val := range attrs {
		slot, ok := attrSlots[name]
		if !ok {
			return nil, fmt.Errorf("属性 %q 没有 0x1E 槽位定义", name)
		}
		off := len(out) - slot.FromEnd
		if off < 0 || off+slot.Width > len(out) {
			return nil, fmt.Errorf("属性 %q 槽位越界（载荷 %d 字节）", name, len(out))
		}
		// 七维是 u8 无符号槽。装备的负数减益（如「大锅盖」悟性 -24）可能把
		// 资质打到 0 以下，直接写补码会让客户端显示成 247 这种荒唐值。
		// 只在这里夹到合法范围；evState.Attrs 保留真值，学点等公式照常使用。
		if slot.Width == 1 && !slot.Signed {
			if val < 0 {
				val = 0
			} else if val > 255 {
				val = 255
			}
		}
		writeAttrLE(out[off:], val, slot.Width)
	}
	return out, nil
}

// writeAttrLE 写小端整数（1/2/3/4 字节），负数按补码截断。
func writeAttrLE(b []byte, v int, width int) {
	u := uint64(int64(v))
	for i := 0; i < width && i < len(b); i++ {
		b[i] = byte(u >> (8 * i))
	}
}

// readAttrLE 读小端整数（用于 golden 自检与测试）。
func readAttrLE(b []byte, width int, signed bool) int {
	var u uint64
	for i := 0; i < width && i < len(b); i++ {
		u |= uint64(b[i]) << (8 * i)
	}
	if signed && width < 8 {
		bits := uint(8 * width)
		if u&(1<<(bits-1)) != 0 {
			u |= ^uint64(0) << bits // 符号位扩展到 64 位
		}
		return int(int64(u))
	}
	if u > math.MaxInt64 {
		return math.MaxInt64
	}
	return int(u)
}

// 0x7B 的 attr id 真值（C1 战斗抓包，六项与数据库逐字节吻合）。
//
// 每条 6 字节定长：<u8 attrID><u8 0x01><u32 绝对值小端>，可连排任意条。
// 客户端 handler FUN_00665518 每条 Copy(idx=2,cnt=5)+Delete(1,6)，即 6 字节一条。
//
// 与 DB 的对应（基线 10:41:35 的 0x7B 与 renwu 行逐字段相等）：
//
//	0x18 → dangqianxue 当前气血 57967
//	0x1B → dangqiannei 当前内力 426
//	0x28 → study_count 学点     45000
//	0x2B → combat_exp  实战经验 106689600
//	0x37 → kill_val    杀气     92700
//	0x3C → jy_money    金钱     299
const (
	AttrIDHP     byte = 0x18 // 气（气血）：0x1E 模板 108/108，面板「气」
	AttrIDStudy  byte = 0x28 // study_count
	AttrIDCombat byte = 0x2B // combat_exp
	AttrIDKill   byte = 0x37 // kill_val
	AttrIDMoney  byte = 0x3C // jy_money

	// 加入门派事件的当场刷新。官服 FUN_007fe004 的 0x7B 分发里：
	//	case 278(attr 0x41) → BYTE [ebx+0x23]，门派 u8
	//	case 279(attr 0x42) → DWORD [ebx+0x154]，师承 u32
	// 私服 `辅助.ecode:1510/1512` 把这两个 id 明确记作「门派」「师承」，
	// 事件执行器 `事件程序.ecode:563/574` 也在写 school/master 后立刻发这两条。
	// 0x1E 登录槽仍在，这里只负责同一会话内面板即时更新。
	AttrIDSect   byte = 0x41 // 门派
	AttrIDMaster byte = 0x42 // 师承

	// 门技面板的等级/熟练度。私服 `辅助.ecode:1521/1523` 把
	// `改变自身属性("门技等级")` / `("门技熟练度")` 映射到 0x49 / 0x4A；
	// 官服 FUN_007fe004 case 286/287 也确实对这两个 id 有写入分支。
	AttrIDDoorSkillLevel byte = 0x49 // 门技等级
	AttrIDDoorSkillExp   byte = 0x4A // 门技熟练度
)

// 装备变更时官服下发的六个 attrID（2026-12-08 官服真帧定案，equip2.pcap）。
//
// 脱神佑刀 → 穿神佑刀的同一条 0x7B：
//
//	attrID  脱    穿    含义
//	0x1F    24    24    胆识
//	0x20    27    28    悟性 ← 装备「悟性+1」真正刷新的字段
//	0x19   367   375    神上限（悟性×8 的派生值）
//	0x2F     0   110    武器强度
//	0x30     0     0    防具强度
//	0x24    20    20    根骨
//
// 与用户官服属性窗口截图逐项吻合（悟性28 / 武器强度110 / 胆识24）。
// 这六个 id 不进 attrIDByName —— 那套是击杀/吃药结算用的六项，
// 装备变更走专门的 sendEquipAttrRefresh，避免两条路径互相覆盖。
const (
	AttrIDCourage      byte = 0x1F // 胆识
	AttrIDWisdom       byte = 0x20 // 悟性（面板七维之一）
	AttrIDWeaponPow    byte = 0x2F // 武器强度
	AttrIDArmorPow     byte = 0x30 // 防具强度
	AttrIDConstitution byte = 0x24 // 根骨

	// 富源/定力/机敏 0x21/0x22/0x23 —— 私服 `辅助.ecode:改变自身属性`
	// 逐项发 `F5 B3 3B 00 7B <id> 01 <u32>`，七维 id 连续：
	// 臂力 1E / 胆识 1F / 悟性 20 / 富源 21 / 定力 22 / 机敏 23 / 根骨 24。
	// 2026-12-11 用户穿「粗布披风」（定力 +1）面板定力不变，根因就是本服
	// sendEquipAttrRefresh 漏了这三项。穿装备的装备表七维增减本来就已进账本，
	// 只差下发这一帧。
	AttrIDFortune   byte = 0x21 // 富源（私服写作福源）
	AttrIDConstancy byte = 0x22 // 定力
	AttrIDAgility   byte = 0x23 // 机敏

	// 臂力 0x1E —— 2026-12-08 客户端实测确证。
	// 先由「七维 attrID = 0x1D + 序号」的规律推出（胆识第2=0x1F、悟性第3=0x20、
	// 根骨第7=0x24 三个抓包确证点全中），再由用户穿破龙帽 25025（臂力-5）
	// 实测面板 25→20 验证通过，且没有覆盖任何已知字段（0x1E 不在文档53 的 14 项内）。
	AttrIDStrength byte = 0x1E

	// 神上限 0x19 复用 vitals.go 的 AttrIDShenMax（值相同，别重复定义）。
)

// attrFlagSet 是每条记录第 2 字节的固定值（抓包 39 条 0x7B 全为 0x01）。
const attrFlagSet = 0x01

// AttrEntry 是一条属性绝对值。
type AttrEntry struct {
	ID    byte
	Value int64
}

// attrIDByName 把事件引擎的属性名映射到 0x7B 的 attr id。
// 只收已验证过 DB 对应的六项；未列出的属性不发 0x7B（宁可少发，不发错）。
var attrIDByName = map[string]byte{
	"气血":            AttrIDHP,
	"气":             AttrIDHP,
	attrStudyPoints: AttrIDStudy,
	"实战":            AttrIDCombat,
	"实战经验":          AttrIDCombat,
	"杀气":            AttrIDKill,
	"金钱":            AttrIDMoney,
	"门派":            AttrIDSect,
	"門派":            AttrIDSect,
	"师承":            AttrIDMaster,
	"師承":            AttrIDMaster,
	"门技等级":          AttrIDDoorSkillLevel,
	"門技等級":          AttrIDDoorSkillLevel,
	"门技熟练度":         AttrIDDoorSkillExp,
	"門技熟練度":         AttrIDDoorSkillExp,
	// 内力单独发也无副作用：2026-11-29 17:44 真服抓包定案
	// 0x1B = 当前内力、0x1C = 内力上限（旧注释「0x1C 当前值 / 0x1D 上限」是错的）。
	// 但「精/气/神」成对维护，统一由 vitals.go 的 sendVitals / sendVitalsCaps 发，
	// 所以这里不再映射，免得两条路径打架。全字段速查见文档 53。
	"内力": AttrIDNei,
}

// equipAttrSnapshot 是穿/脱装备后官服下发的面板值。
type equipAttrSnapshot struct {
	Strength     int // 臂力（推断 attrID，见 AttrIDStrength 注释）
	Courage      int // 胆识
	Wisdom       int // 悟性（含装备增减）
	Fortune      int // 富源（含装备增减）
	Constancy    int // 定力（含装备增减）
	Agility      int // 机敏（含装备增减）
	ShenMax      int // 神上限（悟性派生）
	WeaponPow    int // 武器强度
	ArmorPow     int // 防具强度
	Constitution int // 根骨
}

// clampPanelAttr 把属性夹到客户端面板能显示的无符号范围。
//
// 2026-12-08 实测缺口：多件减悟性装备把悟性打到 -15，0x7B 下发
// `20 01 F1 FF FF FF`（u32 补码），客户端按无符号读成 42 亿，面板溢出。
// 0x1E 的七维槽早有 u8 夹取，但 0x7B 这条路径漏了。
//
// **只在下发层夹，绝不动 evState.Attrs 账本**：账本保留真值给学点/伤害公式；
// 更要命的是穿装备时若把 5-24 夹成 0 存回去，脱装备再 +24 会变成 24，
// 原始资质 5 永久丢失。面板显示 0、账记 -19，脱下才还原正确。
func clampPanelAttr(v int, max int) int {
	if v < 0 {
		return 0
	}
	if v > max {
		return max
	}
	return v
}

// sendEquipAttrRefresh 按官服真帧发装备变更后的属性刷新（0x7B）。
//
// 官服抓包确证的六条顺序：1F 胆识 / 20 悟性 / 19 神上限 / 2F 武器强度 / 30 防具强度 / 24 根骨。
// 臂力 0x1E 是实测确证项（用户穿破龙帽 25→20），放在最后一条是因为官服抓包
// 那次没穿臂力装备、六条真帧里没有它；顺序照抓包，不要改成 sort。
func (c *Conn) sendEquipAttrRefresh(s equipAttrSnapshot) error {
	// 七维在客户端面板是 u8，夹到 [0,255]；神上限/强度是 u32，只夹下界。
	// 账本真值不动（见 clampPanelAttr 注释）。
	entries := []AttrEntry{
		{ID: AttrIDCourage, Value: int64(clampPanelAttr(s.Courage, 255))},
		{ID: AttrIDWisdom, Value: int64(clampPanelAttr(s.Wisdom, 255))},
		{ID: AttrIDFortune, Value: int64(clampPanelAttr(s.Fortune, 255))},
		{ID: AttrIDConstancy, Value: int64(clampPanelAttr(s.Constancy, 255))},
		{ID: AttrIDAgility, Value: int64(clampPanelAttr(s.Agility, 255))},
		{ID: AttrIDShenMax, Value: int64(clampPanelAttr(s.ShenMax, math.MaxInt32))},
		{ID: AttrIDWeaponPow, Value: int64(clampPanelAttr(s.WeaponPow, math.MaxInt32))},
		{ID: AttrIDArmorPow, Value: int64(clampPanelAttr(s.ArmorPow, math.MaxInt32))},
		{ID: AttrIDConstitution, Value: int64(clampPanelAttr(s.Constitution, 255))},
		{ID: AttrIDStrength, Value: int64(clampPanelAttr(s.Strength, 255))},
	}
	if err := c.send(cmdAttr7B, buildAttrAck7B(entries...)); err != nil {
		return fmt.Errorf("下发装备属性刷新 0x7B: %w", err)
	}
	c.log.Infof("[#%d] 装备属性刷新 0x7B：胆识%d 悟性%d(账%d) 富源%d 定力%d 机敏%d 神上限%d 武器强度%d 防具强度%d 根骨%d 臂力%d",
		c.id,
		clampPanelAttr(s.Courage, 255), clampPanelAttr(s.Wisdom, 255), s.Wisdom,
		clampPanelAttr(s.Fortune, 255), clampPanelAttr(s.Constancy, 255), clampPanelAttr(s.Agility, 255),
		clampPanelAttr(s.ShenMax, math.MaxInt32), s.WeaponPow, s.ArmorPow,
		clampPanelAttr(s.Constitution, 255), clampPanelAttr(s.Strength, 255))
	return nil
}

// buildAttrAck7B 构造 0x7B 属性刷新包（属性绝对值批量下发）。
//
// 真值样本（10:45:49.122，一次击杀结算，24 字节四条）：
//
//	2b 01 98 f6 5b 06 | 28 01 f4 b0 00 00 | 37 01 80 6a 01 00 | 3c 01 8f 01 00 00
//	实战 106690200      学点 45300          杀气 92800           金钱 399
//
// 医疗回执同格式：3c 01 fc ae db 05 = 金钱 0x05DBAEFC。
// （旧实现把 3c 01 读成 u16 得 316，误当成 funcCode；实为 attr id + flag。）
func buildAttrAck7B(entries ...AttrEntry) []byte {
	out := make([]byte, 0, 6*len(entries))
	for _, e := range entries {
		out = append(out,
			e.ID,
			attrFlagSet,
			byte(e.Value), byte(e.Value>>8), byte(e.Value>>16), byte(e.Value>>24),
		)
	}
	return out
}

// doorSkillPanelAttrs 把账本里的「门技」经验换成面板的等级/熟练度。
//
// 平方阶梯来自私服 `辅助.ecode:1266-1294` 的 加门技（`_Lib0Cmd27(n,2)`）：
//
//	while 熟练度 > (等级+1)²: 等级++; 熟练度 -= 等级²
//
// 但不采用私服那份实现的 ×10000 放大：按放大后的阈值，任何 ≥34 的门技经验
// 都会直接冲到 100 级封顶，用户实测 `属:门技:200` 一发就跳 100 即由此而来，
// 与官服表现不符。本服用原始经验走同一套平方阶梯，等级同样封顶 100。
// 这是本服工程选择，仍需官服门技真帧最终复核；账本 Attrs["门技"] 保留原值。
func doorSkillPanelAttrs(exp int) (level int, proficiency int) {
	if exp <= 0 {
		return 0, 0
	}
	remain := int64(exp)
	for level < 100 {
		next := int64(level+1) * int64(level+1)
		if remain <= next {
			break
		}
		level++
		remain -= int64(level) * int64(level)
	}
	if level >= 100 {
		return 100, 0
	}
	return level, int(remain)
}

// doorSkillPanelOf 解析账本当前应显示的门技面板值。
//
// 两种来源并存：
//   - 入门事件直接写面板：Attrs["门技等级"] / Attrs["门技熟练度"]（如 1 级 0 熟练）；
//   - 训练事件 `属:门技:N` 往累计经验 Attrs["门技"] 里加分，面板由 doorSkillPanelAttrs 换算。
//
// 只要累计经验 > 0，就按经验换算（与事件路径当场下发的值一致）；否则回落到显式面板字段。
// 两者都没有时 ok=false，不补发 0x7B。
func doorSkillPanelOf(attrs map[string]int) (level, prof int, ok bool) {
	if attrs == nil {
		return 0, 0, false
	}
	for _, k := range []string{"门技", "門技"} {
		if exp, has := attrs[k]; has && exp > 0 {
			lv, pr := doorSkillPanelAttrs(exp)
			return lv, pr, true
		}
	}
	has := false
	for _, k := range []string{"门技等级", "門技等級"} {
		if v, exists := attrs[k]; exists {
			level, has = v, true
		}
	}
	for _, k := range []string{"门技熟练度", "門技熟練度"} {
		if v, exists := attrs[k]; exists {
			prof, has = v, true
		}
	}
	return level, prof, has
}

// attrsTo7B 把「属性名→绝对值」转成 0x7B 条目；未知属性名跳过并在第二返回值里报出。
func attrsTo7B(attrs map[string]int) ([]AttrEntry, []string) {
	order := []byte{AttrIDCombat, AttrIDStudy, AttrIDKill, AttrIDMoney, AttrIDSect, AttrIDMaster, AttrIDDoorSkillLevel, AttrIDDoorSkillExp, AttrIDHP, AttrIDNei}
	byID := make(map[byte]int64, len(attrs))
	var unknown []string
	for name, v := range attrs {
		id, ok := attrIDByName[name]
		if !ok {
			unknown = append(unknown, name)
			continue
		}
		byID[id] = int64(v)
	}
	out := make([]AttrEntry, 0, len(byID))
	for _, id := range order {
		if v, ok := byID[id]; ok {
			out = append(out, AttrEntry{ID: id, Value: v})
		}
	}
	sort.Strings(unknown)
	return out, unknown
}

// cmdAttr7B 是属性绝对值刷新的命令字。
const cmdAttr7B = 0x7B

// sendAttrRefresh 只下发 0x7B 属性刷新（比整包 0x1E 轻，且是私服真实行为）。
//
// 私服在每次击杀结算后就是「一条短 0x7B + 一条 24 字节四属性 0x7B」，
// 实测 39 条全部走这条通道，没有重发 0x1E。未知属性名跳过并发日志。
func (c *Conn) sendAttrRefresh(attrs map[string]int) error {
	entries, unknown := attrsTo7B(attrs)
	if len(unknown) > 0 {
		c.log.Debugf("[#%d] 0x7B 跳过未定义 attr id 的属性：%s", c.id, strings.Join(unknown, ","))
	}
	if len(entries) == 0 {
		return nil
	}
	if err := c.send(cmdAttr7B, buildAttrAck7B(entries...)); err != nil {
		return fmt.Errorf("下发 0x7B: %w", err)
	}
	c.log.Infof("[#%d] 属性刷新 0x7B（%d 条）：%s", c.id, len(entries), describeAttrs(attrs))
	return nil
}

// 登录补发的「四项成绩」键序，与私服结算帧 2B/28/37/3C 同序。
//
// 私服登录包本身就把 学点/实战/杀气/金钱 写进 0x1E（`窗口1程序集.ecode:3330`），
// 客户端弹窗「得到學點 / 得到實戰經驗」= 它自己的字段（obj+0x86 u16 / obj+0xE0 u32）
// − 弹窗创建时的快照，快照就取自这个字段。所以 0x1E 写对了，差值才对。
//
// 这里再用 0x7B 补一遍是**兜底**：客户端登录早期可能用本地缓存覆盖字段
// （实测出现过 8012 这种服务端从未下发过的旧值），多推一次绝对值不会有害。
var loginScoreKeys = []string{"实战经验", attrStudyPoints, "杀气", "金钱"}

// sendLoginScoreBurst 在登录 0x31 之后补发四项成绩的绝对值。
//
// 与 sendLoginVitalsBurst 同理，这是「客户端基准值」问题而非显示问题：
// 服务端从头到尾只发绝对值（私服 DFD8.ecode 423 行也是只发绝对值），
// 「本次获得」由客户端自己减，所以登录时必须把真实绝对值先喂给客户端。
func (c *Conn) sendLoginScoreBurst() {
	c.mu.Lock()
	var attrs map[string]int
	if c.evState != nil {
		attrs = make(map[string]int, len(loginScoreKeys))
		for _, k := range loginScoreKeys {
			if v, ok := c.evState.Attrs[k]; ok {
				attrs[k] = v
			}
		}
	}
	c.mu.Unlock()
	if len(attrs) == 0 {
		return
	}
	if err := c.sendAttrRefresh(attrs); err != nil {
		c.log.Errorf("[#%d] 登录补发成绩 0x7B 失败: %v", c.id, err)
		return
	}
	c.log.Infof("[#%d] 登录补发成绩（客户端「得到」弹窗的基准值）：%s", c.id, describeAttrs(attrs))
}

// sendLoginDoorSkill 在登录时用 0x7B 0x49/0x4A 补发门技面板等级/熟练度。
//
// 0x1E 模板里门技两块默认是 0；若登录不补这一帧，事件刷出来的门技会在重登后
// 被模板冲回 0/0（2026-12-14 实测：灵鹫宫「定性」重登变 0/0）。
func (c *Conn) sendLoginDoorSkill() {
	c.mu.Lock()
	var level, prof int
	var ok bool
	if c.evState != nil {
		level, prof, ok = doorSkillPanelOf(c.evState.Attrs)
	}
	c.mu.Unlock()
	if !ok {
		return
	}
	attrs := map[string]int{"门技等级": level, "门技熟练度": prof}
	if err := c.sendAttrRefresh(attrs); err != nil {
		c.log.Errorf("[#%d] 登录补发门技 0x7B 失败: %v", c.id, err)
		return
	}
	c.log.Infof("[#%d] 登录补发门技：等级 %d / 熟练度 %d", c.id, level, prof)
}

// sendAttrChange 把 evState.Attrs 中的属性写进 0x1E 载荷并整包重发。
//
// 定位：这是「面板重进/重登」级别的兜底刷新。逐次小额变更应优先用
// sendAttrRefresh（0x7B），因为那才是私服的实测行为。
//
// 为什么整包重发而非单字段包：0x1E 是客户端面板的唯一权威来源
// （文档 00 §三实测，发旧布局整包丢弃）；单字段 S→C 模板在反编译里
// 只找到 C→S 方向，没有可靠的 S→C 单属性包布局，宁可重发整包。
//
// attrs 为空时不做任何事（避免无谓刷屏）。
func (c *Conn) sendAttrChange(attrs map[string]int) error {
	if len(attrs) == 0 {
		return nil
	}
	c.mu.Lock()
	name, title := c.charName, c.charTitle
	mapID, x, y := c.lastMap, c.lastX, c.lastY
	st := c.evState
	c.mu.Unlock()
	title = vipTitleBytes(title, c.effectiveVipLevel()) // 0x1E 是定宽槽；每次重发都要带同一份 VIP 外号

	// 外观必须一起重发：这条 0x1E 是从模板重造的，不打外观补丁的话
	// 客户端会把角色刷回模板默认（男角色），玩家在游戏里会看到自己变性。
	merged := make(map[string]int, len(attrs)+len(appearanceAttrKeys))
	for k, v := range attrs {
		merged[k] = v
	}
	if st != nil {
		for _, k := range appearanceAttrKeys {
			if v, ok := st.Attrs[k]; ok {
				if _, set := merged[k]; !set {
					merged[k] = v
				}
			}
		}
	}

	payload, err := buildCharPayload(name, title, mapID, x, y, setup.money)
	if err != nil {
		return fmt.Errorf("构造 0x1E 基包: %w", err)
	}
	payload, err = patchCharAttrs(payload, merged)
	if err != nil {
		return fmt.Errorf("打属性补丁: %w", err)
	}
	if err := c.send(cmdCharData, payload); err != nil {
		return fmt.Errorf("下发 0x1E: %w", err)
	}
	c.log.Debugf("[#%d] 属性变更下发 0x1E（%d 字节）：%s", c.id, len(payload), describeAttrs(attrs))
	return nil
}

// describeAttrs 生成可读的属性变更摘要（按固定顺序，日志稳定）。
func describeAttrs(attrs map[string]int) string {
	order := []string{"实战经验", attrStudyPoints, "杀气", "金钱", "名声", "历练"}
	parts := make([]string, 0, len(attrs))
	for _, k := range order {
		if v, ok := attrs[k]; ok {
			parts = append(parts, fmt.Sprintf("%s=%d", k, v))
		}
	}
	// 剩余未列出的键（调试用）
	var rest []string
	for k := range attrs {
		found := false
		for _, o := range order {
			if k == o {
				found = true
			}
		}
		if !found {
			rest = append(rest, k)
		}
	}
	if len(rest) > 0 {
		parts = append(parts, "其它:"+strings.Join(rest, ","))
	}
	return strings.Join(parts, " ")
}

// sendPossessionChange 是「玩家持有物变更」的统一发送口：0x14 sub + 文本，
// 自动做简→繁规范化。标记、物品、金钱都属持有物，共用这一条通道。
//
// sub 由调用方指定，不能合并掉：
//   - DialogSubItemChange(0x08)：客户端据此改写本地状态。标记真帧用此值
//     （「得到標記﹕…」）；金钱「金錢改變﹗」也是 0x08。
//   - DialogSubSystem(0x03)：纯系统讯息，客户端不据此改状态。物品反馈沿用
//     历史值——目前没有 sub=0x08 的物品真帧，贸然改会引入未验证行为。
func (c *Conn) sendPossessionChange(sub byte, text string) error {
	safe := jyproto.SanitizeForBig5(text)
	if safe == "" {
		return nil
	}
	p, err := jyproto.BuildDialog14(sub, safe)
	if err != nil {
		return fmt.Errorf("构造 0x14 失败: %w", err)
	}
	if err := c.send(0x14, p); err != nil {
		return fmt.Errorf("下发 0x14 失败: %w", err)
	}
	return nil
}

// sendItemChange 更新物品数量并给一条 0x14 反馈。
//
// 物品槽位布局未定案（文档 13：0x1E 里是 5 字节记录数组，条数可变、无长度前缀），
// 强行写槽会推后名字/坐标造成整包错位。因此这里只更新 evState.Items，
// 并用系统讯息告知；真机验证物品栏刷新后再补 0x1E 物品区写入。
func (c *Conn) sendItemChange(items map[int]int, tables *jydata.Tables) error {
	if len(items) == 0 {
		return nil
	}
	lines := make([]string, 0, len(items))
	changedItems := map[int]int{}
	for id, delta := range items {
		if delta == 0 {
			continue
		}
		// 写回状态
		c.mu.Lock()
		if c.evState == nil {
			c.evState = jyevents.NewState()
		}
		c.evState.Items[id] += delta
		val := c.evState.Items[id]
		if val <= 0 {
			delete(c.evState.Items, id)
			val = 0
		}
		changedItems[id] = val
		c.mu.Unlock()

		name := itemDisplayName(id, tables)
		if name == "" {
			name = fmt.Sprintf("#%d", id)
		}
		if delta > 0 {
			lines = append(lines, fmt.Sprintf("获得 %s ×%d", name, delta))
		} else {
			lines = append(lines, fmt.Sprintf("失去 %s ×%d", name, -delta))
		}
	}
	c.saveItems(changedItems)
	if len(lines) == 0 {
		return nil
	}
	text := strings.Join(lines, "；")
	if err := c.sendPossessionChange(jyproto.DialogSubSystem, text); err != nil {
		return err
	}
	c.log.Infof("[#%d] 物品变更反馈: %s", c.id, text)
	return nil
}

// itemDisplayName 用 S2 的装备/药品表查物品名（ID 池见 S2 报告）。
func itemDisplayName(id int, tables *jydata.Tables) string {
	if tables == nil {
		return ""
	}
	uid := uint32(id)
	if eq, ok := tables.Equipment[uid]; ok && eq.Name != "" {
		return eq.Name
	}
	if med, ok := tables.Medicine[uid]; ok && med.Name != "" {
		return med.Name
	}
	return ""
}
