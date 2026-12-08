package main

// 特技伤害模型（2026-12-08 用户定案，代号 skill）。
//
// 【为什么不用怪血作基准】
//   旧普攻模型 `怪HP/10 × supp × eff` 有个反直觉后果：同一个玩家打越强的怪，
//   单次伤害数字反而越大（因为基准就是怪自己的血量）。用户 12:21 明确指出这点，
//   所以特技改成**绝对伤害**：伤害只由玩家攻击力、武学威力、武学等级、实战决定，
//   怪只通过防御参与，不再乘怪血。
//
// 【公式：在普攻基准上连乘】
//
//	特技攻击力 = P × 0.44 × W × gL × gC × min(1, supp)
//	特技伤害   = max(普攻伤害+1, round(特技攻击力 − 怪防))
//
//	P × 0.44 = basicAttackDamage（普攻减防前的攻击力，见 battle_formula.go）
//	W  = 1 + 武学攻/400             基本 200→1.5，气化 80→1.2，野球拳 450→2.125
//	gL = 1 + min(等级/100, 1.5)^1.4 × 25   0 级 1 倍，35 级 6.8 倍，100 级 26 倍，150 级及以上 45 倍
//	gC = 1 + (log10(1+实战)/8)^3.5 × 6  1 亿封顶：0 时 1 倍，1 亿 7 倍
//	压制系数 = min(1, supp)        占优不加成，只在劣势时减伤
//
// 【为什么 W 托底 1、为什么还要 +1 地板】
//   用户 2026-12-08 14:45：「特技的曲线必须高于普功，从起始点开始就是这样」。
//   三个因子都 ≥1 ⇒ 乘算结果必然 ≥ 基准，所以「攻击力」层面已经恒不弱于普攻；
//   但减防是两条链路各减一次，攻击力被怪防吃光时会双双落到下限 1。
//   这时再加一条「至少比普攻多 1 点」的地板，保证严格高于，而不是打平。
//   之前 W 托底写 0.5（基本 200→1.0、气化 80→0.7），低攻门派武学从第一击起
//   就弱于普攻 —— 正是用户这次否决的点。
//
// 【普攻为什么不吃 gL / gC】用户同一次定案：普攻是**加算**链路，只作前期过渡。
//   详见 battle_formula.go 的 privateMobDamage。
//
// 【为什么压制要封顶 1】
//   supp 不封顶时，实战 1 亿打流氓（实战 300）得到 supp=√(1e8/300)≈577，
//   伤害会变成几千万 —— 从「随怪血膨胀」换成「随压制膨胀」，同样反直觉。
//   封顶后占优只表示「不被压制」，碾压靠怪血少、击数少来体现。
//
// 【暴击】私服 `游戏框架.ecode:33`：暴击 = 心法暴击列 / 250 × 心法级数，
//   判定 `rand(1,100) < 暴击`，触发后伤害固定 ×2（用户 12:15 定案，不用私服的随机 2~5 倍）。

import (
	"math"
	"math/rand"

	"jyserver/internal/jydata"
)

const (
	// 【等级轴为什么按绝对等级，不按 MaxLevel 归一】
	// 用户 2026-12-08 15:02：「配置表里的大部分武功无法学到 200 级，所以不能以
	// 200 级作为终点去设计」。实测武学系数.csv 的「最大等级」列：
	// 100 级 410 门（最多）、200 级 301 门、180 级 58 门、500 级 54 门、150 级 14 门。
	// 若用 level/MaxLevel，200 级武学练到 100 级只有 0.5 进度，gL 只拿到一半，
	// 而同样练到 100 级的 100 级武学已经满曲线 —— 同等级不同待遇，且把 200 级
	// 当成了「满」，与「大部分武学到不了 200」的事实冲突。
	// 现在统一用 `level / skillLevelRef`（100 级 = 1.0 进度），封顶 1.5（150 级）：
	//   35 级 → 0.35   100 级 → 1.0   150 级及以上 → 1.5
	//
	// skillLevelExp / skillLevelGain 由用户锚点反解：
	// 「十万实战配 30~40 级门派武学，跟怪实战相当时要能秒杀怪物」。
	// 旧版 ^3.5 × 5 在 35 级只到 1.02 倍，等于等级不涨伤害，10 万实战打苏普要 24 击。
	skillLevelRef   = 100.0 // 标准等级：100 级 = 1.0 进度
	skillLevelCap   = 1.5   // 进度封顶：150 级封顶，200/500 级不再额外放大
	skillLevelExp   = 1.4   // 曲线指数（前段温和、后段加速）
	skillLevelGain  = 25.0  // 100 级 26 倍，150 级及以上 45 倍
	skillCombatExp  = 3.5   // 实战曲线指数
	skillCombatGain = 6.0   // 实战 1 亿时 gC = 1 + 6 = 7
	skillCritMult   = 2.0   // 暴击固定双倍
)

// skillWeaponPower 是武学威力系数 W = 1 + 武学攻/400。
//
// 托底 1 而不是 0.5：用户 2026-12-08 14:45 要求「特技从起始点就高于普攻」，
// 而特技 = 普攻基准 × W × gL × gC，W 只要小于 1，低攻门派武学就会被普攻反超。
// 现在 攻 80 的气化剑术是 1.2 倍、攻 200 的基本武功 1.5 倍、攻 450 的野球拳 2.125 倍。
func skillWeaponPower(sk *jydata.SkillCoef) float64 {
	if sk == nil {
		return 1
	}
	return 1 + float64(sk.Attack)/400
}

// skillLevelCurve 是等级曲线 gL：1 + min(等级/100, 1.5)^1.4 × 25。
//
// 按**绝对等级**归一，不看武学自己的最大等级（理由见常量块）。
// 100 级 = 26 倍，150 级及以上 = 45 倍，0 级 = 1 倍。
func skillLevelCurve(level float64) float64 {
	if level < 0 {
		level = 0
	}
	prog := clampFloat(level/skillLevelRef, 0, skillLevelCap)
	return 1 + math.Pow(prog, skillLevelExp)*skillLevelGain
}

// skillCombatCurve 是实战曲线 gC：1 + (log10(1+实战)/8)^3.5 × 2，1 亿封顶。
func skillCombatCurve(combat float64) float64 {
	if combat < 0 {
		combat = 0
	}
	prog := clampFloat(math.Log10(1+combat)/8, 0, 1)
	return 1 + math.Pow(prog, skillCombatExp)*skillCombatGain
}

// skillPowerMultiplier 把武学威力、等级曲线、实战曲线合成一个总倍率。
func skillPowerMultiplier(sk *jydata.SkillCoef, level, combat float64) float64 {
	return skillWeaponPower(sk) * skillLevelCurve(level) * skillCombatCurve(combat)
}

// skillDamage 算一次特技的绝对伤害。
//
//	damage = max(普攻伤害+1, round(P × 0.44 × W × gL × gC × min(1,supp) − 怪防))
//
// 怪防直接减在最后，所以同一玩家打防越高的怪伤害越低，不随怪血变化。
// 地板保证「特技严格高于同条件普攻」，见文件头。
func skillDamage(power float64, sk *jydata.SkillCoef, level, combat float64, mobDef int32, playerCombat, mobCombat float64) int32 {
	base := basicAttackDamage(power, playerCombat, mobCombat)
	dmg := base*skillPowerMultiplier(sk, level, combat) - float64(mobDef)

	// 地板：与 privateMobDamage 同一套取整（先 max(1,…) 再四舍五入），再 +1。
	basicDmg := int32(math.Round(math.Max(1, base-float64(mobDef))))
	if dmg < float64(basicDmg)+1 {
		dmg = float64(basicDmg) + 1
	}

	if dmg > math.MaxInt32 {
		return math.MaxInt32
	}
	return int32(math.Round(dmg))
}

// skillCritRate 是暴击率（百分点），私服 `游戏框架.ecode:33`：
//
//	暴击 = 心法暴击列 / 250 × 心法级数
//
// 心法暴击列 10、满级 200 ⇒ 8%。
func skillCritRate(heartCrit uint32, heartLevel float64) float64 {
	return float64(heartCrit) / 250 * heartLevel
}

// rollSkillCrit 按暴击率掷一次，命中则返回 2 倍伤害。
//
// 用包级 rand（与 battleHitRoll 同源）而不是每连接一个 *rand.Rand：
// math/rand 的包级函数内部走 lockedSource，多个连接 goroutine 并发调用是安全的；
// 自带 *rand.Rand 则要额外加锁，且会让随机序列依赖连接状态。
//
// 判定照抄私服 `rand(1,100) < 暴击` 的方向，只是把边界写清楚：
// rand.Intn(100)+1 ∈ [1,100]，暴击率 100 时必中、0 时必不中。
func rollSkillCrit(dmg int32, critRate float64) (int32, bool) {
	if critRate <= 0 {
		return dmg, false
	}
	if rand.Intn(100)+1 > int(critRate) {
		return dmg, false
	}
	out := int32(float64(dmg) * skillCritMult)
	if out < 1 {
		out = 1
	}
	return out, true
}

// skillInnerCost 返回一次特技的内力与杀气消耗，抄私服 `名门程序集.ecode:159 战斗扣内`：
//
//	基础武功（武学类型 0）          不扣
//	门派武功（类型 1）              内力 −1
//	绝技（类型 2）                  内力 −50，杀气 −5000
//
// 私服另有「玄玉效果 / 内力不减丹」两档减免，本服没有这两个状态，不实现。
func skillInnerCost(sk *jydata.SkillCoef) (nei, kill int) {
	if sk == nil {
		return 0, 0
	}
	switch sk.Type {
	case 0:
		return 0, 0
	case 2:
		return 50, 5000
	default:
		return 1, 0
	}
}

// isSpecialSkill 判断当前招式是否走特技链路。
// 0xD7 的 type=03（门派武功 / 绝技）是直接依据；未上报时回退到武学系数表的类型。
func isSpecialSkill(skillType byte, sk *jydata.SkillCoef) bool {
	if skillType == 0x03 {
		return true
	}
	if skillType == 0x02 {
		return false
	}
	return sk != nil && sk.Type != 0
}
