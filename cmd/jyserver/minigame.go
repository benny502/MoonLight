package main

// C→S 0x6E —— 门派练习小游戏成功上报（7 字节）。
//
// ⚠️ 与 S→C 0x6E 上下行同号、语义不同：
//   - S→C 0x6E（equip.go）：0x61 灯笼勾选的 3 字节确认帧，写客户端灯笼槽表；
//   - C→S 0x6E（本文件）：小游戏成功的 7 字节上报。
// 两者不要混：上行 handler 只认 7 字节，3 字节回声仍走 equip.go。
//
// === 载荷布局（2026-12-15 按客户端 FUN_00abe63c 反汇编修正）===
//
//	<u32 实体/会话号><u8 类型><u8 子项><u8 校验>
//
// wrapper FUN_00abe63c(EAX=对象, DL=类型, CL=子项) 把 DL/CL 作为两个独立字节写入
// 载荷 @4/@5；旧文档按 `<u16 槽标记=3>` 读，把 (1,1)/(1,2) 读成了 257/513。
// 校验字节由 (实体+子项+0x4E-类型) 经客户端 switch 得出，服务端不校验。
//
// === 规则表 ===
//
// 各练习点调用 wrapper 时传的（类型,子项）不同，客户端同时按它查增量：
//
//	类型 3 子项 0 → 月影舞步（3604），+2（2026-12-14 用户实测 4 帧）
//	类型 1 子项 1..5 → 搏击格斗（8012，灵鹫宫练习点），+3/+8/+12/+17/+25
//	    （客户端 FUN 0x7202c0/0x72030d/0x72035a/0x7203a7/0x7203f4 五个分支）
//
// 同一 (类型=1, 子项) 在恒山/暗器练习点对应别的武功（客户端按练习对象 +0x2a 区分，
// 19=恒山身法、25=搏击格斗、30=基本暗器），所以规则带 MapID 限定，服务端按当前
// 地图选武功；不在表内的组合只记日志，不改状态。
//
// 扣精（2026-12-14 用户定案，工程选择）：客户端在本地把精扣掉且上报包里没有消耗量，
// 服务端不补这一手面板就停在错误值。按 cost_minigame_jing 扣一次并用 0x7B 回绝对值。

import (
	"encoding/binary"
	"fmt"

	"jyserver/internal/jyevents"
)

const (
	cmdMiniGameReport6E = 0x6E // C→S：小游戏成功上报（7 字节）
	miniGameReportLen   = 7    // 载荷固定 7 字节

	miniGameSkillMoon  = 3604 // 月影舞步（灵鹫宫轻功练习）
	miniGameSkillFight = 8012 // 搏击格斗（灵鹫宫练习点）
	miniGameGainMoon   = 2    // 月影舞步每次成功的熟练度增量
	miniGameMapLingJiu = 5101 // 灵鹫宫地图 ID（练习点所在）
)

// miniGameRule 描述一种小游戏上报（类型 + 子项）的结算规则。
type miniGameRule struct {
	Kind  byte
	Sub   byte
	MapID uint16 // 0 = 不限地图；非 0 时只在当前地图匹配
	Skill uint32
	Gain  int
}

var miniGameRules = []miniGameRule{
	// 月影舞步：2026-12-14 用户实测 4 帧全为 (3,0)，客户端提示「月影舞步熟练度+2」。
	{Kind: 3, Sub: 0, Skill: miniGameSkillMoon, Gain: miniGameGainMoon},
	// 搏击格斗：2026-12-15 用户实测 3 帧 (1,1)/(1,1)/(1,2)。
	// 增量由客户端按子项查表：1→+3 2→+8 3→+12 4→+17 5→+25。
	{Kind: 1, Sub: 1, MapID: miniGameMapLingJiu, Skill: miniGameSkillFight, Gain: 3},
	{Kind: 1, Sub: 2, MapID: miniGameMapLingJiu, Skill: miniGameSkillFight, Gain: 8},
	{Kind: 1, Sub: 3, MapID: miniGameMapLingJiu, Skill: miniGameSkillFight, Gain: 12},
	{Kind: 1, Sub: 4, MapID: miniGameMapLingJiu, Skill: miniGameSkillFight, Gain: 17},
	{Kind: 1, Sub: 5, MapID: miniGameMapLingJiu, Skill: miniGameSkillFight, Gain: 25},
}

// miniGameRuleFor 按（类型,子项,当前地图）查规则。
func miniGameRuleFor(kind, sub byte, mapID uint16) (miniGameRule, bool) {
	for _, r := range miniGameRules {
		if r.Kind == kind && r.Sub == sub && (r.MapID == 0 || r.MapID == mapID) {
			return r, true
		}
	}
	return miniGameRule{}, false
}

// handleMiniGameReport6E 处理 C→S 0x6E 7 字节上报：按规则表给对应武功加熟练度，
// 按升级阈值判定是否升级，落库后按 cost_minigame_jing 扣精并回 0x7B，
// 再回一帧 S→C 0x70 刷新该武功面板。
//
// 非法包（长度不对 / 类型+子项+地图无匹配规则）只记日志，不改状态、不回包、不扣精。
// 未学会对应武功的玩家也照常记熟练度（Skills 表没有时按 0 级起算，回包会带等级/熟练度）。
func handleMiniGameReport6E(c *Conn, args []byte) {
	raw := fmt.Sprintf("% X", args)
	if len(args) != miniGameReportLen {
		c.log.Debugf("[#%d] 0x6E 小游戏上报长度=%d（期望 %d）：%s —— 只记录不处理",
			c.id, len(args), miniGameReportLen, raw)
		return
	}
	kind, sub := args[4], args[5]

	c.mu.Lock()
	curMap := c.lastMap
	c.mu.Unlock()
	rule, ok := miniGameRuleFor(kind, sub, curMap)
	if !ok {
		c.log.Debugf("[#%d] 0x6E 小游戏上报类型=%d 子项=%d 地图=%d 无匹配规则：%s —— 只记录不处理",
			c.id, kind, sub, curMap, raw)
		return
	}

	entity := binary.LittleEndian.Uint32(args[0:4])
	skill := rule.Skill
	coef := skillCoefOf(skill)
	limit := skillMaxLevelOf(skill)

	expKey := skillExpKey(int(skill))
	c.mu.Lock()
	if c.evState == nil {
		c.evState = jyevents.NewState()
	}
	cur := c.evState.Skills[int(skill)]
	exp := c.evState.Attrs[expKey]
	level, left := applyLearnExpFor(cur, exp, rule.Gain, limit, coef, skill)
	c.evState.Skills[int(skill)] = level
	c.evState.Attrs[expKey] = left
	c.mu.Unlock()

	// 武学等级与熟练度按各自域落盘，和消点路径一致（handlers.go handleLearn5E）。
	c.saveSkill(int(skill), level)
	c.saveAttr(expKey, left)

	name := skillNameOf(skill)
	c.log.Infof("[#%d] %s小游戏成功（类型=%d 子项=%d 实体=%d）：熟练度 +%d → %d 级/熟练度 %d",
		c.id, name, kind, sub, entity, rule.Gain, level, left)

	// 扣精：客户端在本地扣一次且**不上报消耗量**，不补这一手的话面板会停在
	// 「见底」的错误值。扣多少由服务端定（用户 2026-12-14 定案暂定 10）；
	// spendVitals 自带 0x7B 绝对值下发，正好满足「必须刷新精」的要求。
	// 顺序放在 0x70 之前：客户端先拿到正确的精，再刷新武学面板。
	if cost := cfg.CostMiniGameJing; cost > 0 {
		if v, changed := c.spendVitals(vitalsDelta{Jing: cost}); changed {
			c.log.Infof("[#%d] %s小游戏扣精 -%d → 精 %d/%d", c.id, name, cost, v.Jing, v.JingMax)
		} else {
			c.log.Debugf("[#%d] %s小游戏扣精 -%d：精已是 %d，未变化故不发 0x7B",
				c.id, name, cost, v.Jing)
		}
	}

	// S→C 0x70 单条武学刷新：u32 熟练度用本级剩余值，与登录/消点下发一致。
	// 前 4 字节必须带服务端当前的学点与精：客户端 FUN_0067a600 会把 @0 写进 +0x52
	// （学点）、@2 写进 +0x4a（当前精），填 0 会把刚扣完发的精又清零。
	study, jing := c.skill70PanelState()
	p := buildSkill70(uint16(skill), study, jing, uint16(level), uint32(left))
	if err := c.send(0x70, p); err != nil {
		c.log.Errorf("[#%d] 0x6E 小游戏回 0x70 刷新失败: %v", c.id, err)
	} else {
		c.log.Debugf("[#%d] 0x70 %s刷新：% X", c.id, name, p)
	}

	// 搏击格斗（8012）跨整十时 臂力 +1，补 0x7B 刷新七维面板。
	c.maybeSendGrowthRefresh(int(skill), cur, level)
}
