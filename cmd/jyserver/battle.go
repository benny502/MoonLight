package main

// 战斗相关：攻击宣告、血量维护、命中/伤害、结算批编排。
//
// 定案机制见 docs/战斗机制.md；证据链见逆向分析-42/43/55/67/72/74。
//
//	· 伤害由服务端算、服务端扣、服务端推；客户端上行帧不含伤害值。
//	· C→S 0xD7（28B）是「谁用什么招打谁」的逐击招式上报，真服通常不回包；
//	  玩家与怪各发一路，只认 eid == 自己账号那一路的 type/招式编号。
//	· C→S 0xD8 / 0xDF 都是 14B 攻击/过程上报，[9:13] 是全局发包序号，不是伤害。
//	· S→C 0xD8 (9B) = <flag><eid><当前气血>；0xDC 开战值、0xD8 ack、离场 0x7B 0x18
//	  三点同值且随掉血递减，不是倒计时。血量帧次数与出手指次数不成 1:1。
//	· 结算点在服务端判定怪血归零，不依赖客户端 0xDF；0xDF 是逐次过程上报。
//	  每批固定顺序：0x7B(0x1B 内力) → 掉落四连 → 0xD8 清怪 → 0x7B 四属性。
//
// 结算统一走 settleBattleBatch()：清怪长帧与掉落只取本场 S→C 0xD5 名册，
// 不能用 0xDF 载荷里那套实体编号反查怪种。

import (
	"encoding/binary"
	"fmt"
	"strings"

	"jyserver/internal/jydata"
	"jyserver/internal/jyevents"
)

// C→S 战斗命令字。
const (
	cmdUnitStateD7  = 0xD7 // 招式/单位状态上报，真服通常不回包
	cmdCombatAckD8  = 0xD8 // 攻击/过程上报；S→C 同号帧携带当前气血
	cmdBattleInitDA = 0xDA // 进战斗：6 字节头 + N×10 字节（u32 eid + 6 字节附加）
	cmdKillReportDF = 0xDF // 攻击/过程上报，结算由服务端血量归零驱动
)

// 结算基准（文档 43 §十二）：基础实战 60，其余三项由实战派生。
const (
	baseCombatPerKill = 60   // 单杀基础实战（代码内固定，与怪物无关）
	killValPerKill    = 10   // 杀气 = 10 × 击杀数（本怪种实测值）
	rewardGateRatio   = 0.05 // 收益门槛：怪实战 / 玩家实战 低于此值 → 经验三件套归零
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
		c.log.Errorf("[#%d] 0xD7 长度异常 %d，忽略", c.id, len(args))
		return
	}
	eid := binary.LittleEndian.Uint32(args[0:4])

	// 自动练功面板的 0xD7 是 22B、type=0xA8（2026-12-16 真机日志：
	// `CF 07 00 00 A8 00 16 0E 00…`，[6:10] 是武学 ID 3606 而不是招式编号），
	// 私服要求 0xD7 元素数 > 30（载荷 > 26B）才处理，这帧直接忽略。
	// 这里显式挡掉，避免它污染 battleSkillNo/battleSkillType。
	if len(args) == 22 && args[4] == 0xA8 {
		c.log.Debugf("[#%d] 0xD7 22B 自动练功面板上报（type=A8 武学=%d），忽略",
			c.id, binary.LittleEndian.Uint32(args[6:10]))
		return
	}

	// 记录玩家自己这一路的当前招式（逆向分析-74 §8.6 定案）。
	// 0xD7 是「谁用什么招打谁」的上行帧：玩家和怪各发一路，客户端连怪的招也代报。
	// 只对 eid == 自己账号的那一路记 T/W，免得把怪的秦氏劍法当成玩家的基础武功。
	// 还原式：招式编号 = 武学ID×100 + 式序（800301=基本劍法8003第1式，801201=搏擊格鬥8012）。
	if eid == c.account && len(args) >= 10 {
		skillNo := binary.LittleEndian.Uint32(args[6:10])
		skillType := args[4]
		c.mu.Lock()
		c.battleSkillNo, c.battleSkillType = skillNo, skillType
		c.mu.Unlock()
		c.log.Debugf("[#%d] 0xD7 当前招式：编号=%d 武学=%d 式=%d type=%02X",
			c.id, skillNo, skillNo/100, skillNo%100, skillType)
	}

	c.mu.Lock()
	c1Path := len(c.battleGridPool) > 0
	c.mu.Unlock()
	if c1Path && eid == c.account {
		if err := c.send(cmdBattleFxEF, buildBattleFxEF(c.account, battleFxPlayerState)); err != nil {
			c.log.Errorf("[#%d] 回 0xEF 玩家状态失败: %v", c.id, err)
		}
	}
	if len(args) >= 27 {
		c.log.Debugf("[#%d] 0xD7 单位状态：eid=0x%08X 计数=%d 序号=%d（真服不回包）",
			c.id, eid,
			binary.LittleEndian.Uint32(args[15:19]),
			binary.LittleEndian.Uint32(args[23:27]))
	}
}

// combatAckSide 判定 C→S 0xD8 / 0xDF 这一击的受击方，两条命令同构、共用本判据。
//
// 14B 布局：<u32 攻击者eid密文><u8 动作标志><u32 被打者eid密文><u32 战斗序号><u8 校验>；
// 10B 布局：<u32 攻击者eid密文><u8 00><u32 战斗序号><u8 校验>（真服零回包）。
//
// args[0:4] 是**攻击者**、args[5:9] 是**被打者**（私服 DFD8.ecode 定案）。
// key = (userid+arandseed+0xA0DEF)%1000000 < 1e6 < 2^20，异或不动第 4 字节，
// 故 args[3] 直接等于攻击者 eid 的最高字节：
// 05（敌方 mob eid 段）→ 敌打我 → ack 写玩家 eid + 当前气血；
// 00（我方账号段）→ 我打敌 → 写敌人 eid + 敌人血量。
//
// 2026-11-30 22:18 真服击杀样本 + 10:11 / 11-29 三场共 5 场零例外；
// 2026-12-07 D8/DF 私服真帧双向解 eid 再次印证（见 battle_damage.go 注释）。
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

// handleAtkReportD8 处理 C→S 0xD8：攻击上报。
//
// 服务端按伤害模型算出扣血并回 9B 当前气血帧：
// 敌打我 → 玩家 eid + 玩家当前气血；我打敌 → 敌人 eid + 敌人当前气血。
// 这个 u32 不是倒计时，也不是累计伤害。
func handleAtkReportD8(c *Conn, args []byte) {
	switch combatAckSide(args) {
	case -1:
		c.log.Debugf("[#%d] 0xD8 %dB 上报（真服不回包）", c.id, len(args))
	case 1:
		// [5:9] 起每 4B 一个受击者密文（14B=1、18B=2、22B=3）。2026-12-07 21:31
		// 六怪场真帧证明它就是 0xDF 用的目标 eid 密文，可用 battleDecodeEID
		// 直接解出真目标（见下方函数注释）；群攻帧必须逐个处理，不能只取第 1 个。
		handles := parseAttackHandles(args)
		if len(handles) == 0 {
			c.log.Debugf("[#%d] 0xD8 我方攻击：无受击者句柄，忽略", c.id)
		} else {
			c.sendEnemyHitAcks(handles)
		}
	default:
		// 怪物打我：伤害同样由服务端算（文档 72 §3.3）。
		// MOB 表「不良少年」攻=2、玩家防=1 ⇒ 恒 1，与官服 32 次 −1 的实测完全一致。
		// 2026-12-17 起先判玩家闪避（有效机敏）；闪掉只回 0xEF Miss，不扣血也不发 0xD8。
		if !c.tryPlayerDodge() {
			c.sendCombatAck(c.mobHitDamage())
		}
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
// 2026-12-07 六怪战真帧补正：0xD8 的 [5:9] 句柄与 0xDF 的 args[0:4] 是同一份密文，
// 用 battleDecodeEID + 本场 arandseed 可直接解出目标 eid（见 enemyTargetFromD8HandleLocked）。
// 「按首次出现顺序轮转分配」只在 seed 未同步或解出的 eid 不在名册时兜底。
type enemyHitState struct {
	eid  uint32
	hits int
}

// enemyTargetFromD8HandleLocked 把 C→S 0xD8 的 [5:9] 受击者句柄解成名册 eid。
//
// 2026-12-07 21:31 六怪战真帧定案：
//
//	C→S 0xD8 8C B8 F4 05 15 75 C9 02 00 ...   → [5:9] = 0x05F4B88C
//	C→S 0xDF 8C B8 F4 05 15 75 C9 02 00 ...   → args[0:4] 与上面完全相同
//	解析出的目标 = 0x05F7FC8F，与清怪 0xD8 长帧里的 eid 一致。
//
// 也就是说 0xD8 的「句柄」并非无法映射的客户端本地编号，而是 0xDF 用的同一份
// 密文；用 battleDecodeEID + 本场 arandseed 就能直接得到正确 eid。
// 旧实现按「句柄首次出现顺序轮转分配 roster」只是兜底，同一句柄会被分到
// roster[0]，于是玩家打 A 怪、服务端扣 B 怪的血——正是本次用户实测的现象。
func (c *Conn) enemyTargetFromD8HandleLocked(handle uint32) (uint32, bool) {
	if !c.battleRandSeedSet {
		return 0, false
	}
	eid := battleDecodeEID(handle, int32(c.account), int32(c.battleRandSeed))
	for _, u := range c.battleRoster {
		if u.EID == eid {
			return eid, true
		}
	}
	return 0, false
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
// 这里累计受击次数只用于日志诊断；真实血量由本场 battleHP 维护，旧的固定击数模拟已删除。
func (c *Conn) sendEnemyHitAck(targetHandle uint32) {
	c.sendEnemyHitAcks([]uint32{targetHandle})
}

// resolvedEnemyHit 是一个 0xD8 受击者句柄解出的目标与累计击数。
type resolvedEnemyHit struct {
	handle uint32
	eid    uint32
	hits   int
}

// sendEnemyHitAcks 处理 C→S 0xD8「我方攻击」的全部受击者（单目标 1 个、群攻 2~3 个）。
//
// 2026-12-15 群攻修正：旧实现只解 args[5:9] 一个句柄，18B/22B 群攻帧里
// 其余目标被丢掉。现在逐个解句柄 → 一次出手统一扣血（内力/杀气只扣一份）→
// 逐个回 0xD8 血条 → 本击致死的目标按 eid 一次性结算。
func (c *Conn) sendEnemyHitAcks(handles []uint32) {
	if len(handles) == 0 {
		return
	}
	c.mu.Lock()
	if c.battleEnemyHits == nil {
		c.battleEnemyHits = make(map[uint32]enemyHitState)
	}
	eids := c.battleEnemyEidsLocked()
	if len(eids) == 0 {
		c.mu.Unlock()
		c.log.Debugf("[#%d] 0xD8 我方攻击：无敌人名册，跳过血条 ack", c.id)
		return
	}
	resolved := make([]resolvedEnemyHit, 0, len(handles))
	for _, targetHandle := range handles {
		st, ok := c.battleEnemyHits[targetHandle]
		if c.battleRandSeedSet {
			// 真帧已证明句柄 = 0xDF 的目标密文。seed 已同步时解出的目标必须在
			// 本场名册内；不在名册说明是空挥/重复上报/已结算单位，与 0xDF 路径
			// 一样直接忽略，绝不能轮转到别的敌人头上。
			eid, decoded := c.enemyTargetFromD8HandleLocked(targetHandle)
			if !decoded {
				c.log.Debugf("[#%d] 0xD8 我方攻击：句柄 0x%08X 解出的目标不在本场名册，忽略（不扣血）",
					c.id, targetHandle)
				continue
			}
			st.eid = eid // 即使之前误按轮转分配过，这里也纠正回正确目标
		} else if !ok {
			// 只有 seed 根本没同步（老包/截断）才退回轮转兜底。
			st = enemyHitState{eid: eids[c.battleHitCursor%len(eids)]}
			c.battleHitCursor++
		}
		st.hits++
		c.battleEnemyHits[targetHandle] = st
		resolved = append(resolved, resolvedEnemyHit{handle: targetHandle, eid: st.eid, hits: st.hits})
	}
	c.mu.Unlock()

	if len(resolved) == 0 {
		return
	}

	// 同一包内多个句柄若指向同一只怪，只扣一次血（保留首次出现顺序）。
	hitEIDs := make([]uint32, 0, len(resolved))
	seen := make(map[uint32]bool, len(resolved))
	for _, r := range resolved {
		if seen[r.eid] {
			continue
		}
		seen[r.eid] = true
		hitEIDs = append(hitEIDs, r.eid)
	}

	// 2026-12-04 统一口径：C→S 0xD8 与 0xDF 是**两条并列的攻击上报**（官服
	// kill_window_full.log：72 条 D8 / 13 条 DF，62 条 S→C 血条里 49 条紧跟 D8、
	// 12 条紧跟 DF），每条都该走同一套「命中 → 扣血 → 0xD8 广播」。
	// 旧实现这里用 enemyAckHPForHits（固定 100/0 按击数），而 0xDF 路径用差值型，
	// 同一场战斗两套血量口径，客户端血条自然对不上。
	results := c.applyBattleHits(hitEIDs)
	if len(results) > 0 && results[0].NoInner {
		// 空内力：私服在这里发 `0xEF <eid> 0x10` 并中断攻击（名门程序集.ecode:159）。
		// eid 取玩家自己 —— 这条帧在官服真帧里始终指向玩家/敌方单位，
		// 语义是「这个单位这一手打不出去了」，不是血条。
		if err := c.send(cmdBattleFxEF, buildBattleFxEF(c.account, battleFxEnemyState)); err != nil {
			c.log.Errorf("[#%d] 空内力回 0xEF 失败: %v", c.id, err)
		}
		return
	}
	resByEID := make(map[uint32]battleHitResult, len(hitEIDs))
	for i, eid := range hitEIDs {
		resByEID[eid] = results[i]
		c.flushBattleHitSideEffects(results[i])
	}

	var deadEIDs []uint32
	lastHP := int32(0)
	for _, r := range resolved {
		res := resByEID[r.eid]
		if !res.Hit {
			c.log.Debugf("[#%d] 0xD8 我方攻击：句柄 0x%08X → 敌人 eid=0x%08X 第 %d 击未命中，不回包",
				c.id, r.handle, r.eid, r.hits)
			continue
		}
		hp, maxHP, dead := res.HP, res.MaxHP, res.Dead
		lastHP = hp
		if err := c.send(cmdCombatAckD8, buildBattleHpAck(r.eid, hp)); err != nil {
			c.log.Errorf("[#%d] 回 0xD8 敌人血条失败: %v", c.id, err)
		}
		c.log.Debugf("[#%d] 0xD8 我方攻击：句柄 0x%08X → 敌人 eid=0x%08X 第 %d 击 → 血量 %d/%d",
			c.id, r.handle, r.eid, r.hits, hp, maxHP)
		if dead && !seenEID(deadEIDs, r.eid) {
			deadEIDs = append(deadEIDs, r.eid)
		}
	}
	if len(deadEIDs) > 0 {
		c.settleBattleBatchEIDs(deadEIDs)
		return
	}
	c.maybeSettleOnHPZero(int(lastHP))
}

// seenEID 判断 eid 是否已在列表里（小切片线性查找足够）。
func seenEID(list []uint32, eid uint32) bool {
	for _, e := range list {
		if e == eid {
			return true
		}
	}
	return false
}

// maybeSettleOnHPZero 在「这一击把敌人打到 0 血」时按开关补一次结算。
//
// 依据（文档 67 §4.2）：官服剧情战里怪被清零的那一毫秒，服务端**没有**等任何 0xDF
// 就直接发了 0x7B 收益（实战 +5 / 学点 +1 / 杀气 2）—— 结算点是「服务端判定怪死」，
// 客户端那 13 条 0xDF 只是一路上的过程上报。我们只在 C→S 0xDF 结算，
// 碰到这种「归零无 0xDF」的战斗就会一分收益都没有。
//
// 默认关（settle_on_hp_zero=false）：普通野怪战官服/私服都会在击杀后发 0xDF，
// 保持现有链路；打开后由本函数抢在 0xDF 前结算，随后到达的 0xDF 因为名册已被
// takeBattleBatch 消费掉，会命中 settleBattleBatch 的「已结算完」分支而不再重复发奖，
// 天然幂等（TestSettleIgnoresDFAfterRosterDone）。
func (c *Conn) maybeSettleOnHPZero(hp int) {
	if hp != 0 || !cfg.SettleOnHPZero {
		return
	}
	c.log.Infof("[#%d] 敌人血量归零 ⇒ 结算（settle_on_hp_zero，不等 0xDF）", c.id)
	c.settleBattleBatch(1, nil)
}

// mobHitDamage 怪物打玩家的一击伤害。
//
// 2026-12-08 15:10 用户定案：**结构改回私服**（`辅助.ecode:2022 怪打人`）。
//
//	人物防御力 = Σ(灯笼勾选武学.防/50×级数) + 总共防具强度×2 + 实战/1e7   （狂 ×0.8）
//	攻击力差值 = 怪攻击力 − 人物防御力
//	差值 ≤ 0 → 掉 1 血（不乘系数，对齐 辅助.ecode:2104）
//	否则     → 差值 × supp(怪实战/玩家实战) × mobHitScale
//
// 与旧式的关键差别：不再乘玩家血上限，所以「血越厚挨打越疼」的怪现象消失。
// mobHitScale 取私服原值 10（取 1 时低档怪攻 2~6 完全没威胁，见常量注释）。
// 过去按 damage_model 分流的 diff/classic/divide 三套已废弃，配置键仅保留兼容。
func (c *Conn) mobHitDamage() int {
	mobID := c.battleMobID()

	// 装配读存档，必须持 c.mu；调用方 handleAtkReportD8 未持锁。
	c.mu.Lock()
	defIn := privateDefInputLocked(c, setup.tables)
	c.mu.Unlock()

	// 当前气血的真值在 vitals（0x7B 18），vSnapshot 自己加锁。
	v := c.vSnapshot()
	curHP, maxHP := int32(v.Qi), int32(v.QiMax)
	mobAtk := mobAttack(setup.tables, mobID)
	mobCom := mobCombat(setup.tables, mobID)
	defPower := privateDefensePower(defIn)
	dmg := privateMobHitDamage(mobAtk, defPower, defIn.Combat, mobCom)
	c.log.Infof("[#%d] 怪打人：怪 %d 实战=%.0f 攻=%d 玩家实战=%.0f 人物防=%.2f(格挡武学%.2f×拆招倍率%.2f[拆招%.0f/基内%.0f]+防具%.0f×2+实战%.0f) → 伤害 %d (血 %d/%d)",
		c.id, mobID, mobCom, mobAtk, defIn.Combat, defPower,
		defIn.SkillDef, blockDefMultiplier(defIn.BlockLevel, defIn.BasicInner),
		defIn.BlockLevel, defIn.BasicInner, defIn.ArmorStr, defIn.Combat,
		dmg, curHP, maxHP)
	return int(dmg)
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
		c.log.Errorf("[#%d] 发 0xD8 ack 失败: %v", c.id, err)
	}
	// 血被打空 → 服务端主动收尾：打战败标记、血托到 1、发离场四连与战败后续。
	// 不再等客户端 0xE5：实测第一场血空后客户端一直不发，双方互等卡战斗（见 death.go）。
	if v.Qi <= 0 && c.battleActive {
		c.markBattleDefeat(v.Qi)
	}
}

// buildCombatAck 构造 9 字节战斗 ack：01 + u32(jyid) + u32(当前气血)。
//
// 结构（真值已脱敏）：1B 固定前缀 + u32 句柄 + u32 当前气血，均小端。
// 文档 55 §3.4：开战首帧的气血字段是上限 −1。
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
	oldRoster := len(c.battleRoster)
	c.mu.Unlock()
	c.log.Debugf("[#%d] 进战斗（0xDA 站位初始化分支）：%d 个敌人 eid=%v", c.id, len(eids), formatEIDs(eids))

	// 名册始终以客户端 0xDA 上报的场景怪 eid 为准（2026-12-15 定案，见日志 17:36/17:40）：
	//   E3 阶段预置的名单只是占位，画面里真正被打的是 0xDA 里的那一组 eid。
	//   · 17:36 动物图 4000：DA 报 7 只白羊，服务端只预置了 6 只 → 第 7 只不在名册、打不到；
	//   · 17:40 同图 4000：DA 报 6 只流氓(38124)，服务端预置的是 6 只白羊(40079) → 全都打不到。
	// 服务端磁盘上并不存在任何怪物分布表（原版是现场算的，见逆向分析 58/62），
	// 任何服务端猜测都会错；客户端 0xDA 报的就是真实场景怪，必须按它定稿。
	// 唯一例外在下面：eid 反查不到合法 mob 时不覆盖，保留 0xDB 的预置名册兜底。
	units := make([]battleUnit, 0, len(eids))
	for _, eid := range eids {
		if eid < cfg.EIDBase {
			continue
		}
		mob := eid % 100000
		if mob == 0 || setup.tables == nil || setup.tables.Mobs[mob] == nil {
			continue
		}
		units = append(units, battleUnit{EID: eid, Tag: battleTagEnemy, MobID: mob})
	}
	if len(units) > 0 {
		c.mu.Lock()
		c.battleRoster = units
		// 名册换了，eid→mob 映射也必须跟着换，否则掉落结算仍查到旧的怪。
		c.battleMob = make(map[uint32]uint32, len(units))
		for _, u := range units {
			c.battleMob[u.EID] = u.MobID
		}
		pending := c.battleEnemyD5Pend
		c.mu.Unlock()
		c.log.Infof("[#%d] 按 0xDA 场景怪 eid 定稿敌方名册：%d 只（替换 E3 预置的 %d 只）",
			c.id, len(units), oldRoster)

		// 真服 17:24:29.076 抓包定案（battle_keyframes.log #1284/#1285）：
		//   C→S E3 → 客户端补 D9/D2/DA/DB → S→C 两条 D5，
		//   敌方 D5 = 01 00 EF 75 F6 05 55 07，正是 DA 上报的场景怪 eid。
		// 即真服最终名册的唯一来源是 DA，D5 在 DA 之后才定稿。
		// Go 服此前只在内存里换名册、没把修正后的 D5 补发给客户端，
		// 画面停在 E3 时预置的占位怪上 → 客户端不认那只单位、不发 C→S D4 → 敌人不动。
		if err := c.send(cmdBattleRosterD5, buildBattleRoster(units)); err != nil {
			c.log.Errorf("[#%d] 补发 0xD5 敌方名单失败: %v", c.id, err)
		} else {
			c.mu.Lock()
			c.battleEnemyD5Pend = false
			c.mu.Unlock()
			if pending {
				c.log.Debugf("[#%d] 下发 0xD5 敌方名单（E3 时延后，此处按 0xDA 场景怪 eid 首次定稿）", c.id)
			} else {
				c.log.Debugf("[#%d] 补发 0xD5 敌方名单（与 0xDA 场景怪 eid 对齐）", c.id)
			}
		}
	}
}

// handleKillReportDF 处理 C→S 0xDF：**攻击结算请求**（不是击杀上报）。
//
// 帧布局与解密见 battle_damage.go 的 parseAttackDF / battleDecodeEID。
// 链路（单机版 0x457FD0 + 官服 kill_window 62 条 0xD8 交叉）：
//
//	0xDF → 判方向 → 解出目标 → 目标 HP -= damage → HP ≤ 0 置 0
//	      → 广播 0xD8(01|eid|hp) → 归零则清怪 + 结算
//
// ⚠️ §28 写的「广播 0xEF(<eid><hp>)」已被官服真帧推翻：0xEF 是 5B `<eid><1B>`，
// 值恒 10/16、不随气血变；气血广播一直是 0xD8（文档 70 §3.2/§3.3）。
//
// 【2026-12-07 方向定案】0xD8 与 0xDF 同构，args[0:4] 恒为**攻击者**、
// args[5:9] 恒为**被打者**（私服 DFD8.ecode 的「调试账号」/「被打账号」）。
// 旧实现不解方向、直接把 args[0:4] 当目标扣血，于是怪打人帧（args[0:4]=怪 eid、
// args[5:9]=玩家账号）被当成「我打怪」，怪每打玩家一次就给自己扣一次血 ——
// 正是用户实测「对着空地挥，怪却一个个死」。现在先按 args[3] 分方向：
// 0x00=我方攻击（敌人受击），0x05=敌方攻击（玩家受击，只扣玩家血）。
//
// 若解密失败（没有 arandseed，或包被截断），退回旧行为：只记录，
// 仅当 kill_report_types 显式配置时才按旧方式结算（A/B 对照用）。
func handleKillReportDF(c *Conn, args []byte) {
	typ, counter := parseDFMeta(args)

	// 方向优先于目标解密：args[3] 是攻击者 eid 密文的最高字节，key<1e6 不影响它。
	// 该判据与 0xD8 的 combatAckSide 同源，已由 9 条真帧零例外验证。
	if side := combatAckSide(args); side == 0 {
		if !c.tryPlayerDodge() {
			c.sendCombatAck(c.mobHitDamage())
		}
		return
	} else if side < 0 {
		c.log.Debugf("[#%d] 0xDF %dB 上报（真服不回包）", c.id, len(args))
		return
	}

	c.mu.Lock()
	seed, seedOK := c.battleRandSeed, c.battleRandSeedSet
	c.mu.Unlock()

	atk, ok := parseAttackDF(args, int32(c.account), seed)
	if !ok || !seedOK {
		eids := parseKillEIDs(args)
		c.log.Errorf("[#%d] 0xDF 无法解密（len=%d seed=%v 首字节=0x%02X 尾计数=%d）：只记录",
			c.id, len(args), seedOK, typ, counter)
		if len(eids) > 0 && killReportAllowed(typ) {
			c.settleBattleBatch(len(eids), eids)
		}
		return
	}

	// 我方攻击：被打者从 args[5:9] 起每 4B 一个（单目标 14B、群攻 18B/22B），
	// 全部必须在本场名册里。不在名册说明 seed 不同步/已结算/别的用途，逐个忽略。
	targets := atk.Targets
	if len(targets) == 0 {
		targets = []uint32{atk.Target}
	}
	valid := make([]uint32, 0, len(targets))
	seen := make(map[uint32]bool, len(targets))
	for _, eid := range targets {
		if seen[eid] {
			continue
		}
		seen[eid] = true
		if !c.battleUnitInRoster(eid) {
			c.log.Debugf("[#%d] 0xDF 我方攻击：目标 0x%08X 不在本场名册，忽略（攻击者 0x%08X type=0x%02X 计数=%d）",
				c.id, eid, atk.Attacker, atk.Type, atk.Tail)
			continue
		}
		valid = append(valid, eid)
	}
	if len(valid) == 0 {
		c.log.Debugf("[#%d] 0xDF 我方攻击：全部 %d 个目标都不在本场名册（攻击者 0x%08X type=0x%02X 计数=%d）：忽略",
			c.id, len(targets), atk.Attacker, atk.Type, atk.Tail)
		return
	}

	// 2026-12-15 群攻修正：18B/22B 帧里所有目标一起扣血（一次出手只扣一份
	// 内力/杀气），死亡目标按 eid 一次性结算，不再「一发只打一只」。
	results := c.applyBattleHits(valid)
	if len(results) > 0 && results[0].NoInner {
		// 空内力：私服发 `0xEF <eid> 0x10` 并中断这一击（名门程序集.ecode:159）。
		if err := c.send(cmdBattleFxEF, buildBattleFxEF(c.account, battleFxEnemyState)); err != nil {
			c.log.Errorf("[#%d] 空内力回 0xEF 失败: %v", c.id, err)
		}
		return
	}
	var deadEIDs []uint32
	for i, eid := range valid {
		res := results[i]
		c.flushBattleHitSideEffects(res)
		if !res.Hit {
			c.log.Debugf("[#%d] 0xDF 攻击 0x%08X：未命中（闪避/格挡，官服同样不回包）", c.id, eid)
			continue
		}
		hp, maxHP, dead := res.HP, res.MaxHP, res.Dead
		if dead {
			c.log.Debugf("[#%d] 0xDF 攻击 0x%08X：气血归零 → 死亡", c.id, eid)
			deadEIDs = append(deadEIDs, eid)
			continue
		}
		c.log.Debugf("[#%d] 0xDF 攻击 0x%08X：气血 %d/%d", c.id, eid, hp, maxHP)
		if cfg.BattleHpBroadcast {
			// 官服血条走 0xD8（`01|eid|hp`，9B），不是 0xEF —— 见 battle_damage.go
			// buildBattleHpAck 的注释与文档 70 §3.2（kill_window_full.log 62 条真帧）。
			if err := c.send(cmdCombatAckD8, buildBattleHpAck(eid, hp)); err != nil {
				c.log.Errorf("[#%d] 0xD8 血量广播失败: %v", c.id, err)
			} else {
				c.log.Debugf("[#%d] 0xD8 血量广播：eid=0x%08X hp=%d/%d", c.id, eid, hp, maxHP)
			}
		}
	}
	if len(deadEIDs) > 0 {
		// 死亡一律由「气血归零」触发（§23 定的原则），不再看任何包的类型；
		// 本击致死的全部目标一次性结算（群攻一次死 3 只 = 一批结算 3 只）。
		c.settleBattleBatchEIDs(deadEIDs)
	}
}

// battleUnitInRoster 判断 eid 是否还在本场名册里。
func (c *Conn) battleUnitInRoster(eid uint32) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, u := range c.battleRoster {
		if u.EID == eid {
			return true
		}
	}
	return false
}

// battleHitResult 是一次扣血的完整结果。
//
// 为什么要返回结构体而不是多加几个返回值：这一击除了血量，还可能扣内力/杀气
// （特技）、暴击、以及「内力不足被中断」。这些副作用都要在**释放 c.mu 之后**
// 才能落库（saveVitals/saveAttr 内部会自己加锁）和回包（0x7B / 0xEF），
// 所以必须把结果带出锁外。
type battleHitResult struct {
	HP, MaxHP int32
	Dead      bool // 这一击**导致**死亡（尸体再挨打是 Dead=false）
	Hit       bool // 命中（玩家打怪恒 true；怪打玩家的闪避走 tryPlayerDodge）
	Special   bool // 走的是特技链路
	Crit      bool // 暴击触发
	NoInner   bool // 内力不足，攻击被中断，未扣血

	NeiSpent      int    // 本次实际扣掉的内力
	KillSpent     int    // 本次实际扣掉的杀气
	KillValue     int    // 扣完之后的杀气值（KillSpent>0 时才有效）
	Vitals        vitals // 扣完之后的状态（NoInner 时是原值）
	VitalsChanged bool
}

// applyBattleHit 对名册内的一个单位扣一次血。
//
// 返回 (剩余气血, 最大气血, 是否死亡, 是否命中)。不在名册里的 eid 一律忽略 ——
// 这样重复上报或已结算的怪不会被二次扣血/二次结算。
//
// 命中/伤害都由服务端算（文档 72）：客户端只上报「什么时刻对谁放了哪一手」，
// 载荷里没有伤害值（args[9:13] 经实测是客户端本地时钟，见 battle_damage.go 顶部）。
//
// 这是给测试用的薄包装；生产链路走 applyBattleHitEx 以便处理扣内/回包。
func (c *Conn) applyBattleHit(eid uint32) (hp, maxHP int32, dead, hit bool) {
	r := c.applyBattleHitEx(eid)
	return r.HP, r.MaxHP, r.Dead, r.Hit
}

// applyBattleHitEx 是 applyBattleHit 的完整版：多带出特技/暴击/扣内结果。
func (c *Conn) applyBattleHitEx(eid uint32) battleHitResult {
	rs := c.applyBattleHits([]uint32{eid})
	if len(rs) == 0 {
		return battleHitResult{}
	}
	return rs[0]
}

// applyBattleHits 对一次出手的全部目标扣血（单目标时就是 applyBattleHitEx）。
//
// 2026-12-15 群攻修正：0xDF/0xD8 的 18B/22B 帧带 2~3 个目标密文，私服
// DFD8.ecode 在目标循环外只调一次「战斗扣内」，循环内逐个查名册扣血。
// 所以这里：
//   - 招式/攻击力/空内力判定只算一次；
//   - 每个目标各自按自己的怪防/实战算伤害、各自扣血；
//   - 内力/杀气同一次出手只扣一份（群攻打 3 只不扣 3 份）；
//   - 返回与 eids 一一对应，不在名册的 eid 返回零值。
//
// 已归零的怪不再触发第二次结算。
//
// 2026-12-07 21:05 六怪战实测：客户端在 0x05F675EF / 0x05F7FC8F 死后仍继续
// 上报 0xD8/0xDF，hp 已是 0 ⇒ 每击都返回 dead=true ⇒ settleBattleBatch(1)
// 从名册**头部**取下一只（takeBattleBatch 按 battleSettled 顺序，不认 eid），
// 结果只打死 2 只却把 6 只全结算了，实战 600→4800。
// 这里 dead 语义改为「这一击**导致**死亡」：尸体再挨打仍算命中（照常回 hp=0
// 让客户端血条不脱节），但 dead=false 不再结算。
func (c *Conn) applyBattleHits(eids []uint32) []battleHitResult {
	out := make([]battleHitResult, len(eids))
	if len(eids) == 0 {
		return out
	}
	c.mu.Lock()
	defer c.mu.Unlock()

	inRoster := make([]bool, len(eids))
	any := false
	for i, eid := range eids {
		for _, u := range c.battleRoster {
			if u.EID == eid {
				inRoster[i] = true
				any = true
				break
			}
		}
	}
	if !any {
		return out
	}

	if c.battleHP == nil {
		c.battleHP = make(map[uint32]int32, len(c.battleRoster))
	}
	if c.battleMaxHP == nil {
		c.battleMaxHP = make(map[uint32]int32, len(c.battleRoster))
	}

	// 先把精气神快照取出来：vitalsLocked 会顺手把 evState 补成非 nil，
	// 后面读 c.evState.Skills / Attrs 才不会空指针（老存档/测试里 evState 可能是 nil）。
	curVitals := c.vitalsLocked()

	skillID := privateUseSkillLocked(c)
	sk := skillTableEntry(skillID)
	skillLevel := float64(c.evState.Skills[int(skillID)])
	special := isSpecialSkill(c.battleSkillType, sk)

	// 攻击力基准：普攻用当前招式，特技固定用「已学基础武功里等级最高那门」。
	// 两条链路共用同一个 P 是「特技恒高于普攻」的结构性前提（见
	// privateSkillBaseInputLocked）：武学攻列里基本武功 200 是全局最高，
	// 若特技跟着门派武学的低攻列算 P，换招就等于自废武功。
	atkIn := privateAttackInputLocked(c, setup.tables)
	if special {
		atkIn = privateSkillBaseInputLocked(c, setup.tables)
	}
	power := privateAttackPower(atkIn)

	// 空内力不能放非基础武功（私服 名门程序集.ecode:159 战斗扣内）：
	// 内力为 0 却用类型 1/2 的武学 ⇒ 中断这一击，由调用方回 0xEF <eid> 0x10。
	neiCost, killCost := skillInnerCost(sk)
	if special && neiCost > 0 && curVitals.Nei <= 0 {
		c.log.Infof("[#%d] 空内力：内力 0 却用武学 %d(type=%02X) 攻击 → 中断",
			c.id, skillID, c.battleSkillType)
		for i := range out {
			if inRoster[i] {
				out[i].Special = special
				out[i].NoInner = true
				out[i].Hit = false
			}
		}
		return out
	}

	paid := false
	for i, eid := range eids {
		if !inRoster[i] {
			continue
		}
		// 最大气血只在首次出场时算一次。若错拿 battleHP 当上限，
		// 会出现「越打越难死」：第 2 下的上限变成第 1 下的剩余血量。
		maxHP := c.battleMaxHP[eid]
		if maxHP <= 0 {
			maxHP = mobMaxHP(setup.tables, c.battleMob[eid])
			c.battleMaxHP[eid] = maxHP
		}
		hp, seen := c.battleHP[eid]
		if !seen {
			hp = maxHP // 首次出场视为满血
		}
		if seen && hp <= 0 {
			out[i] = battleHitResult{HP: 0, MaxHP: maxHP, Dead: false, Hit: true}
			continue
		}

		// 伤害计算。2026-12-07 用户定案：**不做闪避判定，全部按命中**。
		// 依据：私服源码 辅助.ecode「战斗打怪去血计算」(1538) 的 PVE 分支里根本没有
		// 闪避 roll —— 人物攻击力 − 怪防 直接返回；闪避只存在于 PVP「PK扣血计算」(1830)，
		// 用的是被PK者.闪避（心法查表 /250 × 心法级数）。既然没有可行的 PVE 闪避算法，
		// 宁可全按命中，也不保留一个固定 62% 的假 roll。
		// 保留 battleHitRoll 函数供以后接到别处；主链路不再调用，旧命中率配置已删除。
		//
		// 2026-12-08：玩家打怪统一改成**绝对伤害**模型（不再乘怪血），普攻与特技
		// 只差「招式威力倍率」—— 普攻 0.44（见 basicAtkScale），特技 W×gL×gC
		// （见 skill_formula.go）。旧的 damage_model 三选一已废弃，配置键仅兼容保留。
		mobID := c.battleMob[eid]
		mobDef := mobDefense(setup.tables, mobID)
		mobCom := mobCombat(setup.tables, mobID)

		res := battleHitResult{Special: special, Vitals: curVitals}
		var dmg int32
		if special {
			dmg = skillDamage(power, sk, skillLevel, atkIn.Combat, mobDef, atkIn.Combat, mobCom)
			dmg, res.Crit = rollSkillCrit(dmg, atkIn.Crit)
		} else {
			dmg = privateMobDamage(power, mobDef, atkIn.Combat, mobCom)
		}

		c.log.Infof("[#%d] %s打怪：怪 %d 实战=%.0f 招式=%d(type=%02X) 武学%d/%.0f级 基准武功%d/%.0f级 心法%d/%.0f级 武器强度%.0f 玩家实战%.0f → 攻击 %.2f − 防 %d → 伤害 %d%s (剩余血 %d)",
			c.id, map[bool]string{true: "特技", false: "普攻"}[special],
			mobID, mobCom, c.battleSkillNo, c.battleSkillType,
			skillID, skillLevel, atkIn.SkillID, atkIn.SkillLevel,
			privateEquipSkillLocked(c, setup.tables, "心"), atkIn.HeartLevel,
			atkIn.WeaponStr, atkIn.Combat, power, mobDef, dmg,
			map[bool]string{true: " 暴击×2", false: ""}[res.Crit], hp)

		// 扣内力 / 杀气：特技每击都要付，普攻不付；群攻一次出手只付一份。
		if special && !paid && (neiCost > 0 || killCost > 0) {
			v := curVitals
			before := v.Nei
			v.Nei -= neiCost
			if v.Nei < 0 {
				v.Nei = 0
			}
			res.NeiSpent = before - v.Nei
			v.clamp()
			c.storeVitalsLocked(v)
			curVitals = v
			res.Vitals = v
			res.VitalsChanged = true

			if killCost > 0 {
				if a := c.evState.Attrs; a != nil {
					before := a["杀气"]
					a["杀气"] = before - killCost
					res.KillSpent = before - a["杀气"]
					res.KillValue = a["杀气"]
				}
			}
			paid = true
		}

		hp -= dmg
		if hp < 0 {
			hp = 0
		}
		c.battleHP[eid] = hp
		res.HP, res.MaxHP, res.Hit = hp, maxHP, true
		res.Dead = hp <= 0
		out[i] = res
	}
	return out
}

// skillTableEntry 取武学系数表里的一门武学，取不到返回 nil（公式按「无武学」处理）。
//
// 注意别和 learn.go 的 skillCoefOf 搞混：那个返回的是**升级所需熟练度系数**
// （武学系数.csv 的「熟练度」列），与伤害无关。
func skillTableEntry(id uint32) *jydata.SkillCoef {
	if setup.tables == nil || id == 0 {
		return nil
	}
	if sk, ok := setup.tables.Skill(id); ok {
		return sk
	}
	return nil
}

// flushBattleHitSideEffects 把这一击的副作用落库并推给客户端。
//
// **必须在 applyBattleHitEx 返回之后调用**（也就是 c.mu 已释放）：
// saveVitals / saveAttr 内部会自己拿 c.mu，在锁内调用会死锁。
//
// 内力用**单属性 0x7B（id=0x1B）**下发，与结算路径（settleBattleBatch 的
// 「0x7B(0x1B 当前内力)」）同一帧形，而不是 sendVitals 的 4 属性整帧 ——
// 官服/本服都只在内力变化时推这一条，多推整帧容易把客户端战斗状态机推乱
// （2026-11-30 曾因每次 0xD7 多发一条血条踩过这个坑）。
// 杀气不在这里推：它本来就在结算的「0x7B 四属性」里一起下发。
func (c *Conn) flushBattleHitSideEffects(res battleHitResult) {
	if res.KillSpent > 0 {
		c.saveAttr("杀气", res.KillValue)
	}
	if !res.VitalsChanged {
		return
	}
	c.saveVitals(res.Vitals)
	if err := c.send(cmdAttr7B, buildAttrAck7B(AttrEntry{ID: AttrIDNei, Value: int64(res.Vitals.Nei)})); err != nil {
		c.log.Errorf("[#%d] 特技扣内后下发 0x7B 内力失败: %v", c.id, err)
		return
	}
	c.log.Debugf("[#%d] 特技扣内：内力 −%d → %d/%d，杀气 −%d → %d",
		c.id, res.NeiSpent, res.Vitals.Nei, res.Vitals.NeiMax, res.KillSpent, res.KillValue)
}

// killReportAllowed 判断 0xDF 的 type 是否代表「击杀上报」。
//
// 【2026-12-03 18:10 单机版反汇编定案】args[4] **不是 type，是「击中数量」的密文**：
//
//	0x47EAEC = "[IN:0xDf],开始播放武功光影,攻击者[%d],击中数量[%u]"
//	0x47EB30 = "[IN:0xD8],结束播放武功光影,攻击者[%d],击中数量[%u]"
//
// 所以 0xDF/0xD8 是一对「攻击动画开始/结束」帧，**语义上根本不是击杀**。
// 以前把 0x13/0x17 当击杀 type 也是误读 —— 那是命中数的密文恰好等于 19/23。
// 默认白名单为空：0xDF 只解析、记录、不结算；真要 A/B 对照再用
// kill_report_types 显式打开。击杀应改由「血量归零」触发（§23）。
func killReportAllowed(typ byte) bool {
	for _, t := range cfg.KillReportTypes {
		if t == typ {
			return true
		}
	}
	return false
}

func formatKillTypes() string {
	if len(cfg.KillReportTypes) == 0 {
		return "(空)"
	}
	parts := make([]string, 0, len(cfg.KillReportTypes))
	for _, t := range cfg.KillReportTypes {
		parts = append(parts, fmt.Sprintf("0x%02X", t))
	}
	return strings.Join(parts, ",")
}

// parseDFMeta 取 0xDF 的两个旁证字段，**不参与判定**，只为日志留痕。
//
// 结构（与 parseKillEIDs 同一套，文档 55 §6）：<u32 攻击者><u8 标志><N×u32><u32 计数><u8 尾>。
// 官方剧情战那 13 条是 type=0x0C、计数 158→579 单调递增；私服击杀样本是 0x13(1 只)/0x17(3 只)、
// 计数 23/92。type 到底是不是「上报类型」还没定案，所以这里只打日志、不做过滤——
// 先靠它攒够对照样本再决定要不要按 type 分流（文档 67 §4.2）。
func parseDFMeta(args []byte) (typ byte, counter uint32) {
	if len(args) < 10 {
		return 0, 0
	}
	typ = args[4]
	counter = binary.LittleEndian.Uint32(args[len(args)-5:])
	return typ, counter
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
		// ⚠️ 文档 67 §4.2：名册**已结算完**（本场怪已清完）时绝不能回落到 0xDF 载荷里的 eid。
		// 官服那条 0xDF 是「1 个目标 + 单调递增计数」的过程上报，13 条全是同一只怪
		// （22:00:15 → 22:01:47，血量归零前 3.7s 为止），其 u32 根本不是名册 eid。
		// 回落会用脏 eid 再结算一遍：多发 0xD8 清怪帧、多给杀气/掉落。
		// fallbackEids 只服务「本场压根没有 0xD5 名册」的旧 0xDA 站位分支。
		if n := c.battleRosterCount(); n > 0 {
			c.log.Infof("[#%d] 本场名册 %d 只已全部结算，忽略多余 0xDF（不重复发收益/掉落）", c.id, n)
			return
		}
		eids = fallbackEids
	}
	c.settleBattleWithEIDs(eids)
}

// settleBattleBatchEIDs 按明确的死亡 eid 结算一批（群攻/乱序击杀）。
//
// 群攻一次 0xDF 能打死 2~3 只，死亡顺序不一定等于名册顺序；按 eid 结算才能
// 让清怪长帧与掉落对上真正死掉的那几只（takeBattleBatchByEIDs）。
func (c *Conn) settleBattleBatchEIDs(eids []uint32) {
	batch := c.takeBattleBatchByEIDs(eids)
	if len(batch) == 0 {
		if n := c.battleRosterCount(); n > 0 {
			c.log.Infof("[#%d] 本场名册 %d 只已全部结算，忽略多余结算（不重复发收益/掉落）", c.id, n)
			return
		}
		batch = eids // 无 0xD5 名册的旧分支
	}
	c.settleBattleWithEIDs(batch)
}

// settleBattleWithEIDs 是结算批的公共体：入参是本批确认死亡的 eid 列表。
func (c *Conn) settleBattleWithEIDs(eids []uint32) {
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
		c.log.Errorf("[#%d] 结算下发 0x7B 内力失败: %v", c.id, err)
	}

	// ② 掉落四连（drop.go 现有实现实测逐字段吻合，直接复用）
	c.dropForKills(eids)

	// ③ 多目标清怪 ack：01 + N×(eid + 4 字节 0)
	if err := c.send(cmdCombatAckD8, buildMultiTargetAck(eids)); err != nil {
		c.log.Errorf("[#%d] 0xDF 回 0xD8 失败: %v", c.id, err)
	}

	// ④ 结算四属性（24B 0x7B）
	c.settleKills(n)
}

// settleKills 按击杀数结算四属性并下发 24 字节 0x7B。
//
// 公式（文档 43 §二 / §十二，20 次结算零例外）：
//
//	实战 = 60 × 打点倍数 × 击杀数      （受收益门槛控制，可能为 0）
//	学点 = 实战 / 2                   （到 65200 后不再获得）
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
	studyGained := addStudyPoints(c.evState.Attrs, study)
	c.evState.Attrs["杀气"] += killVal
	c.evState.Attrs["金钱"] = c.moneyNow
	cur := map[string]int{
		"实战经验":          c.evState.Attrs["实战经验"],
		attrStudyPoints: c.evState.Attrs[attrStudyPoints],
		"杀气":            c.evState.Attrs["杀气"],
		"金钱":            c.moneyNow,
	}
	c.mu.Unlock()
	c.saveAttrs(cur)

	if err := c.sendAttrRefresh(cur); err != nil {
		c.log.Errorf("[#%d] 结算下发 0x7B 失败: %v", c.id, err)
	}

	// 杀怪不扣「精」：官服/正统怀旧服中，打怪本身不消耗精力。
	// 精只用于消点、读书识字、部分生活技能；出招消耗的是内力（见文档 72 §18）。
	// 此前 JingPerKill=5 是 Go 服自造规则，2026-12-04 按用户要求删除。
	c.log.Infof("[#%d] 结算 %d 只：实战+%d 学点+%d 金钱+%d 杀气+%d（当前 实战%d 学点%d 杀气%d 金钱%d）",
		c.id, kills, combat, studyGained, money, killVal,
		cur["实战经验"], cur[attrStudyPoints], cur["杀气"], cur["金钱"])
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
// 比值过低时三项同时归零，杀气不受影响。观测边界为 0.0041 为零、0.682 为满额，
// 中间未定，固定取 rewardGateRatio = 0.05（不再作为配置项）。
//
// 拿不到怪实战（名册/怪表都没命中）或玩家实战为 0（新号）时一律放行，
// 避免把「数据表缺失」变成「永远没收益」。
func (c *Conn) rewardGateOpen(playerCombat int) bool {
	mobCombat := 0
	if setup.tables != nil {
		if m := setup.tables.Mobs[c.battleMobID()]; m != nil {
			mobCombat = int(m.Combat)
		}
	}
	if mobCombat <= 0 || playerCombat <= 0 {
		return true
	}
	return float64(mobCombat)/float64(playerCombat) >= rewardGateRatio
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
