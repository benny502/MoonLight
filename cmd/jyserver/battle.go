package main

// 战斗相关：握手 ack、击杀上报解析、结算。
//
// 依据 C1 抓包真值（逆向分析-42 / 43）+ 主动切磋三份样本（逆向分析-55）：
//
//	· 伤害与死亡判定**在客户端**，服务端只 ack，不模拟战斗；
//	· ⚠️ C→S 0xD7（28B 单位状态）真服**完全不回包** —— 四场切磋抓包
//	  （11-29 三场 + 11-30 10:11 单怪场）零例外。旧实现每条回 0xD8 血条，
//	  是 11-30 00:13 联调「敌人不动 / 攻击没伤害」的多发干扰源，已在 §12 修正。
//	  只有 C→S 0xD8（10/14B 攻击上报）才回 9B ack：01 + u32(玩家 jyid) + u32(当前气血)。
//	  旧注释把第三个 u32 写成「递减战斗倒计时」，文档 55 §3.4 已证伪：
//	  0xDC 开战值、0xD8 ack、离场 0x7B 0x18 三点同值且随掉血递减。
//	· C→S 0xDF 才是「击杀上报」：<u32 攻击者><u8 标志><N×u32 敌人 eid><u32 计数><u8 尾>，
//	  N = (len-10)/4，实测 14/22/26/30/46 字节分别是 1/3/4/5/9 个目标；
//	· 0xDF 之后服务端的响应顺序固定为：掉落四连（0xE4/0x77/0xE8/0x1A）→
//	  0xD8 多目标 ack（01 + N×(eid,4B 0)）→ 24 字节 0x7B 结算四属性。
//
// ✅ 文档 55 §8 已落地（见 battle_scene.go）：
//
//	· 结算统一走 settleBattleBatch()：清怪长帧与掉落只取本场 S→C 0xD5 名册，
//	  不再把 0xDF 载荷那套特效实体 eid 喂给 mobForEID() 反查怪种（§6.3）；
//	· 0xD8 ack 的第三个 u32 改读存档 attr 0x18 当前气血，每次攻击 −1（§3.4）。
//
// ⚠️ 剩余空白：多怪分批结算时「0xD7 里哪个字段表示死亡」未定案（§9 #11）。
// 首版仍以 C→S 0xDF 为唯一触发点，但结算已抽成独立方法，
// 抓到字段后在 0xD7 handler 里加一行 settleBattleBatch(...) 即可，不必重写链路。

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

// 结算基准（文档 43 §十二）：基础实战 60，其余三项由实战派生。
const (
	baseCombatPerKill = 60 // 单杀基础实战（代码内固定，与怪物无关）
	killValPerKill    = 10 // 杀气 = 10 × 击杀数（本怪种实测值）
)

// handleUnitStateD7 处理 C→S 0xD7：单位状态同步。
//
// 2026-11-30 10:11 真服纯切磋对照包（L2792–L2829）定案：
// 两条 C→S 0xD7（玩家 + 怪）之后**没有任何 S→C 帧**；样本①②③同样如此。
// 首版把 11-28 C1 抓包里紧跟在 0xD7 后面的 0xD8 误归因为 0xD7 的应答，
// 导致每次状态同步都多发一条血条，客户端战斗状态机被推乱。
//
// 唯一保留的例外：带 0xD9 站位初始化的场次里玩家自己的 0xD7 回
// `0xEF <玩家eid> 23`（文档 42 C1 抓包 10:41:34.518 等三处）。
// 文档 42 的 C1 抓包本身就是真服样本（见 §15），但 0xEF 与 0xD7 的因果
// 尚未逐帧闭环；此处保守保留旧行为，不影响纯切磋场景。
func handleUnitStateD7(c *Conn, args []byte) {
	if len(args) < 4 {
		c.log.Printf("[#%d] 0xD7 长度异常 %d，忽略", c.id, len(args))
		return
	}
	eid := binary.LittleEndian.Uint32(args[0:4])
	c.mu.Lock()
	c1Path := len(c.battleGridPool) > 0
	c.mu.Unlock()
	if c1Path && eid == c.account {
		if err := c.send(cmdBattleFxEF, buildBattleFxEF(c.account, battleFxPlayerState)); err != nil {
			c.log.Printf("[#%d] 回 0xEF 玩家状态失败: %v", c.id, err)
		}
	}
	if len(args) >= 27 {
		c.log.Printf("[#%d] 0xD7 单位状态：eid=0x%08X 计数=%d 序号=%d（真服不回包）",
			c.id, eid,
			binary.LittleEndian.Uint32(args[15:19]),
			binary.LittleEndian.Uint32(args[23:27]))
	}
}

// combatAckSide 判定 C→S 0xD8 这一击的受击方。
//
// 14B 布局：<u32 攻击者句柄><u8 动作标志><u32 受击者句柄><u32 战斗序号><u8 校验>；
// 10B 布局：<u32 攻击者句柄><u8 00><u32 战斗序号><u8 校验>（真服零回包）。
//
// 2026-11-30 22:18 真服击杀样本 + 10:11 / 11-29 三场共 5 场零例外：
// 攻击者句柄最高字节 05（敌方 jyid 段）→ 敌打我 → 9B ack 里写玩家 eid + 当前气血；
// 00（我方 jyid 段）→ 我打敌 → 写敌人 eid + 敌人血量（100 活 / 0 死）。
// 旧实现不解析这个字节，一律写玩家 eid，客户端把玩家自己的每次攻击都算成
// 「玩家受击」，敌人血条永远不动 —— 这就是联调里「玩家打不掉血」的直接原因。
func combatAckSide(args []byte) int {
	if len(args) < 14 {
		return -1 // 10B：真服不回包
	}
	switch args[3] {
	case 0x00:
		return 1 // 我方攻击 → 敌人受击
	case 0x05:
		return 0 // 敌方攻击 → 玩家受击
	default:
		return 0 // 未知阵营保守沿用旧行为（玩家受击）
	}
}

// handleAtkReportD8 处理 C→S 0xD8：攻击结算上报。
//
// 伤害/死亡判定仍在客户端，服务端只把这一击归属到正确的受击者并回 9B 血条：
// 敌打我 → 玩家 eid + 当前气血 −1；我打敌 → 敌人 eid + 敌人血量。
func handleAtkReportD8(c *Conn, args []byte) {
	switch combatAckSide(args) {
	case -1:
		c.log.Printf("[#%d] 0xD8 %dB 上报（真服不回包）", c.id, len(args))
	case 1:
		// [5:9] = 受击者句柄；真服服务端不靠它查目标，这里只用于多怪分账。
		handle := uint32(0)
		if len(args) >= 9 {
			handle = binary.LittleEndian.Uint32(args[5:9])
		}
		c.sendEnemyHitAck(handle)
	default:
		c.sendCombatAck(1)
	}
	// 攻击扣精气神（默认全 0 = 不扣；规则未实测，见 config.ini [vitals]）
	c.spendVitals(vitalsDelta{
		Jing: cfg.CostAttackJing, Qi: cfg.CostAttackQi, Shen: cfg.CostAttackShen,
	})
}

// enemyHitState 记录某个 C→S 0xD8 受击者句柄对应的敌人 eid 与受击次数。
//
// 私服 srv.exe 反编译定案（FUN_0040db88 / FUN_00406bc5，2026-11-30 §14）：
//   - 服务端用「连接名字符串」在战斗单位数组 DAT_00dd8518 里定位当前玩家
//     （+0x58 = 名称键，+0x50 = 单位索引），客户端 0xD8 里的 u32 句柄
//     **从不参与**目标查找；
//   - 0xD8 ack 的 eid/hp 取自同一个战斗单位对象（+0x5c / 属性 0x80000301），
//     而句柄↔eid 的绑定只存在于服务端内存，从不下发网络。
//
// 因此 Go 服无法从抓包层面还原真服的句柄映射。这里按「句柄首次出现顺序
// 轮转分配本场名册 eid」做工程兜底：单敌人行为与真服逐字节一致，
// 多敌人时每只独立计数，避免旧实现把全部伤害都算到 roster[0] 头上。
type enemyHitState struct {
	eid  uint32
	hits int
}

// enemyAckHPForHits 按本敌人累计受击次数给出 ack 里的血量：
// 默认 100（活），达到 enemy_hits_to_kill 后回 0（死亡信号）。
func enemyAckHPForHits(hits int) int {
	hp := cfg.EnemyAckHP
	if hp < 0 {
		return 0
	}
	if cfg.EnemyHitsToKill > 0 && hits >= cfg.EnemyHitsToKill {
		return 0
	}
	return hp
}

// battleEnemyEidsLocked 返回本场敌人 eid 列表，调用方须已持 c.mu。
func (c *Conn) battleEnemyEidsLocked() []uint32 {
	if len(c.battleRoster) > 0 {
		out := make([]uint32, 0, len(c.battleRoster))
		for _, u := range c.battleRoster {
			out = append(out, u.EID)
		}
		return out
	}
	return c.battleEids
}

// sendEnemyHitAck 回「我方攻击敌人」的 9B 0xD8：01 + 敌人 eid + 敌人血量。
//
// targetHandle = C→S 0xD8 的 [5:9] 受击者句柄（真服是客户端本地实体句柄）。
// 血量真值（11-30 10:11 / 22:18 两场）：100 = 活着，0 = 这一击击杀。
//
// ⚠️ 私服 srv.exe 反编译（文档 56 §14.2）证明真服其实**按伤害值维护单位气血**
// （伤害 ×10/100 写回属性 0x80000301），ack 里的 hp 是真实当前值；
// 黄狗 100→0 / 白羊一击 0 是伤害与怪血的结果，不是固定击数规则。
// 这里沿用累计受击次数只是工程兜底：enemy_hits_to_kill=0 关掉模拟，恒回 enemy_ack_hp。
func (c *Conn) sendEnemyHitAck(targetHandle uint32) {
	c.mu.Lock()
	if c.battleEnemyHits == nil {
		c.battleEnemyHits = make(map[uint32]enemyHitState)
	}
	eids := c.battleEnemyEidsLocked()
	if len(eids) == 0 {
		c.mu.Unlock()
		c.log.Printf("[#%d] 0xD8 我方攻击：无敌人名册，跳过血条 ack", c.id)
		return
	}
	st, ok := c.battleEnemyHits[targetHandle]
	if !ok {
		// 新句柄：按首次出现顺序轮转分配名册里的一只敌人。
		st = enemyHitState{eid: eids[c.battleHitCursor%len(eids)]}
		c.battleHitCursor++
	}
	st.hits++
	c.battleEnemyHits[targetHandle] = st
	eid, hits := st.eid, st.hits
	c.mu.Unlock()

	hp := enemyAckHPForHits(hits)
	if err := c.send(cmdCombatAckD8, buildCombatAck(eid, uint32(hp))); err != nil {
		c.log.Printf("[#%d] 回 0xD8 敌人血条失败: %v", c.id, err)
	}
	c.log.Printf("[#%d] 0xD8 我方攻击：句柄 0x%08X → 敌人 eid=0x%08X 第 %d 击 → 血量 %d",
		c.id, targetHandle, eid, hits, hp)
}

// sendCombatAck 发一条 0xD8 战斗 ack：01 + u32(jyid) + u32(当前气血)。
//
// 旧实现用硬编码 combatCounterStart=0xE280 递减冒充「回合倒计时」，
// 文档 55 §3.4 已证伪。现在直接读存档 attr 0x18，damage>0 时先扣血再下发，
// 这样 0xDC 开战值、逐次 ack、离场 0x7B 18 01 三点天然一致。
func (c *Conn) sendCombatAck(damage int) {
	if damage > 0 {
		c.addVitals(vitalsDelta{Qi: -damage})
	}
	v := c.vSnapshot()
	if err := c.send(cmdCombatAckD8, buildCombatAck(c.account, uint32(v.Qi))); err != nil {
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
	c.mu.Unlock()
	c.log.Printf("[#%d] 进战斗（0xDA 站位初始化分支）：%d 个敌人 eid=%v", c.id, len(eids), formatEIDs(eids))
}

// handleKillReportDF 处理 C→S 0xDF：击杀上报。
//
// ⚠️ 文档 55 §6.1/§6.3：0xDF 载荷里的 eid 是另一套特效实体编号，只用来取「本批击杀数」；
// 清怪长帧、掉落、怪种一律以本场 S→C 0xD5 名册为准（见 settleBattleBatch）。
// 多怪时 0xDF 可能分批上报，甚至第一批由 0xD7 触发（§9 #11 未定案），
// 所以结算逻辑抽成独立方法，方便后续在别的触发点复用。
func handleKillReportDF(c *Conn, args []byte) {
	eids := parseKillEIDs(args)
	if len(eids) == 0 {
		c.log.Printf("[#%d] 0xDF 长度异常 %d，忽略", c.id, len(args))
		return
	}
	c.log.Printf("[#%d] 击杀上报：%d 个目标 eid=%v", c.id, len(eids), formatEIDs(eids))
	c.settleBattleBatch(len(eids), eids)
}

// settleBattleBatch 结算一批击杀，响应顺序严格照文档 55 §6.1：
//
//	0x7B(0x1B 当前内力) → 掉落四连 ×K → 0xD8(01 + N×(名册 eid + 4B 0)) → 0x7B(24B 四属性)
//
// 样本②（1 只陶孟邪，无掉落表）：7B 1B → D8 9B → 7B 24B；
// 样本③（7 只白羊，两批 4+3）：每批 7B 1B → 3 组掉落四连 → D8 33B/25B → 7B 24B。
// fallbackEids 只在「没有 0xD5 名册」的旧 0xDA 站位初始化分支使用，保持旧行为。
func (c *Conn) settleBattleBatch(kills int, fallbackEids []uint32) {
	eids := c.takeBattleBatch(kills)
	if len(eids) == 0 {
		eids = fallbackEids
	}
	if len(eids) == 0 {
		return
	}
	n := len(eids)

	// ① 当前内力：实测每批 428→427→426（文档 55 §9 #14，疑似战斗耗内力）。
	// 做成配置，默认 1；填 0 则只发当前值不递减。
	if cfg.NeiPerBatch > 0 {
		c.addVitals(vitalsDelta{Nei: -cfg.NeiPerBatch})
	}
	v := c.vSnapshot()
	if err := c.send(cmdAttr7B, buildAttrAck7B(AttrEntry{ID: AttrIDNei, Value: int64(v.Nei)})); err != nil {
		c.log.Printf("[#%d] 结算下发 0x7B 内力失败: %v", c.id, err)
	}

	// ② 掉落四连（drop.go 现有实现实测逐字段吻合，直接复用）
	c.dropForKills(eids)

	// ③ 多目标清怪 ack：01 + N×(eid + 4 字节 0)
	if err := c.send(cmdCombatAckD8, buildMultiTargetAck(eids)); err != nil {
		c.log.Printf("[#%d] 0xDF 回 0xD8 失败: %v", c.id, err)
	}

	// ④ 结算四属性（24B 0x7B）
	c.settleKills(n)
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
		if m := setup.tables.Mobs[c.battleMobID()]; m != nil {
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
