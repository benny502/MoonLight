package main

import (
	"jyserver/internal/jydata"
)

// 17173 公式零件的输入装配：所有参数从存档/静态表推导，标量系数写死在代码里。
// 旧的 classic_* 配置项已删除；T/W 优先取 C→S 0xD7 当击上报的 type=02 基础武功，
// 没有上报才取已学基础武功里等级最高的一门。与装备/灯笼无关（用户定案）。

const (
	classicCoefScale        = 0.001 // 武学系数.csv 的整数列 → 原文小数域
	classicDefaultBaseSkill = 10    // 一门基础武功都没学时的兜底等级
)

// classicAttackInput 把「存档 + 静态表」拼成 17173 公式的攻方输入。
func classicAttackInput(c *Conn, tables *jydata.Tables) classicAtkInput {
	in := classicAtkInput{StateMul: 1}

	// T / W：优先取客户端 C→S 0xD7 逐击上报的**当前招式**（逆向分析-74 §8.6）。
	// 招式编号 = 武学ID×100 + 式序（801201=搏击格斗8012 第1式，800301=基本剑法8003）。
	// 只在 type=02（基础武功）时采用；门派/绝技(03)、内功(AE) 回退到已学基础武功。
	reportedID, reported := classicReportedBaseSkill(c)

	if reported {
		in.SkillLevel = classicSkillLevelOf(c, int(reportedID))
	}
	if in.SkillLevel <= 0 {
		in.SkillLevel = classicBaseSkillOf(c, tables)
	}

	// W：武功攻击系数，必须与 T 同源。
	if reported {
		in.Coef = classicCoefOfSkill(tables, reportedID)
	}
	if in.Coef <= 0 {
		in.Coef = classicAtkCoefOf(c, tables)
	}

	// BaseSkill / BasicInner：用户公式里 BaseSkill 与 T 是同一个「基础武功」。
	if reported {
		in.BaseSkill = in.SkillLevel
	} else {
		in.BaseSkill = classicBaseSkillOf(c, tables)
	}
	in.BasicInner = classicSkillLevelOf(c, 8006) // 基本内功 ID 实证

	// WeaponA：从已装备物品求和（装备系统 attrTotalWeaponStrength）。
	in.WeaponAtk = classicWeaponAtkOf(c, tables)
	// Combat：从存档实战经验读取。
	in.Combat = classicCombatOf(c)
	return in
}

// classicDefenseInput 把「静态表」拼成受击方（怪物）的防方输入。
func classicDefenseInput(tables *jydata.Tables, mobID uint32) classicDefInput {
	in := classicDefInput{
		StateMul:   1,
		Combat:     0, // 怪物实战：原文虚拟防御按「每 1000 万 +10」，本服不计
		BlockSkill: classicDefaultBaseSkill,
		ArmorDef:   0, // 怪物没有防具字段，按 0
	}

	mob := tableMob(tables, mobID)
	if mob != nil {
		// T：防御武功等级，默认取 MOB.等级。
		in.SkillLevel = float64(mob.Level)
		// F：防御系数，优先查 武学系数.csv.防（按 MOB.武功ID）。
		if mob.SkillID != 0 {
			if sk, ok := tables.Skill(mob.SkillID); ok {
				in.Coef = float64(sk.Defense) * classicCoefScale
			}
		}
		if in.Coef <= 0 {
			// 黄狗这类 mob 的 武功ID=0，没有 F 可查。用 MOB.防/等级² 反推，
			// 使 T²×F ≈ MOB.防，保持防御总值的量级与原表一致。
			if in.SkillLevel > 0 {
				in.Coef = float64(mob.Defense) / (in.SkillLevel * in.SkillLevel)
			}
		}
		in.BasicInner = 0 // 怪物没有内功等级字段，按 0
	}
	return in
}

// tableMob 仅按 id 取 MOB 表条目。
func tableMob(t *jydata.Tables, id uint32) *jydata.Mob {
	if t == nil {
		return nil
	}
	return t.Mobs[id]
}

// classicSkillLevelOf 读存档里某武功 ID 的等级（Skills 是 map[字符串ID]等级）。
func classicSkillLevelOf(c *Conn, id int) float64 {
	if c == nil || c.evState == nil {
		return 0
	}
	n := c.evState.Skills[id]
	return float64(n)
}

// 基础武功 ID 列表（武学系数.csv，门派=「基本功」那一族，用户定案）。
//
// 「基础武功」= 基本刀法/枪法/剑法/鞭法/棍法/刺术 + 搏击格斗（拳脚）。
// 表里**没有**「基本拳法」，拳脚对应的是 8012 搏击格斗。
//
// ⚠️ 用户定案：基础武功**与装备无关**，只看玩家学会的等级。
var classicBaseSkillIDs = []uint32{
	8001, // 基本刀法
	8002, // 基本枪法
	8003, // 基本剑法
	8004, // 基本鞭法
	8005, // 基本棍法
	8007, // 基本刺术
	8012, // 搏击格斗（拳脚）
}

// classicBaseSkillOf 玩家已学基础武功的等级，取最高等级；全没学用固定兜底 10。
func classicBaseSkillOf(c *Conn, tables *jydata.Tables) float64 {
	best := 0.0
	for _, id := range classicBaseSkillIDs {
		if n := classicSkillLevelOf(c, int(id)); n > best {
			best = n
		}
	}
	if best > 0 {
		return best
	}
	return classicDefaultBaseSkill
}

// classicReportedBaseSkill 取客户端 0xD7 当前上报的基础武功武学 ID。
// 只对 type=02「基础武功」生效：招式编号 = 武学ID×100 + 式序。
// 未上报 / 门派绝技 / 内功招式都返回 (0,false)，由调用方回退到已学基础武功。
//
// 调用方 applyBattleHit 已持有 c.mu，这里只读字段，绝不加锁。
func classicReportedBaseSkill(c *Conn) (uint32, bool) {
	if c == nil || c.battleSkillNo == 0 || c.battleSkillType != 0x02 {
		return 0, false
	}
	id := c.battleSkillNo / 100
	if id == 0 {
		return 0, false
	}
	return id, true
}

// classicCoefOfSkill 按指定武学 ID 取攻击系数 W（武学系数.csv.攻 × classicCoefScale）。
// 用于「0xD7 上报了具体招式」时，W 必须跟 T 是同一门武功。
func classicCoefOfSkill(tables *jydata.Tables, skillID uint32) float64 {
	if tables == nil {
		return 0
	}
	if sk, ok := tables.Skill(skillID); ok {
		return float64(sk.Attack) * classicCoefScale
	}
	return 0
}

// classicAtkCoefOf 基础武功的攻击系数 W（武学系数.csv 的 攻 列）。
// 表里这一族攻列统一 200；取「玩家练得最高的那门」的 W，没学就用第一门。
func classicAtkCoefOf(c *Conn, tables *jydata.Tables) float64 {
	if tables == nil {
		return 0
	}
	bestID := classicBaseSkillIDs[0]
	bestLv := -1.0
	for _, id := range classicBaseSkillIDs {
		lv := classicSkillLevelOf(c, int(id))
		if lv > bestLv {
			bestLv, bestID = lv, id
		}
	}
	if sk, ok := tables.Skill(bestID); ok {
		return float64(sk.Attack) * classicCoefScale
	}
	return 0
}

// classicCombatOf 读存档实战经验（Attrs["实战经验"]）。
func classicCombatOf(c *Conn) float64 {
	if c == nil || c.evState == nil {
		return 0
	}
	return float64(c.evState.Attrs["实战经验"])
}

// classicWeaponAtkOf 取当前武器的攻击强度 WeaponA。
//
// 2026-12-07 起改读物品装备系统算好的 `总共武器强度`（equipment.go）：
// 光身武器强度 + 已穿装备的攻击列之和。灯笼武功槽存的是武功 ID，不是物品 ID。
func classicWeaponAtkOf(c *Conn, tables *jydata.Tables) float64 {
	// 调用方 applyBattleHit 已持有 c.mu，不能再加锁（会死锁）。
	if c == nil || c.evState == nil {
		return 0
	}
	return float64(c.evState.Attrs[attrTotalWeaponStrength])
}
