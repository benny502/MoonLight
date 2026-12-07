package main

import (
	"math"
	"math/rand"
	"strings"

	"jyserver/internal/jydata"
)

// 战斗伤害公式 —— 2026-12-07 自研「实战压制」模型（代号 suppress）。
//
// 【为什么推翻上一版 K=14 线性模型】
//   上午按挂机对照表把 K=14 标定成「伤害 ≥ 怪HP」，也就是一击秒杀。
//   用户当晚指出：这条链路是**普攻**，不该按特技的秒杀口径标定；
//   而且游戏里的「实战」实际承担的是别的游戏的**等级压制**职责。
//   MOB数据.csv 第 4 列正是怪的实战值，且与挂机表区间高度吻合：
//     流氓 300 ∈ 0~500      采花贼 8000 ∈ 500~1万
//     苏普 100000 ∈ 1万~30万 阿曼 450000 ∈ 30万~80万
//     浣熊 2e6 ∈ 80万~500万  简管家 1e7 ∈ 500万~3000万
//     城车 1e8 ∈ 1亿~3亿
//   所以压制轴直接取 `Mob.Combat`，不再自己从等级反推。
//
// 【公式】压制比 R = (玩家实战+1)/(怪实战+1)；怪打人时取倒数对称。
//
//	supp(R) = R>=1 ? √R : R^suppExpDown   // 占优温和、劣势衰减
//
//	玩家打怪 = max(1, round(怪HP/10 × supp × 攻防效率))
//	怪打玩家 = max(1, round(玩家血上限/10 × supp(倒数) × 攻防效率))
//
//   「10」是基准击数（用户定案）：实战相当、攻防相当时 10 击击杀/被击杀，
//   普攻有明确磨血过程。实战碾压时 supp 自然把击数压到 1（允许秒杀）。
//
// 【为什么劣势侧不是 R²】用户原本定 R²，但官服实测（初始账号打不良少年 = 7 点）
//   反解出 supp(1/1201) ≈ 0.24；而纯 R² 要等于 0.24 需要 R = 0.49，也就是只差 2 倍。
//   supp 必须单调递减 ⇒ 所有 R ≤ 0.49 都得 ≥ 0.24 ⇒ 低端必然被压成一条平线，
//   「被压制 2 倍」与「被压制 1000 倍」完全等价，击数顺序还会被整数取整噪声打乱
//   （实测 流氓45击 / 不良少年43击）。2026-12-07 23:55 用户改定为幂律 R^0.2。
//
// 【攻防效率】玩家打怪：eff = P / (P + 怪防)，取值 (0,1]，只看攻防。
//   实战不再进 eff —— 否则实战升高会把 eff 压小、抵消 supp 的增长，
//   实测表现为「实战越高越打不动」（2026-12-07 23:50 修正）。
//
// 【标定】官服实测：初始账号打不良少年（HP 300 / 防 2）约 7 点伤害。
//   本服当前角色 P≈83、suppExpDown=0.2 ⇒ 300/10 × 0.2421 × 0.9765 ≈ 7.09 ⇒ 7 点，吻合。
//
// 【随机因素】暴击从普攻链路**完全移除**：武学系数.csv 暴击列基本武功均为 10，
//   按私服 `10/250×级数` 只有 0.12，整数判定 1..100 恒不触发。
//   privateAttackWithCrit 保留为历史函数但主链路不再调用；攻特同样不参与。
//
// 【证据级别】本模型是工程自研（L0），依据挂机对照表（用户共识 L2）
//   + 本服数据表（L3），**不是官服真帧确证**。未经真帧回归不得写进 docs/战斗机制.md。

// privateAtkInput 是私服「人物攻击力」的全部输入。
type privateAtkInput struct {
	SkillAtk    float64 // 根据武功ID查攻(使用武功) —— 武学系数.csv.攻
	SkillLevel  float64 // 角色.使用武功级数
	WeaponStr   float64 // 角色.总共武器强度
	HeartAtk    float64 // 根据武功ID查攻(心) —— 心法武学的攻列
	HeartLevel  float64 // 角色.使用心法级数
	Combat      float64 // 角色.实战
	Rage        bool    // 角色.狂状态（Go 服暂无字段，恒 false）
	InnerElixir float64 // 角色.内丹等级（0 = 未开启）
	Crit        float64 // 角色.暴击 = 心法查暴击/250 × 心法级数
	AttrSpecial float64 // 角色.攻特触发等级（0 = 不触发）
}

// privateAttackPower 算私服「人物攻击力」，不含量子化的随机加成。
//
//	武功攻击 / 50 × 使用武功级数
//	  + 总共武器强度 × 2
//	  + 心法攻击 / 50 × 使用心法级数
//	  + 实战 / 10000000
//	若狂: ×1.2
//	若内丹: ×(1 + 内丹等级/1000)
func privateAttackPower(in privateAtkInput) float64 {
	p := in.SkillAtk/50*in.SkillLevel +
		in.WeaponStr*2 +
		in.HeartAtk/50*in.HeartLevel +
		in.Combat/1e7
	if in.Rage {
		p *= 1.2
	}
	if in.InnerElixir > 0 {
		p *= 1 + in.InnerElixir/1000
	}
	return p
}

// privateAttackWithCrit 是私服暴击的历史实现，普攻链路已不再调用。
//
// 武学系数.csv 暴击列基本武功均为 10，按私服 `10/250×级数` 算出的 Crit
// 只有 0.12，整数判定 `1..100 < int(Crit)` 恒不成立 —— 基本武功永不暴击。
// 2026-12-07 用户确认后从主链路移除；函数保留仅供以后接入心法暴击时参考。
func privateAttackWithCrit(in privateAtkInput, base float64, r *rand.Rand) (float64, bool) {
	critHit := false
	if in.Crit > 0 && r.Intn(100)+1 < int(in.Crit) {
		critHit = true
		base *= 2 // 固定 2 倍，不随机
	}
	return base, critHit
}

// baselineHits 是基准击数：实战相当、攻防相当时 10 击击杀（用户 2026-12-07 定案）。
const baselineHits = 10.0

// suppExpDown 是劣势侧压制倍率的指数（2026-12-07 23:55 用户定案，替换原来的 R²）。
//
// 为什么不能用 R²：官服实测「初始账号打不良少年 = 7 点」反解出 supp(1/1201) ≈ 0.24，
// 而纯 R² 要等于 0.24 需要 R = 0.49（只差 2 倍）。supp 单调递减 ⇒ 所有 R ≤ 0.49
// 都得 ≥ 0.24 ⇒ 低端被压成平线，「被压制 2 倍」和「被压制 1000 倍」完全等价，
// 击数顺序还会被整数取整噪声打乱（实测 流氓 45 击 / 不良少年 43 击，反了）。
//
// 0.2 由 7 点反解：R^0.2 |(1/1201) = 0.2421 ⇒ 30 × 0.2421 × 0.9765 ≈ 7.09 ⇒ 7 点。
// 取 0.2 之后劣势侧变成缓坡，被压制 2 倍只掉 13% 伤害，但全区间可分辨、严格单调。
const suppExpDown = 0.2

// clampFloat 把 v 限制在 [lo, hi]。
func clampFloat(v, lo, hi float64) float64 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

// combatSuppression 算实战压制倍率。
// R>=1（己方实战占优）取 sqrt(R) 温和放大；R<1（劣势）取 R^suppExpDown 缓坡衰减。
// 怪打人时把两个参数对调即可对称使用。
//
// 注意两侧指数不对称：占优侧 0.5、劣势侧 0.2，所以
// supp(a,b)×supp(b,a) = (强/弱)^0.3 > 1 —— 强者吃到的加成大于弱者吃的惩罚，
// 这正是「实战作为等级压制轴」想要的方向。
func combatSuppression(ownCombat, foeCombat float64) float64 {
	if ownCombat < 0 {
		ownCombat = 0
	}
	if foeCombat < 0 {
		foeCombat = 0
	}
	r := (ownCombat + 1) / (foeCombat + 1)
	if r >= 1 {
		return math.Sqrt(r)
	}
	return math.Pow(r, suppExpDown)
}

// attackEfficiency 是玩家打怪的攻防效率，取值 (0,1]：
//
//	eff = 攻击力 P / (P + 怪防)
//
// 语义是「怪防吃掉多少攻击」：怪防 0 ⇒ 1，怪防 = P ⇒ 0.5，怪防 ≫ P ⇒ 趋近 0。
// 2026-12-07 23:50 之前这里除以 expectedAttackPower(玩家实战)（该实战档的典型攻击力），
// 分母随实战增长而 eff 变小，正好把 supp 的增长抵消掉 —— 实测「实战越高越打不动」。
// 现在实战只通过 supp 起作用，攻防只通过 eff 起作用，两条轴不再互相打架。
func attackEfficiency(power, defense float64) float64 {
	if power <= 0 {
		return 0
	}
	if defense < 0 {
		defense = 0
	}
	return power / (power + defense)
}

// privateMobDamage 实战压制伤害（玩家打怪）。
//
//	damage = max(1, round(怪HP/10 × supp × eff))
//
// supp 由实战压制比决定（见 combatSuppression），eff 是攻防效率（见 attackEfficiency）。
// 怪 HP 只作基准尺度，钳位交给扣血层（hp -= dmg; hp<0→0）。
func privateMobDamage(power float64, mobDef, mobHP int32, playerCombat, mobCombat float64) int32 {
	supp := combatSuppression(playerCombat, mobCombat)
	eff := attackEfficiency(power, float64(mobDef))
	dmg := float64(mobHP) / baselineHits * supp * eff
	if dmg < 1 {
		return 1
	}
	if dmg > math.MaxInt32 {
		return math.MaxInt32
	}
	return int32(math.Round(dmg))
}

// privateDefInput 是私服「人物防御力」的全部输入（怪打人分支）。
type privateDefInput struct {
	BlockDef   float64 // 根据武功ID查防(格) —— 格挡武功的防列
	BlockLevel float64 // 角色.格挡武功级数
	ArmorStr   float64 // 角色.总共防具强度
	HeartDef   float64 // 根据武功ID查防(心)
	HeartLevel float64 // 角色.使用心法级数
	Combat     float64 // 角色.实战
	Rage       bool    // 狂状态：防御 ×0.8
}

// privateDefensePower 算私服「人物防御力」。
//
//	格挡武功防 / 50 × 格挡武功级数
//	  + 总共防具强度 × 2
//	  + 心法防 / 50 × 使用心法级数
//	  + 实战 / 10000000
//	若狂: ×0.8
func privateDefensePower(in privateDefInput) float64 {
	d := in.BlockDef/50*in.BlockLevel +
		in.ArmorStr*2 +
		in.HeartDef/50*in.HeartLevel +
		in.Combat/1e7
	if in.Rage {
		d *= 0.8
	}
	return d
}

// privateMobHitDamage 实战压制伤害（怪打玩家），与玩家打怪对称。
//
//	damage = max(1, round(玩家血上限/10 × supp(怪实战/玩家实战) × eff))
//
// 实战差太多时 supp 的倒数会把伤害放大到秒杀；玩家防御只做有限修正。
// maxHP 取玩家气血上限（v.QiMax），不是当前血 —— 否则越残血越耐打。
func privateMobHitDamage(mobAtk int32, defPower float64, maxHP int32, playerCombat, mobCombat float64) int32 {
	supp := combatSuppression(mobCombat, playerCombat)
	base := float64(mobAtk) - defPower // 不 Trunc，理由同玩家打怪分支
	denom := float64(mobAtk) / 2
	if denom < 1 {
		denom = 1
	}
	eff := clampFloat(base/denom, 0, 4)
	dmg := float64(maxHP) / baselineHits * supp * eff
	if dmg < 1 {
		return 1
	}
	if dmg > math.MaxInt32 {
		return math.MaxInt32
	}
	return int32(math.Round(dmg))
}

// ---------- 装配：从存档 / 静态表取公式输入 ----------
// 以下函数都是 Locked 后缀：**调用方必须已持有 c.mu**。
// 原因：applyBattleHit 在 c.mu 内调用，若再调 equippedSlots()/vSnapshot() 会死锁。

// privateEquipSkillLocked 取灯笼 16 槽里第一个装备位置含 keyword 的武功 ID。
// 私服的「心」= 角色[].心（心法槽）、「格」= 角色[].格（格挡武功槽）；
// Go 服用武学表.装备位置（如 "{心;}" / "{拳;格;}"）反查，与 heartSkill() 同口径。
func privateEquipSkillLocked(c *Conn, tables *jydata.Tables, keyword string) uint32 {
	if c == nil || c.evState == nil || tables == nil {
		return 0
	}
	for i := 0; i < equipSlotCount; i++ {
		id := uint32(equippedSkillLocked(c, byte(i)))
		if id == 0 {
			continue
		}
		if sc, ok := tables.Skill(id); ok && sc != nil && strings.Contains(sc.EquipPos, keyword) {
			return id
		}
	}
	return 0
}

// privateUseSkillLocked 取私服「使用武功」的武学 ID。
// 优先用 C→S 0xD7 逐击上报的招式编号（= 武学ID×100+式序），与 0xD7 的 type 无关：
// 私服的「使用武功」就是玩家当前选定的那门，不区分基础/门派/内功。
// 没有上报时回退到已学基础武功里等级最高的一门，仍没有则 0（公式该项为 0）。
func privateUseSkillLocked(c *Conn) uint32 {
	if c == nil {
		return 0
	}
	if c.battleSkillNo > 0 {
		return c.battleSkillNo / 100
	}
	best, bestLv := uint32(0), 0
	for _, id := range classicBaseSkillIDs {
		if lv := int(classicSkillLevelOf(c, int(id))); lv > bestLv {
			bestLv, best = lv, id
		}
	}
	return best
}

// privateAttackInputLocked 装配玩家攻击力输入（调用方持 c.mu）。
func privateAttackInputLocked(c *Conn, tables *jydata.Tables) privateAtkInput {
	var in privateAtkInput
	if c == nil || c.evState == nil {
		return in
	}

	skillID := privateUseSkillLocked(c)
	in.SkillLevel = float64(c.evState.Skills[int(skillID)])
	heartID := privateEquipSkillLocked(c, tables, "心")
	in.HeartLevel = float64(c.evState.Skills[int(heartID)])
	in.Combat = float64(c.evState.Attrs["实战经验"])
	in.WeaponStr = float64(c.evState.Attrs[attrTotalWeaponStrength])

	if tables != nil {
		if sk, ok := tables.Skill(skillID); ok && sk != nil {
			in.SkillAtk = float64(sk.Attack)
		}
		if sk, ok := tables.Skill(heartID); ok && sk != nil {
			in.HeartAtk = float64(sk.Attack)
			// 私服 游戏框架.ecode:33：暴击 = 心法查暴击 / 250 × 心法级数。
			in.Crit = float64(sk.Crit) / 250 * in.HeartLevel
		}
	}
	// Rage / InnerElixir / AttrSpecial：Go 服存档暂无字段，保持零值。
	return in
}

// privateDefInputLocked 装配玩家防御力输入（调用方持 c.mu）。
func privateDefInputLocked(c *Conn, tables *jydata.Tables) privateDefInput {
	var in privateDefInput
	if c == nil || c.evState == nil {
		return in
	}

	blockID := privateEquipSkillLocked(c, tables, "格")
	heartID := privateEquipSkillLocked(c, tables, "心")
	in.BlockLevel = float64(c.evState.Skills[int(blockID)])
	in.HeartLevel = float64(c.evState.Skills[int(heartID)])
	in.ArmorStr = float64(c.evState.Attrs[attrTotalArmorStrength])
	in.Combat = float64(c.evState.Attrs["实战经验"])

	if tables != nil {
		if sk, ok := tables.Skill(blockID); ok && sk != nil {
			in.BlockDef = float64(sk.Defense)
		}
		if sk, ok := tables.Skill(heartID); ok && sk != nil {
			in.HeartDef = float64(sk.Defense)
		}
	}
	return in
}
