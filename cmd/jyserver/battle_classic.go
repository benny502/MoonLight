package main

// 17173 攻防公式（2003-02-24《攻防计算公式金庸》，作者黄飞鸿）的结构化实现。
//
// 原文（见逆向分析 74 §3）：
//
//	攻击总值 = 特殊武功攻击值 × 基本武功加成 × 装备实战攻击加成
//	特殊武功攻击值 = T³ × W          T=武功等级，W=武功攻击系数
//	基本武功加成   = 1 + 0.002×基本武功 + 0.001×基本内功
//	装备实战攻击加成 = 1 + 0.01×装备攻 + 0.01×实战虚拟装备攻（每 1000 万实战 = +10 攻）
//	防御侧对称：特殊武功防御值 = T² × F，基本武功换成拆招卸力。
//
// 这里只保留公式零件：本服主伤害链（battle_formula.go / skill_formula.go）直接引用
// 这些倍率结构；旧的 damage_model=classic 整套分支与比值/差值缩放已删除。
// 武学系数.csv 的攻/防列是放大过的整数，统一乘 classicCoefScale 还原到原文小数域。

// classicAtkInput 玩家一次攻击的公式输入。字段与用户给定公式一一对应。
type classicAtkInput struct {
	SkillLevel float64 // T：特殊武功等级
	Coef       float64 // W：武功攻击系数（表值 × classicCoefScale）
	BaseSkill  float64 // 基本武功等级
	BasicInner float64 // 基本内功等级
	WeaponAtk  float64 // WeaponA：匹配武器攻击强度
	Combat     float64 // 实战经验（折算虚拟装备攻 = combat/1e7*10）
	StateMul   float64 // 状态倍率（内伤/狂暴/buff 等），默认 1
}

// classicDefInput 受击方（怪物）的公式输入，与攻击侧对称。
type classicDefInput struct {
	SkillLevel float64 // T：防御武功等级
	Coef       float64 // F：防御系数（表值 × classicCoefScale）
	BlockSkill float64 // 拆招卸力等级（对应攻击侧的基本武功）
	BasicInner float64 // 基本内功等级
	ArmorDef   float64 // 防具防御强度
	Combat     float64 // 实战经验
	StateMul   float64 // 状态倍率
}

// classicBasePower 基础武功威力：T³ × W（攻击侧）。防御侧用 classicPower2。
func classicBasePower(level, coef float64) float64 {
	if level < 0 {
		level = 0
	}
	return level * level * level * coef
}

// classicPower2 防御武功威力：T² × F。
func classicPower2(level, coef float64) float64 {
	if level < 0 {
		level = 0
	}
	return level * level * coef
}

// classicBasicMul 基础加成乘数：1 + 0.002×基本武功 + 0.001×基本内功。
func classicBasicMul(baseSkill, basicInner float64) float64 {
	return 1 + 0.002*baseSkill + 0.001*basicInner
}

// classicEquipMul 装备+实战倍率：1 + 0.01×装备攻 + 0.01×实战虚拟装备攻。
// 原文：每 1000 万实战 = +10 虚拟攻 ⇒ VirtualA = combat / 1e7 * 10。
func classicEquipMul(equip, combat float64) float64 {
	if combat < 0 {
		combat = 0
	}
	virtual := combat / 1e7 * 10
	return 1 + 0.01*equip + 0.01*virtual
}

// classicTotalAtk 攻击总值：T³×W × 基础加成 × 装备实战加成 × 状态倍率。
func classicTotalAtk(in classicAtkInput) float64 {
	state := in.StateMul
	if state <= 0 {
		state = 1
	}
	return classicBasePower(in.SkillLevel, in.Coef) *
		classicBasicMul(in.BaseSkill, in.BasicInner) *
		classicEquipMul(in.WeaponAtk, in.Combat) * state
}

// classicTotalDef 防御总值：T²×F × 拆招加成 × 装备实战加成 × 状态倍率。
func classicTotalDef(in classicDefInput) float64 {
	state := in.StateMul
	if state <= 0 {
		state = 1
	}
	return classicPower2(in.SkillLevel, in.Coef) *
		classicBasicMul(in.BlockSkill, in.BasicInner) *
		classicEquipMul(in.ArmorDef, in.Combat) * state
}
