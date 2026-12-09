// Package jydata 定义私服 14 张数据表的纯内存结构，与协议层完全解耦。
//
// 数据来源：私服 data/ 的 gb18030 CSV；本仓库 cmd/jyserver/data/ 下为
// s2_convert_tables.py 转出的 UTF-8 副本（Go 标准库无 GB18030 解码器）。
//
// 本包只放数据结构与查询方法，不做任何网络收发。
package jydata

// Equipment 装备数据.csv（24 列，17442 条）。
//
// 八项人物属性是「增减量」而不是绝对值：原表里有 66 条负数，例如
// 「(精九)噬天战甲」臂力 -2、「大锅盖」悟性 -24、「强效护手」流血 -4。
// 这些是设计上的减益，必须用有符号读取，不能当 0 丢掉。
// 与 Medicine 的同类字段保持一致，都用 int32。
type Equipment struct {
	ItemID         uint32
	Type1, Type2   uint32
	Name           string // itenae
	Weight         float64
	SpecialType    uint32
	EffectiveValue uint32
	Attack         uint32
	Defense        uint32
	Durability     uint32
	Price          uint32
	Bleed          int32  // 流血
	Strength       int32  // 臂力
	Courage        int32  // 胆识
	Comprehension  int32  // 悟性
	Fortune        int32  // 富源
	Constancy      int32  // 定力
	Agility        int32  // 机敏
	Constitution   int32  // 根骨
	Commodity      uint32 // 商品
	Broadcast      uint32 // 是否广播
	Trade          uint32 // 交易
	Escort         uint32 // 托镖
	Store          uint32 // 存放
}

// SkillCoef 武学系数.csv（19 列，848 条）。
type SkillCoef struct {
	ID                  uint32
	Type                uint32
	BaseSchool          uint32
	Name                string
	GBKName             string
	EquipPos            string
	School              string
	MaxLevel            uint32
	Attr                string
	Gender              uint32
	Proficiency         float64
	Attack              uint32
	Defense             uint32
	UseEffect           string
	PassiveEffect       string
	MartialMaxLevel     uint32
	Gather, Crit, Dodge uint32
}

// Mob MOB数据.csv（18 列，6745 条）。
type Mob struct {
	ID                  uint32
	Big5Name, GBKName   string
	Combat              uint32
	HP, Attack, Defense uint32
	Dodge, Hit          uint32
	MoveRange, Gather   uint32
	School              uint32
	SkillID             uint32
	Level               uint32
	Reserved            [3]string
	DeathTrigger        string
}

// Drop NPC掉落.csv（9 列，6397 条）。A~F 为六组掉落物品 id。
type Drop struct {
	ID    uint32
	Name  string
	Slots [6]uint32
	Rate  uint32
}

// Medicine 药品.csv（44 列，937 条）。
type Medicine struct {
	ID                                   uint32
	Name                                 string
	Durability, Weight, Price            uint32
	Jing, MaxJing, Qi, MaxQi             int32
	Shen, MaxShen, Nei, MaxNei           int32
	Attack, PermAttack, Defense, PermDef int32
	Fame, Exp, SkillProf, TechProf       int32
	Poison, Water, Food, Study, Combat   int32
	Killing                              int32
	Drunk, Deviation, InternalInjury     int32
	Bleeding, Confusion, Paralysis       int32
	QiDisorder, LovePoison, SnakePoison  int32
	Strength, Courage, Comprehension     int32
	Fortune, Constancy, Agility          int32
	Constitution                         int32
	MaxUse                               int32
}

// Mark 标记.csv（3 列，6124 条）。第一列是行序号，第二列 `id:名称` 才是事件引用的标记 id。
type Mark struct {
	RowID uint32
	ID    uint32
	Name  string
	Type  uint32
}

// MallItem 商城.csv（3 列，87 条）。
type MallItem struct {
	ID    uint32
	Name  string
	Price uint32
}

// Quiz 答题.csv（3 列，324 条）。
type Quiz struct {
	ID       uint32
	Question string
	Answer   string
}

// Exchange 兑换.csv（5 列，7 条）。
type Exchange struct {
	Seq    uint32
	Need   string // `物品id:数量;…`
	Give   uint32
	Desc   string
	Points uint32
}

// AntiCheat 防挂验证.csv（19 列，145 条）：学习某武功的静态条件。
type AntiCheat struct {
	SkillCode     uint32
	Cond          [3]uint32
	Level         [3]uint32
	Strength      uint32
	Courage       uint32
	Comprehension uint32
	Fortune       uint32
	Constancy     uint32
	Agility       uint32
	Constitution  uint32
	Fame          uint32
	Exp           uint32
	Combat        uint32
	OnlineTime    uint32
	School        uint32
}

// SpawnEntry 是「刷怪表.csv」的一行：某地图某点号的一档刷怪。
//
// 这是本服**自建**的怪物分布，不来自原版：原版服务端没有可读的刷怪表，
// 它是用 `39192 + 3×(map−13000) + 档位` 这类公式现场算出来的（见逆向分析 62）。
//
//	Map    = 0        → 任意地图
//	Point  = -1       → 该图任意点号
//	Count  = 6 或 4-6 → 固定数量，或区间内随机
//	Weight <= 0       → 按 1 处理
//
// 同一 (Map, Point) 有多行时按权重抽一行，再用该行的怪物与数量入场。
type SpawnEntry struct {
	Map      uint16
	Point    int64
	MobID    uint32
	CountMin int
	CountMax int
	Weight   float64
	Note     string
}

// Tables 是静态表的内存索引，按 id 查。
type Tables struct {
	Equipment  map[uint32]*Equipment
	Skills     map[uint32]*SkillCoef
	Mobs       map[uint32]*Mob
	Drops      map[uint32]*Drop
	Medicine   map[uint32]*Medicine
	Marks      map[uint32]*Mark
	Mall       map[uint32]*MallItem
	Quizzes    map[uint32]*Quiz
	Exchanges  map[uint32]*Exchange
	AntiCheats map[uint32]*AntiCheat
	Spawns     []*SpawnEntry // 刷怪表：顺序扫描，条数很小

	// 宝盒内容：本服自建表，boxID → 固定内容列表（顺序即下发顺序）。
	// 私服用 89 个 itemID 硬编码分支，这里把「100% 固定物品」那一类提出来配置化；
	// 随机/几率类以后单独适配，不塞进这张表。
	GiftBoxes map[uint32][]GiftBoxItem

	// 宝盒名称：宝盒内容.csv 的「宝盒名称」列，供管理工具展示。
	// 和 GiftBoxes 一样按 boxID 索引；没填名字时界面退回「宝盒 <id>」。
	GiftBoxNames map[uint32]string

	// 飞天行空目标表：官服 C→S 0x99 2D <u32 序号> 里的序号（1-based）
	// → 目标地图/落点。候选清单本身在客户端 cityportals.dat 本地，
	// 服务端只需按序号查出坐标并下发 0x08（官服真帧定案，2026-12-09）。
	FeitianTargets map[uint32]*FeitianTarget
}

// FeitianTarget 是飞天行空列表里的一条传送目标。
// Seq 从 1 开始，与客户端「飞天行空」窗口里的顺序一致。
// 名称来自 cityportals.dat 的 Big5 字段，只用于日志/排查，不下发。
type FeitianTarget struct {
	Seq   uint32
	Name  string
	MapID uint16
	X     uint16
	Y     uint16
}

// GiftBoxItem 是宝盒里的一件固定物品。
// Count 是数量，实际下发仍逐件发 0x77（与礼盒、地面拾取的已验证帧序一致）。
type GiftBoxItem struct {
	ItemID uint32
	Count  int
}

// NewTables 建空索引。
func NewTables() *Tables {
	return &Tables{
		Equipment:      map[uint32]*Equipment{},
		Skills:         map[uint32]*SkillCoef{},
		Mobs:           map[uint32]*Mob{},
		Drops:          map[uint32]*Drop{},
		Medicine:       map[uint32]*Medicine{},
		Marks:          map[uint32]*Mark{},
		Mall:           map[uint32]*MallItem{},
		Quizzes:        map[uint32]*Quiz{},
		Exchanges:      map[uint32]*Exchange{},
		AntiCheats:     map[uint32]*AntiCheat{},
		GiftBoxes:      map[uint32][]GiftBoxItem{},
		GiftBoxNames:   map[uint32]string{},
		FeitianTargets: map[uint32]*FeitianTarget{},
	}
}

// Counts 返回 10 张表各自的载入条数，供冷启动日志逐表对账。
func (t *Tables) Counts() map[string]int {
	if t == nil {
		return nil
	}
	return map[string]int{
		"装备数据":  len(t.Equipment),
		"武学系数":  len(t.Skills),
		"MOB数据": len(t.Mobs),
		"NPC掉落": len(t.Drops),
		"药品":    len(t.Medicine),
		"标记":    len(t.Marks),
		"商城":    len(t.Mall),
		"答题":    len(t.Quizzes),
		"兑换":    len(t.Exchanges),
		"防挂验证":  len(t.AntiCheats),
		"刷怪表":   len(t.Spawns),
		"宝盒内容":  len(t.GiftBoxes),
		"宝盒名称":  len(t.GiftBoxNames),
		"飞天行空":  len(t.FeitianTargets),
	}
}

// ItemExists 判断 id 是否在「标记/物品」共用 ID 池中。
// S1 审计已证实私服标记与物品共用 ID 池（例 62202 在标记表却当物品用）。
func (t *Tables) ItemExists(id uint32) bool {
	if t == nil {
		return false
	}
	if _, ok := t.Equipment[id]; ok {
		return true
	}
	if _, ok := t.Medicine[id]; ok {
		return true
	}
	_, ok := t.Marks[id]
	return ok
}

// Skill 按 id 取武学系数。
func (t *Tables) Skill(id uint32) (*SkillCoef, bool) {
	if t == nil {
		return nil, false
	}
	v, ok := t.Skills[id]
	return v, ok
}
