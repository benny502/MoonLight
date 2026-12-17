package main

// 自动练功（客户端「自動練功」面板）。
//
// 照私服 `窗口1程序集.ecode` 的 `自动练功` 子程序移植；协议由 2026-12-16 用户真机
// 日志（Go 服）与私服源码交叉定案：
//
//	C→S 0x30（27B，target=0）       自动练功面板控制包（**不是真进战斗**）：
//	                                args[20:22]=F5 32 是练功标记；私服 `进入战斗程序集.ecode`
//	                                的 `分割发来封包[25] != "F5"` 判据会跳过整条进战斗链路，
//	                                不回 0xD1/0x82 02/0xDD。args[18]=00 开始 / 01 停止。
//	                                本服若照普通 0x30 处理会误开战斗界面并黑屏。
//	C→S 0xD7（22B，type=0xA8）      面板/招式上报；私服要求 0xD7 元素数 > 30（即载荷
//	                                > 26B）才处理，22B 这帧直接忽略（本服同样只记 debug）
//	C→S 0xE5（2B，F5 00）           自动练功心跳。
//	                                **靠长度与普通离场区分**：普通离场 0xE5 是 6B 载荷
//	                                （官服抓包 `0C 0A 00 00 00 29`），私服分发条件是整帧长 06。
//
// 每次成功结算（间隔达标且内力够）S→C：
//
//	0x32 79 00                     自动练功确认（客户端 0x32 首字节 0x79 走练功 UI 状态机）
//	0x7B <0x3C 金钱>               改变自身属性(金钱)
//	0x7B <0x1B 当前内>             改变自身属性(当前内)
//	0x7B <0x28 学点><0x2B 实战><0x37 杀气>
//	0x82 <eid> 02 00               自己 + 同图广播（状态=战斗中）
//
// 规则（与私服逐条对齐）：
//   - 防加速：距上次 0x30 或上次成功练功不足 7 秒 → 0x1A「禁止快速刷自动练功！」并返回；
//   - 自修洞 3511 的掉级惩罚属私服自定地图机制，本服无该地图数据，不实现；
//   - 补内力：私服在每次心跳开头判「当前内 ≤ 0 → 钱 > 最大内×10 则扣钱补满」。但本服客户端
//     收到当前内=0 后本地显示「無內力，練功停止」并**不再发 0xE5**，服务端等不到下次心跳；
//     因此改为**扣内前预判**：本次扣完会到 0 且钱够就先补满，让客户端始终看到正值。钱不够
//     则沿用私服判据回 0x1A「金钱不足，无法补充内力」，并清掉头顶战斗状态。
//   - 旧判据（仅作对照）：当前内 ≤ 0 时：金钱 − 最大内×10 > 0 则扣钱补满内力，否则 0x1A「金钱不足，无法补充内力」；
//   - 收益按 自动练功.ini 现值（配置 [autopractice]），并夹上限：
//     学点 65200（addStudyPoints）/ 实战 4000000000 / 杀气 1000000 / 金钱 1000000000；
//   - 每次成功再扣当前内 8（夹到 0）。VIP 倍率与学点令/实战令本服无对应状态，倍率固定 1。
//
// 普通离场仍走 handleBattleLeaveE5：客户端点停止/离开时发 6B 载荷的 0xE5。

import (
	"time"

	"jyserver/internal/jyevents"
)

const (
	cmdAutoPracticeAck32 byte = 0x32 // S→C 0x32 自动练功确认（payload 79 00）

	// 私服 @Constant.ecode 的上限。
	autoCombatCap = 4000000000 // #实战上限
	autoKillCap   = 1000000    // 杀气上限
	autoMoneyCap  = 1000000000 // #金钱上限

	// 补满内力所需金钱 = 最大内 × 本值（私服 `金钱 - 最大内*10 > 0` 才补）。
	autoNeiRefillMoneyMul = 10

	// 0x32 确认载荷：真值 `79 00`（私服 `发送数据("F4 44 06 32 79 00")`）。
	autoPracticeAckPayload = "\x79\x00"
)

// isAutoPracticeE5 判断 C→S 0xE5 是否为自动练功心跳。
//
// 客户端自动练功帧 `F4 44 06 E5 F5 00` 整帧 6 字节 → 载荷 2 字节；
// 普通离场 0xE5 载荷 6 字节（官服真帧 `0C 0A 00 00 00 29`）。
// 私服就是按整帧长度 06 分流到 `自动练功`，这里用载荷长度 2 等价表达。
func isAutoPracticeE5(args []byte) bool {
	return len(args) == 2
}

// isAutoPracticeControl30 判断 C→S 0x30 是否为自动练功面板控制帧。
//
// 真机 27B 帧尾部固定 `... 00 00 F5 32 xx 00 00 00 xx`：
//
//	args[18] = 00（開始練功）/ 01（停止并关闭面板）
//	args[20] = F5, args[21] = 32
//
// 私服 `进入战斗程序集.ecode` 的判据是 `分割发来封包[25] != "F5"`（split 从 1 起算，
// 对应 payload[20]），命中 F5 就整段跳过进战斗三连。本服必须照做，否则关闭面板时
// 会回 0xD1/0x82 02/0xDD 误开战斗界面，客户端黑屏。
func isAutoPracticeControl30(args []byte) bool {
	return len(args) >= 22 && args[20] == 0xF5 && args[21] == 0x32
}

// isAutoPracticeStop30 面板「停止」控制帧：args[18]=01。
func isAutoPracticeStop30(args []byte) bool {
	return isAutoPracticeControl30(args) && len(args) > 18 && args[18] == 0x01
}

// clearAutoPracticeBattleState 清掉自动练功期间下发的状态 02 留下的头顶战斗标志。
//
// 私服每次练功成功都发 `0x82 <eid> 02 00`，但停止/内力耗尽时客户端自己不发包清状态；
// 本服在收到停止控制帧或判定钱不够补内时补发 `0x82 <eid> 00 00`（自己 + 同图）。
func clearAutoPracticeBattleState(c *Conn, reason string) {
	c.mu.Lock()
	account := c.account
	c.mu.Unlock()
	status := buildStatus82(account, battleStatusNormal)
	if err := c.send(cmdAck82, status); err != nil {
		c.log.Errorf("[#%d] 自动练功清战斗状态 0x82 失败: %v", c.id, err)
	}
	c.broadcastSameMap(cmdAck82, status)
	c.log.Infof("[#%d] 自动练功结束（%s）：已清 0x82 战斗状态", c.id, reason)
}

// handleAutoPractice 处理 C→S 0xE5 自动练功心跳：按私服规则发一次练功收益。
func handleAutoPractice(c *Conn, args []byte) {
	now := time.Now()

	c.mu.Lock()
	if c.evState == nil {
		c.evState = jyevents.NewState()
	}
	attrs := c.evState.Attrs

	// ① 防加速：距上次进战斗(0x30)或上次成功练功不足 N 秒。
	if gap := time.Duration(cfg.AutoPracticeMinGap) * time.Second; gap > 0 &&
		!c.autoPracticeAt.IsZero() && now.Sub(c.autoPracticeAt) < gap {
		waited := now.Sub(c.autoPracticeAt)
		c.mu.Unlock()
		c.log.Debugf("[#%d] 自动练功被防加速拦截：距上次 %.1f 秒 < %d 秒（payload=% X）",
			c.id, waited.Seconds(), cfg.AutoPracticeMinGap, args)
		c.sendSysText("禁止快速刷自动练功！")
		return
	}

	// ② 金钱账初始化（优先采纳存档值，与登录一致）。
	if !c.moneyInit {
		c.adoptSavedMoneyLocked()
		if !c.moneyInit {
			c.moneyNow = int(setup.money)
			c.moneyInit = true
		}
	}

	// ③ 扣内前预判补内力。
	//
	// 私服原文是「当前内 ≤ 0 才在下次心跳补」，但本服客户端收到 0 就本地停、不再发心跳，
	// 于是补内分支永远走不到。这里提前一轮：本次扣完会到 0（Nei ≤ 本次消耗）就先补满。
	// 判据仍是私服的 `金钱 - 最大内*10 > 0`；钱不够时若内力已经是 0，按私服回 0x1A 不结算。
	v := c.vitalsLocked()
	refilled := false
	stopAfterThis := false
	if v.Nei <= cfg.AutoPracticeNeiCost {
		cost := v.NeiMax * autoNeiRefillMoneyMul
		if c.moneyNow-cost > 0 {
			c.moneyNow -= cost
			v.Nei = v.NeiMax
			c.storeVitalsLocked(v)
			refilled = true
		} else if v.Nei <= 0 {
			needMoney := c.moneyNow
			c.mu.Unlock()
			c.log.Infof("[#%d] 自动练功失败：当前内 %d，金钱 %d 不足以补内（需 > %d）",
				c.id, v.Nei, needMoney, cost)
			c.sendSysText("金钱不足，无法补充内力")
			clearAutoPracticeBattleState(c, "金钱不足")
			return
		} else {
			// 本轮还能结算，但扣完就归零；客户端随后会本地停止，提前把状态清掉。
			stopAfterThis = true
		}
	}

	// ④ 收益（夹上限）。
	studyGain := cfg.AutoPracticeStudy
	combatGain := cfg.AutoPracticeCombat
	killGain := cfg.AutoPracticeKill
	moneyGain := cfg.AutoPracticeMoney

	studyActual := addStudyPoints(attrs, studyGain)

	if attrs["实战经验"]+combatGain > autoCombatCap {
		attrs["实战经验"] = autoCombatCap
	} else {
		attrs["实战经验"] += combatGain
	}
	if attrs["杀气"]+killGain > autoKillCap {
		attrs["杀气"] = autoKillCap
	} else {
		attrs["杀气"] += killGain
	}
	if c.moneyNow+moneyGain > autoMoneyCap {
		c.moneyNow = autoMoneyCap
	} else {
		c.moneyNow += moneyGain
	}
	attrs["金钱"] = c.moneyNow

	// ⑤ 扣当前内（夹到 0）。
	v = c.vitalsLocked()
	if v.Nei-cfg.AutoPracticeNeiCost < 0 {
		v.Nei = 0
	} else {
		v.Nei -= cfg.AutoPracticeNeiCost
	}
	c.storeVitalsLocked(v)
	c.autoPracticeAt = now

	cur := map[string]int{
		"实战经验":          attrs["实战经验"],
		attrStudyPoints: attrs[attrStudyPoints],
		"杀气":            attrs["杀气"],
		"金钱":            c.moneyNow,
	}
	snap := v
	account := c.account
	c.mu.Unlock()

	// 落库：属性域 + 状态域分开写（都只写自己的键）。
	c.saveAttrs(cur)
	c.saveVitals(snap)

	// ⑥ 回包（顺序照私服：0x32 → 金钱/当前内 → 学点/实战/杀气 → 0x82）。
	if err := c.send(cmdAutoPracticeAck32, []byte(autoPracticeAckPayload)); err != nil {
		c.log.Errorf("[#%d] 自动练功回 0x32 失败: %v", c.id, err)
	}
	if err := c.send(cmdAttr7B, buildAttrAck7B(AttrEntry{ID: AttrIDMoney, Value: int64(cur["金钱"])})); err != nil {
		c.log.Errorf("[#%d] 自动练功回 0x7B 金钱失败: %v", c.id, err)
	}
	if err := c.send(cmdAttr7B, buildAttrAck7B(AttrEntry{ID: AttrIDNei, Value: int64(snap.Nei)})); err != nil {
		c.log.Errorf("[#%d] 自动练功回 0x7B 内力失败: %v", c.id, err)
	}
	if err := c.send(cmdAttr7B, buildAttrAck7B(
		AttrEntry{ID: AttrIDStudy, Value: int64(cur[attrStudyPoints])},
		AttrEntry{ID: AttrIDCombat, Value: int64(cur["实战经验"])},
		AttrEntry{ID: AttrIDKill, Value: int64(cur["杀气"])},
	)); err != nil {
		c.log.Errorf("[#%d] 自动练功回 0x7B 学点/实战/杀气失败: %v", c.id, err)
	}
	statusFlag := battleStatusFighting
	if stopAfterThis {
		statusFlag = battleStatusNormal // 钱不够补内：本轮结算后客户端就会停，别留战斗标志
	}
	status := buildStatus82(account, statusFlag)
	if err := c.send(cmdAck82, status); err != nil {
		c.log.Errorf("[#%d] 自动练功回 0x82 失败: %v", c.id, err)
	}
	c.broadcastSameMap(cmdAck82, status)

	if refilled {
		c.log.Infof("[#%d] 自动练功：当前内不足，扣钱 %d 补满至 %d 后再扣 %d",
			c.id, snap.NeiMax*autoNeiRefillMoneyMul, snap.NeiMax, cfg.AutoPracticeNeiCost)
	}
	c.log.Infof("[#%d] 自动练功：学点+%d 实战+%d 杀气+%d 金钱+%d 内力-%d（当前 学点%d 实战%d 杀气%d 金钱%d 内力%d）",
		c.id, studyActual, combatGain, killGain, moneyGain, cfg.AutoPracticeNeiCost,
		cur[attrStudyPoints], cur["实战经验"], cur["杀气"], cur["金钱"], snap.Nei)
}
