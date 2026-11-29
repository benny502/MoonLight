package main

// 战斗相关：握手 ack、击杀上报解析、结算。
//
// 依据 C1 抓包真值（逆向分析-42 / 43）+ 主动切磋三份样本（逆向分析-55）：
//
//	· 伤害与死亡判定**在客户端**，服务端只 ack，不模拟战斗；
//	· C→S 0xD7（28B 单位状态）与 0xD8（10/14B 攻击上报）都要回同一条 9B ack：
//	  01 + u32(玩家 jyid) + u32(当前气血)。⚠️ 旧注释把第三个 u32 写成「递减战斗倒计时」，
//	  文档 55 §3.4 已证伪：0xDC 开战值、0xD8 ack、离场 0x7B 0x18 三点同值且随掉血递减。
//	· C→S 0xDF 才是「击杀上报」：<u32 攻击者><u8 标志><N×u32 敌人 eid><u32 计数><u8 尾>，
//	  N = (len-10)/4，实测 14/22/26/30/46 字节分别是 1/3/4/5/9 个目标；
//	· 0xDF 之后服务端的响应顺序固定为：掉落四连（0xE4/0x77/0xE8/0x1A）→
//	  0xD8 多目标 ack（01 + N×(eid,4B 0)）→ 24 字节 0x7B 结算四属性。
//
// ⚠️ 文档 55 §6.1/§6.3 两条实现警示（尚未落地，接入主动进战斗时一并处理）：
//	  ① 多怪会分批结算，第一批可能由 0xD7 触发、没有 0xDF，别写死单一触发点；
//	  ② 0xDF 载荷里的 eid 是另一套实体编号，不能喂给 mobForEID() 用 eid%100000 反查怪种，
//	     怪种必须来自本场 S→C 0xD5 名册。

import (
	"encoding/binary"

	"jyserver/internal/jyevents"
)

// C→S 战斗命令字。
const (
	cmdUnitStateD7  = 0xD7 // 单位状态同步 → 回 0xD8 ack
	cmdCombatAckD8  = 0xD8 // 攻击/结算上报 → 回 0xD8 ack；也是 S→C ack 的命令字
	cmdBattleInitDA = 0xDA // 进战斗：6 字节头 + N×10 字节（u32 eid + 6 字节附加）
	cmdKillReportDF = 0xDF // 击杀上报（详见本文件头注释）
)

// combatCounterStart 是 0xD8 ack 的起始值。
//
// ⚠️ 旧结论（文档 42 §1.1）称 0xE280=57984 是「回合倒计时初值」，已被文档 55 §3.4 证伪：
// 那其实只是当时角色的当前气血。22:23 那场实测为 58000 起、每次攻击 −1 到 57994，
// 且 0xDC 开战值、0xD8 ack、离场 0x7B 18 01 三点同值。
// 本实现暂保留递减计数器以兼容旧的挂机路径；接入主动进战斗后应改为读存档 attr 0x18，
// 每次 −1 并回写，详见文档 55 §8 第 8 步。
const combatCounterStart = 0xE280

// 结算基准（文档 43 §十二）：基础实战 60，其余三项由实战派生。
const (
	baseCombatPerKill = 60 // 单杀基础实战（代码内固定，与怪物无关）
	killValPerKill    = 10 // 杀气 = 10 × 击杀数（本怪种实测值）
)

// handleUnitStateD7 处理 C→S 0xD7：单位状态同步，只需回 ack。
func handleUnitStateD7(c *Conn, args []byte) {
	if len(args) < 4 {
		c.log.Printf("[#%d] 0xD7 长度异常 %d，忽略", c.id, len(args))
		return
	}
	c.sendCombatAck()
}

// handleAtkReportD8 处理 C→S 0xD8：攻击结算上报，同样只回 ack。
//
// 实测 10 字节（<u32 eid><u8 ?><u32 ?><u8>）与 14 字节两种，都不需要解析内容：
// 服务端不参与伤害计算，ack 里只回玩家自己的 jyid 与当前气血（见 combatCounterStart 注释）。
func handleAtkReportD8(c *Conn, args []byte) {
	c.sendCombatAck()
	// 攻击扣精气神（默认全 0 = 不扣；规则未实测，见 config.ini [vitals]）
	c.spendVitals(vitalsDelta{
		Jing: cfg.CostAttackJing, Qi: cfg.CostAttackQi, Shen: cfg.CostAttackShen,
	})
}

// sendCombatAck 发一条 0xD8 战斗 ack：01 + u32(jyid) + u32(当前气血)。
// 目前用本地递减计数器近似，接入主动进战斗后应改读 attr 0x18（文档 55 §8 第 8 步）。
func (c *Conn) sendCombatAck() {
	c.mu.Lock()
	if c.battleSeq == 0 {
		c.battleSeq = combatCounterStart
	}
	c.battleSeq--
	seq := c.battleSeq
	id := c.account
	c.mu.Unlock()

	if err := c.send(cmdCombatAckD8, buildCombatAck(id, seq)); err != nil {
		c.log.Printf("[#%d] 发 0xD8 ack 失败: %v", c.id, err)
	}
}

// buildCombatAck 构造 9 字节战斗 ack：01 + u32(jyid) + u32(当前气血)。
//
// 真值（13:30:43.385）：`01 b3 11 05 00 ef dd 00 00` → jyid=332211, 气血=0xddef(56815)。
// 文档 55 §3.4：22:23 那场 `01 b3 11 05 00 8f e2 00 00` → 气血 57999（开战 58000 的 −1）。
func buildCombatAck(jyid, seq uint32) []byte {
	p := make([]byte, 9)
	p[0] = 0x01
	binary.LittleEndian.PutUint32(p[1:5], jyid)
	binary.LittleEndian.PutUint32(p[5:9], seq)
	return p
}

// buildMultiTargetAck 构造多目标 ack：01 + N×(u32 eid + 4 字节 0)。
//
// 真值（13:30:43.986，41 字节 = 1 + 5×8）：每个被击杀的敌人一组，
// 第二组四个字节是 0（不是 eid 的低半部）。
func buildMultiTargetAck(eids []uint32) []byte {
	p := make([]byte, 1, 1+8*len(eids))
	p[0] = 0x01
	for _, e := range eids {
		var b [8]byte
		binary.LittleEndian.PutUint32(b[0:4], e)
		p = append(p, b[:]...)
	}
	return p
}

// parseKillEIDs 解析 C→S 0xDF 的目标 eid 列表。
//
// 结构：<u32 攻击者><u8 标志><N×u32 敌人 eid><u32 计数><u8 尾>，故 N=(len-10)/4。
// 实测：14→1、22→3、26→4、30→5、46→9，全部吻合。
//
// ⚠️ 文档 55 §6.3：这些 eid **不是** S→C 0xD5 名册里的怪 eid，
// 22B 那场三个 eid 的 eid%100000 在 MOB数据.csv 里全无对应项。
// 所以本函数结果只代表「击杀数」，不要直接传给 mobForEID() 反查怪种/掉落。
func parseKillEIDs(args []byte) []uint32 {
	if len(args) < 10 {
		return nil
	}
	n := (len(args) - 10) / 4
	if n < 1 {
		n = 1
	}
	out := make([]uint32, 0, n)
	for i := 0; i < n; i++ {
		off := 5 + i*4
		if off+4 > len(args) {
			break
		}
		out = append(out, binary.LittleEndian.Uint32(args[off:]))
	}
	return out
}

// handleBattleInitDA 处理 C→S 0xDA：进战斗时的敌人名册。
//
// 载荷：6 字节头 + N×10 字节，每条是 <u32 敌人 eid><6 字节附加>。
// 附加 6 字节实测像坐标/种类（例如 `02 0c 09 05 00 00`），**不含 mob_id**，
// 所以这里只记 eid；eid→mob_id 由 mobForEID 解析。
func handleBattleInitDA(c *Conn, args []byte) {
	if len(args) < 16 {
		return
	}
	n := (len(args) - 6) / 10
	if n <= 0 {
		return
	}
	eids := make([]uint32, 0, n)
	for i := 0; i < n; i++ {
		off := 6 + i*10
		if off+4 > len(args) {
			break
		}
		eids = append(eids, binary.LittleEndian.Uint32(args[off:]))
	}
	c.mu.Lock()
	c.battleEids = eids
	c.battleSeq = combatCounterStart
	c.mu.Unlock()
	c.log.Printf("[#%d] 进战斗：%d 个敌人 eid=%v", c.id, len(eids), formatEIDs(eids))
}

// handleKillReportDF 处理 C→S 0xDF：击杀上报，是结算与掉落的唯一触发点。
//
// 响应顺序严格照抓包（13:30:43.947 那条 30 字节）：
//
//	E4 掉落 ×N → D8 多目标 ack → 7B 24 字节结算
func handleKillReportDF(c *Conn, args []byte) {
	eids := parseKillEIDs(args)
	if len(eids) == 0 {
		c.log.Printf("[#%d] 0xDF 长度异常 %d，忽略", c.id, len(args))
		return
	}
	c.log.Printf("[#%d] 击杀上报：%d 个目标 eid=%v", c.id, len(eids), formatEIDs(eids))

	// ① 掉落（先发，与抓包一致）
	c.dropForKills(eids)

	// ② 多目标 ack：01 + N×(eid + 4 字节 0)
	if err := c.send(cmdCombatAckD8, buildMultiTargetAck(eids)); err != nil {
		c.log.Printf("[#%d] 0xDF 回 0xD8 失败: %v", c.id, err)
	}

	// ③ 结算
	c.settleKills(len(eids))
}

// settleKills 按击杀数结算四属性并下发 24 字节 0x7B。
//
// 公式（文档 43 §二 / §十二，20 次结算零例外）：
//
//	实战 = 60 × 打点倍数 × 击杀数      （受收益门槛控制，可能为 0）
//	学点 = 实战 / 2
//	金钱 = 实战 / 6
//	杀气 = 10 × 击杀数                （不受门槛影响）
func (c *Conn) settleKills(kills int) {
	if kills <= 0 {
		return
	}
	c.mu.Lock()
	if c.evState == nil {
		c.evState = jyevents.NewState()
	}
	playerCombat := c.evState.Attrs["实战经验"]
	c.mu.Unlock()

	mult := cfg.HitMultiplier
	if mult <= 0 {
		mult = 10
	}
	combat, study, money, killVal := killReward(kills, mult, c.rewardGateOpen(playerCombat))

	c.mu.Lock()
	if !c.moneyInit {
		c.moneyNow = int(setup.money)
		c.moneyInit = true
	}
	c.moneyNow += money
	c.evState.Attrs["实战经验"] += combat
	c.evState.Attrs["学点"] += study
	c.evState.Attrs["杀气"] += killVal
	c.evState.Attrs["金钱"] = c.moneyNow
	cur := map[string]int{
		"实战经验": c.evState.Attrs["实战经验"],
		"学点":   c.evState.Attrs["学点"],
		"杀气":   c.evState.Attrs["杀气"],
		"金钱":   c.moneyNow,
	}
	c.mu.Unlock()

	if err := c.sendAttrRefresh(cur); err != nil {
		c.log.Printf("[#%d] 结算下发 0x7B 失败: %v", c.id, err)
	}

	// 战斗消耗「精」：每杀一只 -JingPerKill。
	// 客户端打斗时也会本地扣，但两边不通信；这里统一以服务端账为准，
	// 每次用 0x7B 把绝对值推回去（文档 48 §3）。
	if cfg.JingPerKill > 0 {
		if v, ch := c.addVitals(vitalsDelta{Jing: -cfg.JingPerKill * kills}); ch {
			if err := c.sendVitals(v); err != nil {
				c.log.Printf("[#%d] 战斗耗精下发 0x7B 失败: %v", c.id, err)
			}
			c.log.Printf("[#%d] 战斗耗精 -%d → 精 %d/%d（饱食 %d/%d）",
				c.id, cfg.JingPerKill*kills, v.Jing, v.JingMax, v.Food, v.FoodMax)
		}
	}
	c.log.Printf("[#%d] 结算 %d 只：实战+%d 学点+%d 金钱+%d 杀气+%d（当前 实战%d 学点%d 杀气%d 金钱%d）",
		c.id, kills, combat, study, money, killVal,
		cur["实战经验"], cur["学点"], cur["杀气"], cur["金钱"])
}

// killReward 计算一批击杀的四项增量。
//
//	实战 = 60 × 打点倍数 × 击杀数（门槛不通过时为 0）
//	学点 = 实战 / 2
//	金钱 = 实战 / 6
//	杀气 = 10 × 击杀数（不受门槛影响）
//
// 之所以先算实战再派生其余三项：四项各自乘倍数会因取整产生 1~2 点偏差，
// 实测数据四项都能被倍数整除（文档 43 §十二）。
func killReward(kills, mult int, gateOpen bool) (combat, study, money, killVal int) {
	if kills <= 0 {
		return 0, 0, 0, 0
	}
	if gateOpen {
		combat = baseCombatPerKill * mult * kills
	}
	return combat, combat / 2, combat / 6, killValPerKill * kills
}

// rewardGateOpen 判断这批击杀是否给经验三件套（实战/学点/金钱）。
//
// 依据：文档 43 §三 / §9.3 —— 判定输入是「怪实战 / 玩家实战」的比值，
// 比值过低时三项同时归零，杀气不受影响。阈值本身尚未定死（观测边界
// 0.0041 为零、0.682 为满额），因此做成配置项 gate_ratio，默认 0.05。
//
// 拿不到怪实战（没配 default_mob）或玩家实战为 0（新号）时一律放行，
// 避免把「配置没填」变成「永远没收益」。
func (c *Conn) rewardGateOpen(playerCombat int) bool {
	if cfg.GateRatio <= 0 {
		return true
	}
	mobCombat := 0
	if setup.tables != nil {
		if m := setup.tables.Mobs[cfg.DefaultMobID]; m != nil {
			mobCombat = int(m.Combat)
		}
	}
	if mobCombat <= 0 || playerCombat <= 0 {
		return true
	}
	return float64(mobCombat)/float64(playerCombat) >= cfg.GateRatio
}

// formatEIDs 把 eid 列表格式化成 `0x05f67d90,0x...` 便于日志比对。
func formatEIDs(eids []uint32) string {
	if len(eids) == 0 {
		return "[]"
	}
	const hexdig = "0123456789abcdef"
	buf := make([]byte, 0, len(eids)*11+2)
	buf = append(buf, '[')
	for i, e := range eids {
		if i > 0 {
			buf = append(buf, ',')
		}
		buf = append(buf, '0', 'x')
		for shift := 28; shift >= 0; shift -= 4 {
			buf = append(buf, hexdig[(e>>uint(shift))&0xF])
		}
	}
	buf = append(buf, ']')
	return string(buf)
}
