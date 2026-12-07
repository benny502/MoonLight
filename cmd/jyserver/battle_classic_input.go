package main

import (
	"jyserver/internal/jydata"
)

// classicAttackInput 把「config + 存档 + 静态表」拼成 17173 公式的攻方输入。
//
// 参数来源优先级（用户给定公式的每个量都尽量取真值）：
//  1. config.ini 里 classic_* 显式值 > 0 → 直接用（调参/复刻抓包用）；
//  2. 否则从存档/静态表推导；
//  3. 都拿不到 → 用 ClassicDefaultBaseSkill 等兜底。
//
// T/W 优先取玩家 C→S 0xD7 当击上报的 type=02 基础武功；没有上报才从
// 已学的那几门「基本X法/搏击格斗」里取最高。与装备无关（用户定案）。
// 全没学才用 ClassicDefaultBaseSkill 兜底。
// MOB 40011 的武功ID 是 0，防方 F 需按 MOB.防反推。
func classicAttackInput(c *Conn, tables *jydata.Tables) classicAtkInput {
	in := classicAtkInput{
		StateMul: cfg.ClassicStateMul,
	}
	if in.StateMul <= 0 {
		in.StateMul = 1
	}

	// T / W：优先取客户端 C→S 0xD7 逐击上报的**当前招式**（逆向分析-74 §8.6）。
	// 招式编号 = 武学ID×100 + 式序（801201=搏击格斗8012 第1式，800301=基本剑法8003）。
	// 只在 type=02（基础武功）时采用——这样 T 就是公式里说的「基础武功等级」；
	// 门派/绝技(03)、内功(AE) 不走这套普攻基底，回退到已学基础武功。
	// 不根据武器推断，也不取 0x61 灯笼——那是选招式，不是当前出招。
	reportedID, reported := classicReportedBaseSkill(c)

	in.SkillLevel = cfg.ClassicAtkSkillLevel
	if in.SkillLevel <= 0 {
		if reported {
			in.SkillLevel = classicSkillLevelOf(c, int(reportedID))
		}
		if in.SkillLevel <= 0 {
			in.SkillLevel = classicBaseSkillOf(c, tables)
		}
	}

	// W：武功攻击系数。优先配置，否则查 武学系数.csv.攻 × coefScale。
	in.Coef = cfg.ClassicAtkCoef
	if in.Coef <= 0 {
		if reported {
			in.Coef = classicCoefOfSkill(tables, reportedID)
		}
		if in.Coef <= 0 {
			in.Coef = classicAtkCoefOf(c, tables)
		}
	}

	// BaseSkill / BasicInner：基本武功与基本内功等级。
	// 用户的公式里 BaseSkill 和 T 是同一个「基础武功」，故上报有效时同源。
	in.BaseSkill = cfg.ClassicBaseSkill
	if in.BaseSkill <= 0 {
		if reported {
			in.BaseSkill = in.SkillLevel
		} else {
			in.BaseSkill = classicBaseSkillOf(c, tables)
		}
	}
	in.BasicInner = cfg.ClassicBasicInner
	if in.BasicInner <= 0 {
		in.BasicInner = classicSkillLevelOf(c, 8006) // 基本内功 ID 实证
	}

	// WeaponA：武器攻击强度。优先配置，否则从已装备物品求和。
	in.WeaponAtk = cfg.ClassicWeaponAtk
	if in.WeaponAtk <= 0 {
		in.WeaponAtk = classicWeaponAtkOf(c, tables)
	}

	// Combat：实战经验。
	in.Combat = cfg.ClassicCombat
	if in.Combat <= 0 {
		in.Combat = classicCombatOf(c)
	}
	return in
}

// classicDefenseInput 把「config + 静态表」拼成受击方（怪物）的防方输入。
func classicDefenseInput(tables *jydata.Tables, mobID uint32) classicDefInput {
	in := classicDefInput{
		StateMul:   1,
		Combat:     0, // 怪物实战：MOB 表有，但原文实战虚拟防御按「每 1000 万 +10」；
		BlockSkill: cfg.ClassicBlockSkill,
		ArmorDef:   cfg.ClassicArmorDef,
	}
	if in.BlockSkill <= 0 {
		in.BlockSkill = cfg.ClassicDefaultBaseSkill
	}
	if in.ArmorDef <= 0 {
		in.ArmorDef = cfg.ClassicDefaultArmor
	}

	mob := tableMob(tables, mobID)
	if mob != nil {
		// T：防御武功等级，默认取 MOB.等级；未配置才用。
		in.SkillLevel = cfg.ClassicDefSkillLevel
		if in.SkillLevel <= 0 {
			in.SkillLevel = float64(mob.Level)
		}
		// F：防御系数，默认查 武学系数.csv.防（按 MOB.武功ID）。
		in.Coef = cfg.ClassicDefCoef
		if in.Coef <= 0 && mob.SkillID != 0 {
			if sk, ok := tables.Skill(mob.SkillID); ok {
				in.Coef = float64(sk.Defense) * cfg.ClassicCoefScale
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
// 之前按「灯笼里装备的武功系别」推导是错的（没抓过切换装备的包，
// 存档也没有装备字段），整条推导链已删除，等装备机制实现后再说。
var classicBaseSkillIDs = []uint32{
	8001, // 基本刀法
	8002, // 基本枪法
	8003, // 基本剑法
	8004, // 基本鞭法
	8005, // 基本棍法
	8007, // 基本刺术
	8012, // 搏击格斗（拳脚）
}

// classicBaseSkillOf 玩家已学基础武功的等级。
//
// 取所有基础武功里**已学的最高等级**：玩家练哪门基础武功就按哪门的等级算，
// 与当前装备/灯笼无关。全没学 → 用配置兜底。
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
	return cfg.ClassicDefaultBaseSkill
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

// classicCoefOfSkill 按指定武学 ID 取攻击系数 W（武学系数.csv.攻 × coefScale）。
// 用于「0xD7 上报了具体招式」时，W 必须跟 T 是同一门武功。
func classicCoefOfSkill(tables *jydata.Tables, skillID uint32) float64 {
	if tables == nil {
		return 0
	}
	if sk, ok := tables.Skill(skillID); ok {
		return float64(sk.Attack) * cfg.ClassicCoefScale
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
		return float64(sk.Attack) * cfg.ClassicCoefScale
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
// 光身武器强度 + 已穿装备的攻击列之和。灯笼武功槽存的是武功 ID，不是物品 ID，
// 不能拿它查 Equipment 表，所以那条路径已废弃。
func classicWeaponAtkOf(c *Conn, tables *jydata.Tables) float64 {
	// 调用方 applyBattleHit 已持有 c.mu，不能再加锁（会死锁）。
	if c == nil || c.evState == nil {
		return 0
	}
	return float64(c.evState.Attrs[attrTotalWeaponStrength])
}
