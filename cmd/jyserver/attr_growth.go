package main

import "jyserver/internal/jyevents"

// 基本功「每满 10 级 +1 七维」成长（官服属性成长机制，用户确认版见逆向分析-69/71）：
//
//	搏击格斗 8012 → 每 10 级 臂力 +1
//	闪躲纵跃 8013 → 每 10 级 机敏 +1
//	读书识字 8017 → 每 10 级 悟性 +1
//
// 只按「满 10 级」取整：10 级 +1、20 级 +2 …，9 级不涨。
// 武学系数.csv 里三门基本功的最大等级都是 150，故上限 +15。
//
// 【为什么不写回 evState.Attrs】
// evState.Attrs 里存的是建角七维叠加装备增减后的值（equipment.go 的
// applyEquipSevenAttrsLocked 直接对 Attrs 做穿加脱减）。把技能成长写进 Attrs
// 会让「重登/掉级/穿脱装备」都要做补偿，容易重复叠加。这里统一在读取时
// 用 账本值 + floor(等级/10) 计算有效值，任何入口改技能等级都自动生效。
const (
	skillIDFightGrowth = 8012 // 搏击格斗 → 臂力
	skillIDDodgeGrowth = 8013 // 闪躲纵跃 → 机敏
	skillIDReadGrowth  = 8017 // 读书识字 → 悟性
)

var skillGrowthRules = []struct {
	skill int
	attr  string
}{
	{skillIDFightGrowth, "臂力"},
	{skillIDDodgeGrowth, "机敏"},
	{skillIDReadGrowth, "悟性"},
}

// skillGrowthBonus 返回某七维由基本功等级带来的成长加成。
func skillGrowthBonus(st *jyevents.State, attr string) int {
	if st == nil || len(st.Skills) == 0 {
		return 0
	}
	bonus := 0
	for _, r := range skillGrowthRules {
		if r.attr != attr {
			continue
		}
		if lv := st.Skills[r.skill]; lv >= 10 {
			bonus += lv / 10
		}
	}
	return bonus
}

// effectiveAttr 返回属性的有效值 = 账本值（建角 + 装备）+ 基本功成长。
func effectiveAttr(st *jyevents.State, attr string) int {
	if st == nil {
		return 0
	}
	return st.Attrs[attr] + skillGrowthBonus(st, attr)
}

// effectiveAttrLocked 同 effectiveAttr，调用方须已持 c.mu。
func (c *Conn) effectiveAttrLocked(attr string) int {
	if c == nil || c.evState == nil {
		return 0
	}
	return effectiveAttr(c.evState, attr)
}

// effectiveAttr 是加锁版本，供未持锁的调用方使用。
func (c *Conn) effectiveAttr(attr string) int {
	if c == nil {
		return 0
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.effectiveAttrLocked(attr)
}

// skillGrowthAttr 返回基本功对应的 0x7B attr id 与七维名。
func skillGrowthAttr(skill int) (byte, string, bool) {
	switch skill {
	case skillIDFightGrowth:
		return AttrIDStrength, "臂力", true
	case skillIDDodgeGrowth:
		return AttrIDAgility, "机敏", true
	case skillIDReadGrowth:
		return AttrIDWisdom, "悟性", true
	}
	return 0, "", false
}

// maybeSendGrowthRefresh 在基本功等级跨过整十边界时，补一帧 0x7B 刷新七维面板。
// 例：闪躲纵跃 9→10 级时 机敏 +1，发 0x7B 0x23 <新机敏>。
// 未跨边界、或不是带成长的基本功时不发任何帧。调用方不得持有 c.mu。
func (c *Conn) maybeSendGrowthRefresh(skill, oldLevel, newLevel int) {
	oldSteps, newSteps := oldLevel/10, newLevel/10
	if newSteps <= oldSteps {
		return
	}
	id, name, ok := skillGrowthAttr(skill)
	if !ok {
		return
	}
	val := c.effectiveAttr(name)
	entry := AttrEntry{ID: id, Value: int64(clampPanelAttr(val, 255))}
	if err := c.send(cmdAttr7B, buildAttrAck7B(entry)); err != nil {
		c.log.Errorf("[#%d] 基本功 %d 属性成长刷新 0x7B 失败: %v", c.id, skill, err)
		return
	}
	c.log.Infof("[#%d] 基本功 %d 等级 %d→%d：%s +%d → 有效值 %d（0x7B %02X）",
		c.id, skill, oldLevel, newLevel, name, newSteps-oldSteps, val, id)
}

// 最大负重：官服规则「每 1 点臂力 = 5 点负重」（用户 2026-12-17 定案）。
//
// 初始基数取 60：1413 官方模板 臂力 17 → 最大负重 145 恰为 60 + 5×17，
// 用户实测 17 臂力 145 也吻合；其余样本有 ±3~6 的偏差，疑似还受装备/道具/
// 其它系统影响，用户明确「不算初始负重了」，先只按 1 臂力=5 负重落地。
// 写入 0x1E 距包尾 794 的 u16 槽（见 attrsend.go attrSlots）。
const (
	maxLoadBase        = 60
	maxLoadPerStrength = 5
)

// maxLoadForStrength 返回给定臂力对应的最大负重。
func maxLoadForStrength(strength int) int {
	if strength < 0 {
		strength = 0
	}
	v := maxLoadBase + maxLoadPerStrength*strength
	if v > 65535 {
		v = 65535
	}
	return v
}

// effectiveMaxLoad 返回存档状态的有效最大负重（含基本功成长与装备增减）。
func effectiveMaxLoad(st *jyevents.State) int {
	return maxLoadForStrength(effectiveAttr(st, "臂力"))
}
