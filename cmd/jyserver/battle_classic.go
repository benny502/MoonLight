package main

import (
	"math"
	"math/rand"
)

// 17173 攻防公式（2003-02-24《攻防计算公式金庸》，作者黄飞鸿）的工程实现。
//
// 原文（见逆向分析 74 §3）：
//
//	掉血值   = 攻击总值 / 防御总值
//	攻击总值 = 特殊武功攻击值 × 基本武功加成 × 装备实战攻击加成
//	特殊武功攻击值 = T³ × W          T=武功等级，W=武功攻击系数
//	基本武功加成   = 1 + 0.002×基本武功 + 0.001×基本内功
//	装备实战攻击加成 = 1 + 0.01×装备攻 + 0.01×实战虚拟装备攻（每 1000 万实战 = +10 攻）
//	防御侧对称：特殊武功防御值 = T² × F，基本武功换成拆招卸力。
//
// 【本文件不做什么】
//   - 不替换默认 diff 模型。classic 是新增的第三套，只在 damage_model=classic 时启用；
//   - 不碰 JYPanda 的差值型 Attack-Prevent（那是另一套 mod 的实现）。
//
// 【数值量级的关键坑】原文 W 是小数（寂灭爪 0.383），而私服 武学系数.csv
// 把 W 放大成整数（寂灭爪 298、基本刀法 200）。若直接拿表值进 T³×W，
// T=10 就能算出 20 万攻击，比值型掉血成百上千。故所有表系数统一乘
// ClassicCoefScale（默认 0.001）还原到原文小数域。

const (
	classicModel = "classic"

	// 比值型（版本 A）：Damage = TotalAtk / TotalDef，再叠加随机浮动与上下限。
	classicRatio = "ratio"
	// 差值型（版本 B）：Damage = TotalAtk - TotalDef，下限 ClassicMinDamage。
	classicDiff = "diff"
)

// classicAtkInput 玩家一次攻击的公式输入。字段与用户给定公式一一对应。
type classicAtkInput struct {
	SkillLevel float64 // T：特殊武功等级
	Coef       float64 // W：武功攻击系数（表值 × coefScale）
	BaseSkill  float64 // 基本武功等级
	BasicInner float64 // 基本内功等级
	WeaponAtk  float64 // WeaponA：匹配武器攻击强度
	Combat     float64 // 实战经验（折算虚拟装备攻 = combat/1e7*10）
	StateMul   float64 // 状态倍率（内伤/狂暴/buff 等），默认 1
}

// classicDefInput 受击方（怪物）的公式输入，与攻击侧对称。
type classicDefInput struct {
	SkillLevel float64 // T：防御武功等级
	Coef       float64 // F：防御系数（表值 × coefScale）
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

// classicDamage 按选定公式算一次伤害。
//
// variant:
//   - classicRatio（版本 A）：TotalAtk/TotalDef，再 × ClassicRatioScale 落到气血尺度；
//   - classicDiff（版本 B）：TotalAtk-TotalDef，再 × ClassicDiffScale。
//
// 两者都走 0~jitter% 的正向浮动（与 diff 模型一致：基准 1 时浮动为 0），
// 最后钳到 [1, maxDamage]。
func classicDamage(atk, def float64, variant string, ratioScale, diffScale float64, jitterPct int, minDamage, maxDamage int32) int32 {
	if minDamage < 1 {
		minDamage = 1
	}
	if maxDamage < minDamage {
		maxDamage = 1 << 30
	}

	var d float64
	switch variant {
	case classicDiff:
		d = (atk - def) * diffScale
	default:
		// 比值型：防御为 0（或缺失）时按「打空」处理，给一个较高但有限的值。
		if def <= 0 {
			d = atk * ratioScale
		} else {
			d = atk / def * ratioScale
		}
	}

	base := int32(math.Floor(d))
	if base < minDamage {
		base = minDamage
	}

	if jitterPct > 0 && base > 0 {
		if jitterPct > 100 {
			jitterPct = 100
		}
		span := int(base) * jitterPct / 100
		base += int32(rand.Intn(span + 1))
	}
	if base > maxDamage {
		base = maxDamage
	}
	return base
}
