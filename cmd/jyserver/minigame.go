package main

// C→S 0x6E —— 门派练习「月影舞步」小游戏成功上报（用户一手实测，2026-12-14）。
//
// ⚠️ 与 S→C 0x6E 上下行同号、语义不同：
//   - S→C 0x6E（equip.go）：0x61 灯笼勾选的 3 字节确认帧，写客户端灯笼槽表；
//   - C→S 0x6E（本文件）：小游戏成功的 7 字节上报，服务端给 3604 熟练度 +2。
// 两者不要混：上行 handler 只认 7 字节，3 字节回声仍走 equip.go。
//
// === 证据链 ===
//
// 1. 用户抓包（本服日志 2026-12-14，地图 5101 灵鹫宫，坐标在练习点附近）共 4 帧：
//
//	C->S 0x6E 6A 00 00 00 03 00 7D
//	C->S 0x6E 1E 00 00 00 03 00 4E
//	C->S 0x6E 25 00 00 00 03 00 0A
//	C->S 0x6E 33 00 00 00 03 00 A6
//
//   载荷布局 <u32 A><u16 B=3><u8 C>：A 每轮变化（客户端本地对象/场景实体 id，
//   与地图坐标无对应），B 恒为 3，C 是校验字节。服务端不依赖 A/C，只校验长度与 B。
//
// 2. 客户端静态（_re/out/wrappers.txt FUN_00abe63c，jy_cmdrefs.csv 6E→FUN_00abe63c）：
//   该函数是 C→S 0x6E 的发包 wrapper，模板常量 DAT_00abe820 = `6E 00 00 00`，
//   组 5 个字段发出；B=3 由调用点传入、C 由 (A+B+0x4E-C)%N+1 的 switch 得出。
//   坐实 0x6E 确有上行发包路径，不是只有 equip.go 的下行确认。
//
// 3. 用户一手实测：客户端在小游戏成功时提示「月影舞步熟练度+2」，
//   确认本包=一次成功上报，+2 落在**武功 3604（月影舞步）的熟练度**。
//
// 4. 私服源码（最新版20231016）与 JYPanda 均没有 0x6E 上行处理：
//   私服上行只有 0x61（装备武功）、0x6E 仅作下行确认；JYPanda 服务端加壳
//   （Themida，VMware anti-VM 本机跑不起来），明文只给出 3604=月影舞步代号。
//   故本 handler 的「+2 落库 + 0x70 回包」是用户定案行为，非私服照抄。
//
// 月影舞步在 武学系数.csv 为 3604（灵鹫宫，{轻;闪;}，上限 200）。
//
// 5. 扣精（2026-12-14 用户定案，**工程选择**，非官服机制）：
//   客户端在本地把精扣掉且上报包里没有消耗量，服务端不补这一手面板就停在
//   错误值。故由服务端按 `cost_minigame_jing` 扣一次并用 0x7B 回绝对值；
//   「每次扣多少」官服真值未取证，暂定 10。

import (
	"encoding/binary"
	"fmt"

	"jyserver/internal/jyevents"
)

const (
	cmdMiniGameReport6E = 0x6E // C→S：月影舞步小游戏成功上报（7 字节）

	miniGameSkillID    = 3604 // 月影舞步
	miniGameExpGain    = 2    // 每次成功的熟练度增量（用户实测 +2）
	miniGameReportLen  = 7    // 载荷固定 7 字节
	miniGameSlotMarker = 3    // args[4:6] 恒为 u16=3
)

// handleMiniGameReport6E 处理 C→S 0x6E 7 字节上报：给月影舞步(3604)熟练度 +2，
// 按升级阈值判定是否升级，落库后按 cost_minigame_jing 扣精并回 0x7B，
// 再回一帧 S→C 0x70 刷新该武功面板。
//
// 非法包（长度不对 / 槽标记不是 3）只记日志，不改状态、不回包、不扣精。
// 未在本次学会 3604 的玩家也照常记熟练度（门派练习本就围绕这门武功；
// Skills 表没有 3604 时按 0 级起算，回包会把 3604 带等级/熟练度下发）。
func handleMiniGameReport6E(c *Conn, args []byte) {
	raw := fmt.Sprintf("% X", args)
	if len(args) != miniGameReportLen {
		c.log.Debugf("[#%d] 0x6E 小游戏上报长度=%d（期望 %d）：%s —— 只记录不处理",
			c.id, len(args), miniGameReportLen, raw)
		return
	}
	if marker := binary.LittleEndian.Uint16(args[4:6]); marker != miniGameSlotMarker {
		c.log.Debugf("[#%d] 0x6E 小游戏上报槽标记=%d（期望 %d）：%s —— 只记录不处理",
			c.id, marker, miniGameSlotMarker, raw)
		return
	}

	entity := binary.LittleEndian.Uint32(args[0:4])
	coef := skillCoefOf(miniGameSkillID)
	limit := skillMaxLevelOf(miniGameSkillID)

	expKey := skillExpKey(miniGameSkillID)
	c.mu.Lock()
	if c.evState == nil {
		c.evState = jyevents.NewState()
	}
	cur := c.evState.Skills[miniGameSkillID]
	exp := c.evState.Attrs[expKey]
	level, left := applyLearnExpFor(cur, exp, miniGameExpGain, limit, coef, miniGameSkillID)
	c.evState.Skills[miniGameSkillID] = level
	c.evState.Attrs[expKey] = left
	c.mu.Unlock()

	// 武学等级与熟练度按各自域落盘，和消点路径一致（handlers.go handleLearn5E）。
	c.saveSkill(miniGameSkillID, level)
	c.saveAttr(expKey, left)

	c.log.Infof("[#%d] 月影舞步小游戏成功：实体=%d 熟练度 +%d → %d 级/熟练度 %d",
		c.id, entity, miniGameExpGain, level, left)

	// 扣精：客户端在本地扣一次且**不上报消耗量**，不补这一手的话面板会停在
	// 「见底」的错误值。扣多少由服务端定（用户 2026-12-14 定案暂定 10）；
	// spendVitals 自带 0x7B 绝对值下发，正好满足「必须刷新精」的要求。
	// 顺序放在 0x70 之前：客户端先拿到正确的精，再刷新武学面板。
	if cost := cfg.CostMiniGameJing; cost > 0 {
		if v, changed := c.spendVitals(vitalsDelta{Jing: cost}); changed {
			c.log.Infof("[#%d] 月影舞步小游戏扣精 -%d → 精 %d/%d", c.id, cost, v.Jing, v.JingMax)
		} else {
			c.log.Debugf("[#%d] 月影舞步小游戏扣精 -%d：精已是 %d，未变化故不发 0x7B",
				c.id, cost, v.Jing)
		}
	}

	// S→C 0x70 单条武学刷新：u32 熟练度用本级剩余值，与登录/消点下发一致。
	// 前 4 字节必须带服务端当前的学点与精：客户端 FUN_0067a600 会把 @0 写进 +0x52
	// （学点）、@2 写进 +0x4a（当前精），填 0 会把刚扣完发的精又清零。
	study, jing := c.skill70PanelState()
	p := buildSkill70(miniGameSkillID, study, jing, uint16(level), uint32(left))
	if err := c.send(0x70, p); err != nil {
		c.log.Errorf("[#%d] 0x6E 小游戏回 0x70 刷新失败: %v", c.id, err)
	} else {
		c.log.Debugf("[#%d] 0x70 月影舞步刷新：% X", c.id, p)
	}
}
