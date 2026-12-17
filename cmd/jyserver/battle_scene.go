package main

// 主动进战斗 / 战斗场景 / 怪物生成（逆向分析-55，2026-11-29 三份真服抓包定案）。
//
// 与 battle.go 的区别：battle.go 是「战斗后半段」（多怪名册上报的 0xD7/0xD8/0xDA/0xDF），
// 本文件是「战斗前半段」——玩家点 NPC 切磋或点场景里的怪，客户端先进战斗态、再要参战名单。
//
// 时序（样本① L670–L692 / ② L925–L947 / ③ L1112–L1226）：
//
//	C→S 0x6F(17B, 可选，同图事件触发，真服不回包)
//	C→S 0x30(27B)  → S→C 0xD1(24B) + 0x82(eid,0200) + 0xDD(14B 含当前气血)
//	C→S 0xE3(8B)   → S→C 0xD5(我方 N=1) + 0xD5(敌方 N=1/2/7)
//	C→S 0xD4(11B)  → S→C 0xD4(6B ack)      0xD3(7B) 真服无回包
//	C→S 0xF9(空)   → S→C 0xF9 01           （仅认输路径）
//	C→S 0xE5(6B)   → S→C 0x81(01/02) + 0x82(eid,0000) + 0xE6(eid) + 0x7B 18 01 <当前气血>
//
// ⚠️ 文档 55 §5.1：**战斗不换图**。整场 0 条 0x08/3D/42/B8/B9/31，
// map/x/y/flag 沿用原值；战斗画面是客户端本地 UI 状态。
// 实现时绝不发换图序列，也不要凭空造「战斗地图 id」。
//
// ⚠️ 文档 55 §4：怪 eid = 1e8 + 槽位×1e5 + mob_id，故 mob_id = eid % 100000。
// 该公式只适用于本文件下发的 0xD5 名册；0xDF 载荷里的 eid 是另一套编号（§6.3）。

import (
	"encoding/binary"
	"sync/atomic"
	"time"
)

// 上行命令字（C→S）。
const (
	cmdBattleStart30  = 0x30 // 请求进入战斗：27B，头 4B = 目标 eid（0 = 由服务端生成）
	cmdBattleRosterE3 = 0xE3 // 请求参战名单：8B
	cmdBattleMiscD3   = 0xD3 // 7B，语义未定，真服无回包
	cmdBattleActD4    = 0xD4 // 攻击：11B（同号双向）
	cmdBattleFleeF9   = 0xF9 // 认输：空载荷（同号双向）
	cmdBattleLeaveE5  = 0xE5 // 离场：6B
)

// 下行命令字（S→C）。0x82 复用 handlers.go 的 cmdAck82，0x7B 复用 attrsend.go 的 cmdAttr7B。
const (
	cmdBattleStartAckD1 = 0xD1 // 24B：<u16 战斗句柄><u32 目标eid><18B 参数块>
	cmdBattleRosterD5   = 0xD5 // 2+6N：<u16 N> + N×(<u32 eid><u16 tag>)
	cmdBattleOpenDC     = 0xDC // 23B：旧私服开战帧，第 4 个 u32 = 当前气血
	cmdBattleOpenDD     = 0xDD // 14B：官服开战帧（20:09 抓包）：01 01 | <u32 eid> | <u32 当前气血> | 00×4
	cmdBattleResult81   = 0x81 // 1B：01 正常结束 / 02 中途认输
	cmdBattleLeaveE6    = 0xE6 // 4B：<u32 玩家 eid>
	// 0xEF 5B：<u32 eid><1B 值>。官服 22 条真帧里值只有 10(我方)/16(敌方)，
	// 全程不随气血变化 ⇒ 不是气血，暂不实现（文档 70 §3.3）。
	// 气血广播是 0xD8 的 9B ack：01 | eid | hp（＝ buildCombatAck）。
	cmdBattleHpEF = 0xEF
)

// 0x82 状态码与 0xD5 阵营 tag（三场实测恒定）。
const (
	battleStatusNormal   uint16 = 0
	battleStatusFighting uint16 = 2
	battleTagAlly        uint16 = 0x0940
	battleTagEnemy       uint16 = 0x0855
)

// 已按官服/客户端行为定死的战斗参数，不再作为用户配置。
const (
	defaultMobID       uint32 = 40071 // 兜底怪：老虎（0xDA 未到或反查失败时用）
	fallbackSpawnCount int    = 1     // 兜底只生成 1 只；真实数量一律来自 0xDA
	battleHandleBase   uint16 = 1     // 0xD1 句柄基数，逐场 +1（官服样本 0x17 是第 23 场）
)

// battleUnit 是 0xD5 名册里的一条 6 字节记录。
type battleUnit struct {
	EID   uint32
	Tag   uint16
	MobID uint32 // 服务端自己记的怪种，供结算/掉落反查（文档 55 §6.3）
}

// ---------- 帧构造（纯函数，便于单测逐字节对照抓包） ----------

// battleHandleSeq 全局战斗句柄计数器；官服按场次递增（20:09 样本头 2B = 0x0017）。
// 客户端把 D1 头 2B 原样回传到随后的 0xD9/0xD2，但不做校验，仅用于逐字节还原。
var battleHandleSeq atomic.Uint32

// nextBattleHandle 取下一个战斗句柄。基数固定 1，之后逐场 +1。
func nextBattleHandle() uint16 {
	return battleHandleBase + uint16(battleHandleSeq.Add(1)-1)
}

// buildBattleStartAckD1 构造 24B 开战确认：<u16 战斗句柄> + <u32 目标eid> + <18B 参数块>。
//
// 句柄：官服 20:09 抓包为 0x0017（旧私服样本为 0x0001），按场次递增，见 nextBattleHandle。
// 参数块 = C→S 0x30[4:22] 原样回显。私服会把块内偏移 10 的 2 字节改成服务端时钟
// （样本① 18 A8→3D A8、② AD 0E→0F 0F、③ 2A D1→61 D1），语义未定；
// 文档 55 §3.2 建议按不透明 blob 原样回显，首版照此实现。
func buildBattleStartAckD1(handle uint16, targetEID uint32, params []byte) []byte {
	p := make([]byte, 6, 24)
	binary.LittleEndian.PutUint16(p[0:2], handle)
	binary.LittleEndian.PutUint32(p[2:6], targetEID)
	blk := make([]byte, 18)
	copy(blk, params)
	return append(p, blk...)
}

// buildStatus82 构造 6B 状态帧：<u32 玩家 eid><u16 状态码>。
// 真值：L673 `B3 11 05 00 02 00`（进战斗）、L690 `B3 11 05 00 00 00`（离场）。
func buildStatus82(eid uint32, status uint16) []byte {
	p := make([]byte, 6)
	binary.LittleEndian.PutUint32(p[0:4], eid)
	binary.LittleEndian.PutUint16(p[4:6], status)
	return p
}

// buildBattleOpenDC 构造 23B 开战状态帧。
//
// 真值（三场逐字节相同）：`01 00 | B3 11 05 00 | 01 00 00 00 | 90 E2 00 00 | 00×9`。
// 文档 55 §3.4 定案第 4 个 u32 = 当前气血（不是倒计时）：样本③ 58000 起、
// 每次攻击 −1 到 57994，离场 0x7B 18 01 也是 57994，三点闭环。
func buildBattleOpenDC(eid, hp uint32) []byte {
	p := make([]byte, 23)
	p[0], p[1] = 0x01, 0x00
	binary.LittleEndian.PutUint32(p[2:6], eid)
	binary.LittleEndian.PutUint32(p[6:10], 1)
	binary.LittleEndian.PutUint32(p[10:14], hp)
	return p
}

// buildBattleOpenDD 构造官服 14B 开战帧（2026-12-02 20:09 darkthunder_snapshot.pcapng）。
//
// 真值：`01 01 | 76 8D 01 00 | D2 00 00 00 | 00 00 00 00`
//
//	[0:2] = 01 01（固定）
//	[2:6] = <u32 玩家 eid>（样本 0x00018D76 = 玩家账号）
//	[6:10] = <u32 当前气血>（样本 210）
//	[10:14] = 00×4
//
// 与旧私服 0xDC(23B) 完全不同：命令字、长度、字段布局都不同。客户端版本与官服一致，
// 所以本服固定发 0xDD；0xDC 只保留帧构造函数供历史抓包对照，不在运行时使用。
func buildBattleOpenDD(eid, hp uint32) []byte {
	p := make([]byte, 14)
	p[0], p[1] = 0x01, 0x01
	binary.LittleEndian.PutUint32(p[2:6], eid)
	binary.LittleEndian.PutUint32(p[6:10], hp)
	return p
}

// buildBattleRoster 构造 0xD5 阵营名册：2 + 6N 字节。
//
// 真值：我方 L678 `01 00 B3 11 05 00 40 09`；
// 敌方 L679（2 只黄狗）`02 00 4B 7D F6 05 55 08 EB 03 F8 05 55 08`。
func buildBattleRoster(units []battleUnit) []byte {
	p := make([]byte, 2, 2+6*len(units))
	binary.LittleEndian.PutUint16(p[0:2], uint16(len(units)))
	for _, u := range units {
		var b [6]byte
		binary.LittleEndian.PutUint32(b[0:4], u.EID)
		binary.LittleEndian.PutUint16(b[4:6], u.Tag)
		p = append(p, b[:]...)
	}
	return p
}

// buildBattleActAck 构造 6B 攻击 ack：<u32 目标eid><u8><u8>。
// 尾 2B 实测像坐标（文档 55 §9 #7），语义未定；用玩家当前坐标低字节填，
// 客户端只拿它做攻击表现，不影响战斗主流程。
func buildBattleActAck(eid uint32, x, y byte) []byte {
	p := make([]byte, 6)
	binary.LittleEndian.PutUint32(p[0:4], eid)
	p[4], p[5] = x, y
	return p
}

// buildBattleLeaveE6 构造 4B 离场帧：<u32 玩家 eid>。
func buildBattleLeaveE6(eid uint32) []byte {
	p := make([]byte, 4)
	binary.LittleEndian.PutUint32(p[0:4], eid)
	return p
}

// ---------- 本场状态 ----------

// battleIsActive 报告是否处于主动进战斗链路（0x30 起、0xE5 止）。
func (c *Conn) battleIsActive() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.battleActive
}

// spawnBattleUnits 在 E3 阶段预置一份敌方名册（真正的名册等 0xDA 定稿）。
//
// 怪种只取 C→S 0x30 头 4B 的目标 eid（直接点场景里已存在的怪，样本②
// 0x05F67784 → 38532 陶孟邪）；头 4B 为 0 时用固定兜底怪 40071 ×1。
// 服务端不再维护任何怪物分布表：所有场次的名册都由客户端 0xDA 上报的场景怪
// eid 定稿（见 battle.go handleBattleInitDA），这里只是 0xDA 缺席时的占位。
func (c *Conn) spawnBattleUnits() []battleUnit {
	c.mu.Lock()
	target := c.battleTargetEid
	c.mu.Unlock()

	// ① 点场景里已存在的怪（0x30 头 4B 非 0）：怪种由 eid 反查。
	if target >= cfg.EIDBase {
		if id := target % 100000; id > 0 && setup.tables != nil && setup.tables.Mobs[id] != nil {
			return c.makeBattleUnits(id, fallbackSpawnCount)
		}
	}

	// ② 兜底：固定老虎 ×1；真实场次以 0xDA 场景怪定稿。
	return c.makeBattleUnits(defaultMobID, fallbackSpawnCount)
}

// makeBattleUnits 按 eid = base + 槽位×step + mob_id 摊出 n 只同名怪。
func (c *Conn) makeBattleUnits(mobID uint32, n int) []battleUnit {
	if mobID == 0 {
		mobID = defaultMobID
	}
	if n < 1 {
		n = 1
	}
	if n > 255 {
		n = 255
	}
	units := make([]battleUnit, 0, n)
	for i := 0; i < n; i++ {
		eid := cfg.EIDBase + uint32(i)*cfg.EIDStep + mobID
		units = append(units, battleUnit{EID: eid, Tag: battleTagEnemy, MobID: mobID})
	}
	return units
}

// takeBattleBatch 从名册里顺序取出本批被击杀的怪 eid（支持分批结算）。
//
// 文档 55 §6.1：7 只白羊分两批（4 + 3）各结算一次；清怪长帧的 eid 一律取
// 0xD5 名册，不能取 0xDF 载荷里那套特效实体 eid（§6.3）。
func (c *Conn) takeBattleBatch(kills int) []uint32 {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.battleActive || len(c.battleRoster) == 0 || kills <= 0 {
		return nil
	}
	start := c.battleSettled
	if start >= len(c.battleRoster) {
		return nil
	}
	end := start + kills
	if end > len(c.battleRoster) {
		end = len(c.battleRoster)
	}
	out := make([]uint32, 0, end-start)
	for _, u := range c.battleRoster[start:end] {
		out = append(out, u.EID)
	}
	c.battleSettled = end
	return out
}

// takeBattleBatchByEIDs 按明确的死亡 eid 取本批结算名单。
//
// 群攻（0xDF/0xD8 18B/22B）一次能打死多只，且死亡顺序不一定等于名册顺序
// （13:40 群攻：先死名册第 2 只、再死第 3/4/6 只）。旧 takeBattleBatch 按
// battleSettled 从名册头部顺序取，会把**没死的怪**算进清怪帧和掉落。
// 这里按 eid 逐个核对：只收仍在名册且未结算过的，并记入已结算集合。
func (c *Conn) takeBattleBatchByEIDs(eids []uint32) []uint32 {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.battleActive || len(c.battleRoster) == 0 || len(eids) == 0 {
		return nil
	}
	if c.battleSettledEIDs == nil {
		c.battleSettledEIDs = make(map[uint32]bool, len(c.battleRoster))
	}
	out := make([]uint32, 0, len(eids))
	seen := make(map[uint32]bool, len(eids))
	for _, eid := range eids {
		if seen[eid] {
			continue
		}
		seen[eid] = true
		inRoster := false
		for _, u := range c.battleRoster {
			if u.EID == eid {
				inRoster = true
				break
			}
		}
		if !inRoster || c.battleSettledEIDs[eid] {
			continue
		}
		c.battleSettledEIDs[eid] = true
		out = append(out, eid)
	}
	if len(out) > 0 {
		c.battleSettled += len(out)
		if c.battleSettled > len(c.battleRoster) {
			c.battleSettled = len(c.battleRoster)
		}
	}
	return out
}

// battleRosterCount 返回本场名册人数（**含已结算的**）。
//
// takeBattleBatch 在「没有名册」和「名册已结算完」两种情况下都返回 nil，
// 但二者的处理必须不同：没名册才允许回落到 0xDF 载荷里的 eid（旧 0xDA 分支），
// 名册结算完则必须忽略后续 0xDF（官服会一只怪连发十几条过程上报，见文档 67 §4.2）。
func (c *Conn) battleRosterCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.battleRoster)
}

// battleMobID 给收益门槛用：优先本场怪种，没有名册时回落到固定兜底怪。
func (c *Conn) battleMobID() uint32 {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.battleRoster) > 0 && c.battleRoster[0].MobID != 0 {
		return c.battleRoster[0].MobID
	}
	return defaultMobID
}

// ---------- 上行 handler ----------

// handleBattleStart30 处理 C→S 0x30：进战斗，同批下发三连。
func handleBattleStart30(c *Conn, args []byte) {
	if len(args) < 22 {
		c.log.Errorf("[#%d] 0x30 进战斗长度异常 %d（需 ≥22），忽略", c.id, len(args))
		return
	}

	// 自动练功面板的 0x30 控制帧带 F5 32：私服遇到 F5 直接跳过整条进战斗链路，
	// 本服也必须早返回，否则关闭面板时会误回 0xD1/0x82 02/0xDD 导致客户端黑屏。
	if isAutoPracticeControl30(args) {
		if isAutoPracticeStop30(args) {
			c.log.Infof("[#%d] 自动练功停止（0x30 args[18]=01 F5 32），不进战斗", c.id)
			if cfg.AutoPracticeEnabled {
				clearAutoPracticeBattleState(c, "面板停止")
			}
		} else {
			c.log.Debugf("[#%d] 自动练功开始/续练控制帧（0x30 F5 32），不进战斗", c.id)
		}
		return
	}

	target := binary.LittleEndian.Uint32(args[0:4])

	// 2026-12-02 20:09 官服抓包定案：服务端不屏蔽走路暗雷，
	// 0x6F + 0x30(tgt=0) 与点怪走同一条进战斗链路。

	v := c.vSnapshot()
	handle := nextBattleHandle()
	c.mu.Lock()
	c.battleHandle = handle
	// 文档 55 §20：本场 0xD4 的 XOR 掩码 K = (userid + arandseed + 6) % 50，
	// arandseed 取自 0x30 args[14:18]（官服 11 场 10/10 命中，见 §20.2）。
	// battleSeedFrom30 会挡掉 100B+ 的非战斗 0x30，避免污染整场 K。
	if s, ok := battleSeedFrom30(args); ok {
		c.battleRandSeed = s
		c.battleRandSeedSet = true
	} else {
		c.battleRandSeedSet = false
	}
	c.mu.Unlock()
	if len(args) < 18 || len(args) > 32 {
		c.log.Debugf("[#%d] 0x30 长度 %d 非真战斗形态（27B），不取 arandseed；本场 0xD4 走矩形兜底",
			c.id, len(args))
	}

	if err := c.send(cmdBattleStartAckD1, buildBattleStartAckD1(handle, target, args[4:22])); err != nil {
		c.log.Errorf("[#%d] 回 0xD1 失败: %v", c.id, err)
	}
	if err := c.send(cmdAck82, buildStatus82(c.account, battleStatusFighting)); err != nil {
		c.log.Errorf("[#%d] 回 0x82(战斗中) 失败: %v", c.id, err)
	}
	if err := c.send(cmdBattleOpenDD, buildBattleOpenDD(c.account, uint32(v.Qi))); err != nil {
		c.log.Errorf("[#%d] 回 0xDD 失败: %v", c.id, err)
	}

	mapx := binary.LittleEndian.Uint32(args[10:14])

	c.mu.Lock()
	c.battleActive = true
	c.battleLeaveDone = false // 新一场：离场收尾权归零（防上一场的幂等标记带到这里）
	c.battleTargetEid = target
	if mapx%100 == 0 && mapx > 0 {
		c.battleMap = uint16(mapx / 100)
	} else {
		c.battleMap = c.lastMap
	}
	c.battleSurrendered = false
	c.battleSettled = 0
	c.battleSettledEIDs = nil
	c.battleEnemyD5Pend = false
	c.battleRoster = nil
	c.battleMob = nil
	c.battleHP = nil // §28：本场气血随名册一起作废
	c.battleMaxHP = nil
	c.battleGridPool = nil
	c.battleGridMask = 0
	c.battleGridMaskSet = false
	c.battlePlayerGrid = [2]byte{}
	c.battlePlayerGridSet = false
	c.battleMotionSeq = 0
	c.battleEnemyHits = make(map[uint32]enemyHitState)
	c.battleHitCursor = 0
	// 自动练功防加速基准：点「開始練功」也是走 0x30 进战斗，从这一刻起算 7 秒。
	c.autoPracticeAt = time.Now()
	from6F := c.battleFrom6F
	mapAtBattle := c.lastMap
	c.mu.Unlock()

	path := "直接点场景里的怪"
	if from6F {
		path = "NPC 对话式切磋（前置 0x6F）"
	}
	c.log.Infof("[#%d] 进入战斗（%s）：目标 eid=0x%08X 当前气血 %d 地图 %d（不换图）",
		c.id, path, target, v.Qi, mapAtBattle)
}

// handleBattleRosterE3 处理 C→S 0xE3：下发我方 / 敌方两条 0xD5 名册。
func handleBattleRosterE3(c *Conn, args []byte) {
	if !c.battleIsActive() {
		c.log.Debugf("[#%d] 0xE3 但本连接不在战斗态，忽略", c.id)
		return
	}
	ally := []battleUnit{{EID: c.account, Tag: battleTagAlly}}
	if err := c.send(cmdBattleRosterD5, buildBattleRoster(ally)); err != nil {
		c.log.Errorf("[#%d] 回 0xD5 我方名单失败: %v", c.id, err)
	}
	units := c.spawnBattleUnits()

	c.mu.Lock()
	c.battleRoster = units
	c.battleMob = make(map[uint32]uint32, len(units))
	for _, u := range units {
		c.battleMob[u.EID] = u.MobID
	}
	mapID := c.battleMap
	c.mu.Unlock()

	eids := make([]uint32, 0, len(units))
	for _, u := range units {
		eids = append(eids, u.EID)
	}

	// 敌方名单**必须等 0xDA 定稿**（2026-12-15 起所有地图统一，不再有「服务端权威图」例外）。
	//
	// 官服 20:09 暗雷样本的顺序是 E3 → C→S D9/D2/DA/DB → S→C D5(我方) + D5(敌方)，
	// 敌方 D5 全程只发一次，内容就是 0xDA 上报的场景怪 eid。
	// 若 E3 先发预置名单、DA 到达后再补一条 D5 覆盖，客户端把 D5 当增量时
	// 名册里会多出**永远没有位置帧**的预置怪，画面表现为「怪卡在地图外/边角」；
	// 更严重的是服务端没有任何可靠分布来源，猜出来的怪种/数量常与场景不符
	// （17:36 白羊 6≠7、17:40 白羊≠流氓），名册对不上就打不到。
	// 所以 E3 只发我方，敌方一律延后到 0xDA；万一 0xDA 没来或 eid 全部反查失败，
	// 由 0xDB 兜底补发这份预置名册（兜底怪 ×1）。
	c.mu.Lock()
	c.battleEnemyD5Pend = true
	c.mu.Unlock()
	c.log.Debugf("[#%d] 参战名单：我方 1 / 敌方延后（map=%d，等 0xDA 定稿后只发一次；预置 %d 只 eid=%s）",
		c.id, mapID, len(units), formatEIDs(eids))
}

// handleBattleActD4 处理 C→S 0xD4：攻击动作，回 6B ack。
//
// 尾 2B = 请求 args[4:6] XOR 本场掩码 K（文档 55 §14，60+ 组真值零例外）。
// K 每场固定：优先用 battle_grid_mask 手动指定；默认 auto 时由第一条请求 +
// 0xD9 合法矩形自动反推并缓存。解扰结果再 clamp 到矩形仅作异常兜底，
// 绝不能像 §13 那样把正常值推到 min/max 角点（那会让怪在两次攻击间飞出棋盘）。
//
// 单/双怪场严格 1 请求 1 ack；只有多怪场（≥3）且显式开启
// battle_motion_enabled 时才补发其它单位位置帧（样本③ 20:26）。
func handleBattleActD4(c *Conn, args []byte) {
	if len(args) < 6 {
		c.log.Errorf("[#%d] 0xD4 攻击长度异常 %d，忽略", c.id, len(args))
		return
	}
	eid := binary.LittleEndian.Uint32(args[0:4])

	c.mu.Lock()
	pool := append([][2]byte(nil), c.battleGridPool...)
	c.mu.Unlock()
	rect := battleGridRectFromPool(pool)

	// 官服定案：ack = 请求值 XOR K，K = (userid + arandseed + 6) % 50。
	// 文档 55 §20：官服真战斗 10/10 逐字节命中，与本机官方客户端算出的 K 完全一致；
	// 三条独立实现（官服抓包、单机版反汇编、Go 服）互相印证，故为唯一模型。
	// 仅在拿不到 arandseed（老包/截断/非战斗 0x30）时才退回「按 0xD9 矩形反推」。
	var mask byte
	var x, y byte
	source := "公式"
	c.mu.Lock()
	mask, maskSet := c.battleGridMask, c.battleGridMaskSet
	switch {
	case cfg.BattleGridMask >= 0:
		mask, maskSet, source = byte(cfg.BattleGridMask), true, "config"
	case cfg.BattleGridMask == -1 && c.battleRandSeedSet:
		// 公式模式（默认）：K = (userid + arandseed + 6) % 50。
		mask = battleGridMask(int32(c.account), c.battleRandSeed)
		maskSet, source = true, "公式"
		c.battleGridMask, c.battleGridMaskSet = mask, true
	case !maskSet:
		// 兜底：没有 arandseed（老包/被截断）时，按合法矩形猜 —— 正常流程不会走到。
		mask = battleGridAutoMask(args[4], args[5], rect)
		source = "兜底(缺seed)"
		c.battleGridMask, c.battleGridMaskSet = mask, true
	}
	c.mu.Unlock()
	x, y = battleGridDecodeOpen(args[4], args[5], mask)
	// 默认不收敛：0xD9 只是初始站位包围盒，官服真值 ack 会越出它（x 到 19，矩形下限 21）。
	// 强行夹进去会把正确坐标改错，怪就贴到地图边上。只有显式开 battle_grid_rect_clamp 才钳。
	if cfg.BattleGridRectClamp {
		if cx, cy := rect.clamp(x, true), rect.clamp(y, false); cx != x || cy != y {
			c.log.Debugf("[#%d] 0xD4 ack 格越出 0xD9 矩形 x%d..%d/y%d..%d，按配置钳位 (%d,%d)→(%d,%d)",
				c.id, rect.loX, rect.hiX, rect.loY, rect.hiY, x, y, cx, cy)
			x, y = cx, cy
		}
	}
	if err := c.send(cmdBattleActD4, buildBattleActAck(eid, x, y)); err != nil {
		c.log.Errorf("[#%d] 回 0xD4 ack 失败: %v", c.id, err)
	}
	c.log.Debugf("[#%d] 0xD4 攻击：目标 eid=0x%08X 请求格(%d,%d) XOR 掩码 %d(%s) → ack 格(%d,%d)",
		c.id, eid, args[4], args[5], mask, source, x, y)
	c.broadcastBattleMotion(x, y, eid)
}

// handleBattleMiscD3 处理 C→S 0xD3（7B）：前 2B 是战斗格坐标，后 4B 是时钟，尾 03。
//
// 四场真服样本对 0xD3 **无任何 S→C 回包**（含 10:11 单怪场的 2 条）。
// 11-30 首版借 0xD3 驱动位置广播属误判，已撤回；这里只记坐标与诊断日志。
// 2026-12-15：前 2B 是**玩家自己的战斗格坐标**（如 `17 1A` = (23,26)，
// 与官方羊毛落地帧 `17 1a 18 ad` 的 (23,26) 一致），掉落 0xE4 的落点必须用它，
// 不能再用世界地图 lastX/lastY（会被 clamp 成 255）。
func handleBattleMiscD3(c *Conn, args []byte) {
	if len(args) >= 2 {
		c.mu.Lock()
		c.battlePlayerGrid = [2]byte{args[0], args[1]}
		c.battlePlayerGridSet = true
		c.mu.Unlock()
		c.log.Debugf("[#%d] 0xD3 len=%d 玩家战斗格(%d,%d)（真服不回包）",
			c.id, len(args), args[0], args[1])
		return
	}
	c.log.Debugf("[#%d] 0xD3 len=%d（格坐标上报，真服不回包）", c.id, len(args))
}

// handleBattleFleeF9 处理 C→S 0xF9：主动认输。回 01 并标记离场结果码 02。
func handleBattleFleeF9(c *Conn, args []byte) {
	c.mu.Lock()
	c.battleSurrendered = true
	c.mu.Unlock()
	if err := c.send(cmdBattleFleeF9, []byte{0x01}); err != nil {
		c.log.Errorf("[#%d] 回 0xF9 失败: %v", c.id, err)
	}
	c.log.Infof("[#%d] 战斗认输（0xF9）", c.id)
}

// handleBattleLeaveE5 处理 C→S 0xE5：离场四连。
//
// 结果码：样本①认输 0x81 02、样本②/③打完 0x81 01。
// **不在这里结算**：中途认输不发结算批；击杀结算由服务端判定怪血归零驱动，
// 客户端 0xDF 只是过程上报（逆向分析-67 §4）。
// 离场 0x7B 18 01 下发的是实时当前气血，别写死 58000。
func handleBattleLeaveE5(c *Conn, args []byte) {
	// 自动练功心跳：载荷只有 2 字节（F5 00，整帧 6 字节），与普通离场 0xE5
	// （6 字节载荷）靠长度区分。开关关闭时退回旧的离场行为。
	if isAutoPracticeE5(args) && cfg.AutoPracticeEnabled {
		handleAutoPractice(c, args)
		return
	}
	c.mu.Lock()
	// 幂等：血空时服务端已主动收尾过，客户端随后那次 0xE5 直接忽略。
	// 同一场四连/战败后续只走一次（进战时 battleLeaveDone 重置）。
	if c.battleLeaveDone {
		c.mu.Unlock()
		c.log.Debugf("[#%d] 重复 0xE5：本场离场已收尾，忽略", c.id)
		return
	}
	c.battleLeaveDone = true
	surrendered := c.battleSurrendered
	defeated := c.battleDefeated
	deathMap := c.battleMap
	if deathMap == 0 {
		deathMap = c.lastMap
	}
	deathX, deathY := c.lastX, c.lastY
	owner := c.account
	var name []byte
	birthMap := uint16(0)
	if c.charName != nil {
		name = append([]byte(nil), c.charName...)
	}
	if c.evState != nil {
		birthMap = uint16(c.evState.Attrs[attrBirthMap])
	}
	c.battleDefeated = false
	c.battleActive = false
	c.battleEnemyD5Pend = false
	c.battleRoster = nil
	c.battleMob = nil
	c.battleHP = nil // §28：本场气血随名册一起作废
	c.battleMaxHP = nil
	c.battleGridPool = nil
	c.battleGridMask = 0
	c.battleGridMaskSet = false
	c.battlePlayerGrid = [2]byte{}
	c.battlePlayerGridSet = false
	c.battleMotionSeq = 0
	c.battleEnemyHits = nil
	c.battleHitCursor = 0
	c.battleSettled = 0
	c.battleSettledEIDs = nil
	c.battleSurrendered = false
	c.battleTargetEid = 0
	c.battleFrom6F = false
	c.mu.Unlock()

	code := byte(0x01)
	if surrendered || defeated {
		code = 0x02
	}
	if err := c.send(cmdBattleResult81, []byte{code}); err != nil {
		c.log.Errorf("[#%d] 回 0x81 失败: %v", c.id, err)
	}
	if err := c.send(cmdAck82, buildStatus82(c.account, battleStatusNormal)); err != nil {
		c.log.Errorf("[#%d] 回 0x82(常态) 失败: %v", c.id, err)
	}
	if err := c.send(cmdBattleLeaveE6, buildBattleLeaveE6(c.account)); err != nil {
		c.log.Errorf("[#%d] 回 0xE6 失败: %v", c.id, err)
	}
	v := c.vSnapshot()
	if err := c.send(cmdAttr7B, buildAttrAck7B(AttrEntry{ID: AttrIDQi, Value: int64(v.Qi)})); err != nil {
		c.log.Errorf("[#%d] 离场下发 0x7B 气血失败: %v", c.id, err)
	}
	c.log.Infof("[#%d] 离开战斗：结果码 0x%02X，当前气血 %d（地图未变）", c.id, code, v.Qi)

	// 战败后续必须在离场四连**之后**：回城换图会重设 lastMap，掉骨要拿死亡地旧值。
	if defeated {
		c.runDefeatAftermath(deathMap, deathX, deathY, owner, name, birthMap)
	}
}
