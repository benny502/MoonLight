package main

import (
	"encoding/binary"
	"math/rand"

	"jyserver/internal/jydata"
)

// 伤害 / 扣血 / 死亡判定 —— 文档 55 §28 的反汇编结论 + 文档 70 §3 的官服真帧。
//
// 【为什么需要这一层】
// §23 把 0xDF 从「击杀上报」纠正为「攻击结算请求」后，Go 服就没有任何触发
// 死亡的路径了：怪永远打不死。§28 读通了单机版 0x457FD0 → 0x456FB0 的整条链：
//
//	0xDF  →  解密目标  →  ProcessAttack
//	      →  damage = CalculateDamage(...)  →  目标 HP(+0x144) -= damage
//	      →  HP ≤ 0 置 0  →  广播 0xD8(01|eid|hp)  →  清怪 + 结算
//
// 官方样本（kill_window_full.log 22:00:10–22:01:50，83 条 C→S 14B 攻击帧 / 62 条 S→C 0xD8）
// 证明这条链的服务端侧确实是「算伤害 + 维护气血 + 广播 0xD8」。
//
// 【⚠️ 2026-12-03 19:20 第三次修正：§30 的「累计伤害」是误读】
//
// §30 曾把 `args[9:13]` 单调递增（158→175→…→579）当作「客户端算好的累计伤害」，
// 由此推出「服务端不必复现公式」。把整场 83 帧连起来看就露馅了：
//
//	· 0xD8 与 0xDF 的 args[9:13] 落在**同一条序列**上（144→…→592，82/82 单调）；
//	· 它与时间强线性：斜率 4.79 tick/s，R²=0.9943；
//	· 我方打怪、怪打我，用的是**同一个计数器** —— 累计伤害不可能跨阵营共用。
//
// 所以 args[9:13] 是**客户端本地时钟**（约 4.5 tick/s），随攻击一起上报，供服务端做时序校验，
// 不是伤害值。客户端只报「我在什么时刻、对谁、放了哪一手」（type），**不报伤害**。
//
// 这与另外两个独立来源一致：
//   · 单机版反汇编：0x4561B0 CalculateDamage 在**服务端**算；
//   · MOB 表自带 攻/防/回避/命中/聚气速度 —— 原版服务端就是拿它算的。
//
// 故本节按「服务端算伤害 + 判命中」实现；伤害模型写死在 battle_formula.go / skill_formula.go。

const (
	// 0xDF 的两个解密常量（单机版 0x457FD0 / 0x45806A 反汇编）。
	//
	//	攻击者/被击中者 eid：cipher ^ ((userid + arandseed + 0xA0DEF) % 1000000)
	//	命中数量：          cipher ^ ((userid + arandseed + 0x30)    % 50)
	dfEIDKeyAdd uint32 = 0xA0DEF
	dfEIDKeyMod uint32 = 1000000
	dfHitKeyAdd uint32 = 0x30
	dfHitKeyMod uint32 = 50

	// 命中数上限：真服群攻最多同时打 6~8 只，超过即认为解密失败。
	dfMaxHits = 16
)

// battleDecodeEID 解出 0xDF 载荷里的一个 eid。
//
// 原版是 `lea eax,[eax+edx+0xA0DEF] / xor edx,edx / div 0xF4240`（**无符号除**），
// 故这里按 uint32 相加取模，溢出回绕与原版一致。
func battleDecodeEID(cipher uint32, userID, aRandSeed int32) uint32 {
	sum := uint32(userID) + uint32(aRandSeed) + dfEIDKeyAdd
	return cipher ^ (sum % dfEIDKeyMod)
}

// battleDecodeHits 解出「命中数量」。原版 `lea eax,[eax+ecx+0x30] / div 0x32`。
func battleDecodeHits(cipher byte, userID, aRandSeed int32) int {
	sum := uint32(userID) + uint32(aRandSeed) + dfHitKeyAdd
	return int(cipher ^ byte(sum%dfHitKeyMod))
}

// attackDF 是 0xDF 解析后的结果。
//
// 【2026-12-07 定案：方向字段语义】私服 DFD8.ecode 逐行 + 官服/私服真帧双向验证：
//
//	args[0:4] = 攻击者 eid 密文（私服变量「调试账号」）
//	args[4]   = 明文 type
//	args[5:9] = 被打者 eid 密文（私服变量「被打账号」），也是第 1 个目标；
//	            群攻帧从 [5:9] 起每 4B 一个目标（18B=2 只、22B=3 只），
//	            末尾 5B 才是计数+校验（单目标 14B 时 [9:13] 就是计数）
//	args[9:13] = 全局发包序号（明文，单调递增，不是伤害）
//
// 私服判据：四字节十六转十(调试账号) == 玩家账号 ⇒ 人打怪（目标从 [5:9] 起）；
//
//	否则 被打账号 == 玩家账号 ⇒ 怪打人（玩家掉血，怪物绝不能扣血）。
//
// 历史误判：2026-12-03 把 args[0:4] 当「目标」、args[5:9] 当「攻击者/特效」，
// 是因为官服真帧 `3C 8C FA 05 | 45 | A5 74 0D 00` 里 args[0:4] 恰好解出怪 eid
// 0x05F675EF —— 那其实是**怪打人帧的攻击者**，不是目标。
// 该帧 args[5:9] 解出 0x00018D76 才是玩家账号，双向密钥自洽，方向判据零例外。
type attackDF struct {
	Attacker uint32   // 攻击者 eid（args[0:4] 解密）
	Target   uint32   // 第 1 个被打者 eid（= Targets[0]，保留给单目标调用方）
	Targets  []uint32 // 全部被打者 eid（群攻 18B=2 只、22B=3 只，从 args[5:9] 起每 4B 一个）
	Type     byte     // 明文的攻击类型
	Tail     uint32   // 尾部计数（明文，单调递增）
}

// parseAttackHandles 取 0xDF / 0xD8 载荷里全部被打者的**密文**（未解密）。
//
// 布局：<u32 攻击者><u8 type><N×u32 被打者密文><u32 计数><u8 校验>，
// 故 N = (len-10)/4：14B→1、18B→2、22B→3。私服 DFD8.ecode 的
// `被攻击到怪个数 = (包长-14)/4`（含 4B 帧头）与之一致。
// 2026-12-15 13:40 群攻真帧（18B/22B）逐只解密验证：
//
//	18B: A4 54 0A 00 4C | 42 1E FC 05 | C2 F5 F5 05 | 79 05 00 00 | 61
//	     → 目标 0x05F7FC8F、0x05FE170F（同一把 key，均在本场 D5 名册）
//	22B: A4 54 0A 00 4D | E2 61 F2 05 | 02 EB F0 05 | C2 F5 F5 05 | 8C 05 00 00 | 0A
//	     → 目标 0x05F9832F、0x05FB09CF、0x05FE170F
func parseAttackHandles(args []byte) []uint32 {
	if len(args) < 14 {
		return nil
	}
	n := (len(args) - 10) / 4
	if n < 1 {
		n = 1
	}
	if n > dfMaxHits {
		n = dfMaxHits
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

// parseAttackDF 解析 C→S 0xDF 的命中帧（单目标 14B，群攻 18B/22B/…），
// 按方向拆出攻击者与全部被打者。
//
// 原实现只读 args[0:4] 当 Target，导致怪打人帧（args[0:4]=怪 eid、args[5:9]=玩家账号）
// 被误判成「人打怪」，怪每打玩家一次就给自己扣一次血 —— 用户实测「对着空地挥，
// 怪却一个个死」。改由 handleKillReportDF 先判方向再决定扣谁的血。
//
// 2026-12-15 群攻修正：旧实现只解 args[5:9] 一个目标，18B/22B 群攻帧里其余
// 被打者密文被直接丢掉，表现为「群攻时怪还是一只一只掉血/结算」。
func parseAttackDF(args []byte, userID, aRandSeed int32) (attackDF, bool) {
	var a attackDF
	if len(args) < 14 {
		return a, false
	}
	a.Attacker = battleDecodeEID(binary.LittleEndian.Uint32(args[0:4]), userID, aRandSeed)
	a.Type = args[4]
	handles := parseAttackHandles(args)
	a.Targets = make([]uint32, 0, len(handles))
	for _, h := range handles {
		a.Targets = append(a.Targets, battleDecodeEID(h, userID, aRandSeed))
	}
	if len(a.Targets) > 0 {
		a.Target = a.Targets[0]
	}
	a.Tail = binary.LittleEndian.Uint32(args[len(args)-5:])
	return a, true
}

// mobMaxHP 取怪物最大气血；MOB 表缺失或填 0 时给一个能跑通的兜底值。
func mobMaxHP(t *jydata.Tables, mobID uint32) int32 {
	const fallback = 100
	if t == nil {
		return fallback
	}
	m := t.Mobs[mobID]
	if m == nil || m.HP == 0 {
		return fallback
	}
	return int32(m.HP)
}

// battleDamageDiff 差值型伤害：`max(攻 − 防, 1)`，再叠 0 ~ +jitter% 的**正向**浮动。
//
// 【为什么是差值型而不是比率型】官服 kill_window_full.log 里我方每击只掉 **1 点**，
// 而 MOB 表「不良少年」攻=2 —— 比率型（攻/防×基准）在防御远大于攻击时会掉到 0，
// 差值型则会稳定钳在下限 1，与观测一致。
//
// 【为什么浮动只加不减】实测两组数据必须同时成立：
//
//	玩家打怪（攻14 防2）：基准 12，实际取值 12/14/15/10 —— 有高于 12 的，没有低于 12 的主流值；
//	怪打玩家（攻 2 防1）：基准 1，32 次**全部恰好 1**，一次都没到 2。
//
// 若做 ±10% 双向浮动，第一组会算出 10..13（永远到不了 15），第二组会算出 1..2（不可能恒 1）。
// 改成「基准 + [0, 基准×25%] 的正向浮动」后两组同时命中：
// 12 + 0..3 = 12..15；1 + 0..0 = 1。
// （10 和 2/3/4 那几个离群值是格挡减伤档，属另一条判定，不在本函数里。）
func battleDamageDiff(atk, def int32, jitterPct int) int32 {
	base := atk - def
	if base < 1 {
		base = 1 // 下限 1：命中就至少扣 1，否则「打不死」
	}
	if jitterPct > 0 {
		if jitterPct > 100 {
			jitterPct = 100
		}
		span := int(base) * jitterPct / 100 // 正向上限，基准 1 时为 0 ⇒ 恒定 1
		base += int32(rand.Intn(span + 1))
	}
	return base
}

// battleHitRoll 命中判定。ratePct 为命中率百分比；<=0 或 >=100 视为必中。
//
// ⚠️ 主链路不调用：它原本是按固定命中率掷值的旧实现。2026-12-07 用户定案
// 曾「不做闪避，全部按命中」；2026-12-17 起 PVE 闪避改由 tryPlayerDodge
// 按有效机敏判定（见下方），本函数只留作通用百分比 roll 备用。
func battleHitRoll(ratePct int) bool {
	if ratePct <= 0 || ratePct >= 100 {
		return true
	}
	return rand.Intn(100) < ratePct
}

// 玩家闪避判定（2026-12-17 用户定案：PVE 闪避上线）。
//
// 官服说明给出的定量入口只有两条：
//   - 机敏越高，战斗中被攻击时回避成功率越高；
//   - 闪躲纵跃（8013）每 10 级 +1 机敏。
//
// 因此闪避只认「有效机敏」这一个轴：闪躲纵跃通过每 10 级 +1 机敏
// 间接生效，不在公式里再单独加等级项，避免双重计数。
// 有效机敏 = 账本机敏（建角 + 装备）+ skillGrowthBonus（见 attr_growth.go）。
//
// 公式是工程拟合（L0，不是官服真帧定量）：每点有效机敏 +0.4% 闪避，
// 上限 40%。新建角机敏约 18 → 7%；闪躲纵跃 150 级再 +15 → 典型区间 20%~30%。
// 只作用于「怪打玩家」；玩家打怪保持必中（MOB 表回避/命中全表恒 100/1000，
// 没有可用的怪物回避数据）。
const (
	battleDodgePerAgiFactor = 4  // 有效机敏 × 4 / 10 = 0.4% / 点（整数运算）
	battleDodgeCapPct       = 40 // 闪避率上限（%）
)

// battleDodgeRollFn 默认取 rand.Intn；测试可替换成固定结果，避免随机性。
var battleDodgeRollFn = rand.Intn

// dodgePctFromAgility 把有效机敏换算成闪避率百分比（0..40）。
func dodgePctFromAgility(agi int) int {
	if agi <= 0 {
		return 0
	}
	pct := agi * battleDodgePerAgiFactor / 10
	if pct > battleDodgeCapPct {
		pct = battleDodgeCapPct
	}
	return pct
}

// battleDodgeRatePct 返回玩家当前被攻击时的闪避率（%）。
func (c *Conn) battleDodgeRatePct() int {
	return dodgePctFromAgility(c.effectiveAttr("机敏"))
}

// tryPlayerDodge 掷一次玩家闪避。
//
// 闪避成立时：不扣血、不发 0xD8（没出现血条），发 `S→C 0xEF <玩家eid> 0x0A`
// 让客户端冒「Miss」（docs/战斗机制.md §4.2）。返回 true 表示本次攻击被闪掉。
func (c *Conn) tryPlayerDodge() bool {
	agi := c.effectiveAttr("机敏")
	pct := dodgePctFromAgility(agi)
	if pct <= 0 || battleDodgeRollFn(100) >= pct {
		return false
	}
	c.log.Infof("[#%d] 怪打玩家被闪避：有效机敏=%d → 闪避率 %d%%，本次不扣血并回 0xEF Miss",
		c.id, agi, pct)
	if err := c.send(cmdBattleFxEF, buildBattleFxEF(c.account, battleFxMiss)); err != nil {
		c.log.Errorf("[#%d] 闪避回 0xEF Miss 失败: %v", c.id, err)
	}
	return true
}

// 易筋經绝内（官网特效，用户 2026-12-19 提供）：
//
//	抗麻痹；被攻击时有一定几率把伤害降低 70%（自身只受 30%），随等级提升触发机率越高；
//	发动时在气血条上方显示「易筋經」。
//
// 本服只实现有战斗落点的减伤 + 浮字；抗麻痹暂无麻痹状态可挂。
// ⚠️ 官网只写了「随等级提升触发机率越高」，**没有给出公式**。下面的触发率是工程近似实现，
// 不是官服定案数值，不写进 docs/战斗机制.md；真帧取证后可只改这几个常量。
const (
	skillIDYiJinJing     = 4024 // 易筋經（绝内，装备位 {心;}，见逆向分析-74 §8）
	yiJinJingBaseRatePct = 5    // 1 级起的基础触发率（%）
	yiJinJingLevelPerPct = 5    // 每 5 级 +1%
	yiJinJingRateCapPct  = 50   // 触发率上限（%）
	yiJinJingTakenPct    = 30   // 触发后自身承伤比例 = 100 − 官网的减伤 70
)

// battleYiJinJingRollFn 默认取 rand.Intn；测试可替换成固定结果，避免随机性。
var battleYiJinJingRollFn = rand.Intn

// yiJinJingLevel 返回玩家已学易筋經等级（未学/存档为空返回 0）。
func (c *Conn) yiJinJingLevel() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.evState == nil {
		return 0
	}
	return c.evState.Skills[skillIDYiJinJing]
}

// yiJinJingRatePct 按已学等级换算绝内触发率（%）。未学返回 0，保证不掷、不发帧。
func yiJinJingRatePct(level int) int {
	if level <= 0 {
		return 0
	}
	pct := yiJinJingBaseRatePct + level/yiJinJingLevelPerPct
	if pct > yiJinJingRateCapPct {
		pct = yiJinJingRateCapPct
	}
	return pct
}

// tryYiJinJingMitigation 判定本次「怪打玩家」是否触发易筋經绝内。
//
// 触发时把伤害压到 30% 并回 `S→C 0xEF <玩家eid> 0x23`，客户端在气血条上方冒「易筋經」；
// 未学易筋經或概率未中时原样返回伤害且**不发任何帧**。
// 返回 (减伤后的伤害, 是否触发)。
//
// 触发时机必须是「被攻击」：动作号 0x23 是绝内减伤提示，不是玩家攻击时的状态帧。
// 旧实现挂在玩家自己的 0xD7 上无条件发，导致没学易筋经的角色也冒字（2026-12-19 修正）。
func (c *Conn) tryYiJinJingMitigation(dmg int) (int, bool) {
	level := c.yiJinJingLevel()
	pct := yiJinJingRatePct(level)
	if pct <= 0 || battleYiJinJingRollFn(100) >= pct {
		return dmg, false
	}
	reduced := dmg * yiJinJingTakenPct / 100
	if reduced < 1 && dmg > 0 {
		reduced = 1
	}
	c.log.Infof("[#%d] 易筋經绝内触发：等级=%d 触发率=%d%% 伤害 %d → %d，回 0xEF 易筋經浮字",
		c.id, level, pct, dmg, reduced)
	if err := c.send(cmdBattleFxEF, buildBattleFxEF(c.account, battleFxYiJinJing)); err != nil {
		c.log.Errorf("[#%d] 易筋經绝内回 0xEF 失败: %v", c.id, err)
	}
	return reduced, true
}

// mobAttack / mobDefense 取 MOB 表的攻防；缺表时给实测兜底（不良少年 2/2）。
func mobAttack(t *jydata.Tables, mobID uint32) int32 {
	if t != nil {
		if m := t.Mobs[mobID]; m != nil && m.Attack > 0 {
			return int32(m.Attack)
		}
	}
	return 2
}

func mobDefense(t *jydata.Tables, mobID uint32) int32 {
	if t != nil {
		if m := t.Mobs[mobID]; m != nil {
			return int32(m.Defense)
		}
	}
	return 2
}

// mobCombat 取 MOB 表第 4 列「实战」—— 实战压制模型的核心轴。
// 缺表时兜底 300（流氓的实战值，挂机表最低档）。
func mobCombat(t *jydata.Tables, mobID uint32) float64 {
	if t != nil {
		if m := t.Mobs[mobID]; m != nil && m.Combat > 0 {
			return float64(m.Combat)
		}
	}
	return 300
}

// battleDamage 计算一次攻击的伤害。
//
// divide 模型（旧，A/B 对照用）：以目标最大气血为基准，按传入击数均分。
//
// 取整方式很关键：必须**向上取整**且**只做正向浮动**，否则会出现「打不死」。
// 反例（曾经的 bug）：base = maxHP/2 向下取整 + ±15% 浮动时，
// maxHP=100 的第一下扣 43、第二下扣 43，剩 14 —— 永远差一点。
//
// 现在 ceil(100/2)=50，两下正好归零；正向浮动只会更快，不会更慢。
// 默认已改用 battleDamageDiff（差值型，实测锚定）；此函数保留供 A/B。
func battleDamage(maxHP int32, hitsToKill int) int32 {
	if maxHP <= 0 {
		maxHP = 100
	}
	if hitsToKill < 1 {
		hitsToKill = 1
	}
	h := int32(hitsToKill)
	base := (maxHP + h - 1) / h // ceil，保证 h 次累计 ≥ maxHP
	if base < 1 {
		base = 1
	}
	// 0~10% 正向浮动：让每下数字不完全一样，同时不会拖慢击杀节奏。
	if r := int32(rand.Intn(11)); r > 0 {
		base += base * r / 100
	}
	return base
}

// buildBattleHpAck 构造血条广播载荷 —— **官服是 0xD8，不是 0xEF**。
//
// 【2026-12-03 18:45 官服真帧定案（kill_window_full.log，22:00:10–22:01:50）】
// 整场 62 条 `S→C 0xD8`，布局恒为 9 字节：
//
//	01 | eid(u32) | hp(u32)
//
//	22:01:47.021 `01 EF 75 F6 05 10 00 00 00` → 敌方 0x05F675EF 剩 16 血
//	22:01:50.800 `01 EF 75 F6 05 00 00 00 00` → 归零
//	22:01:47.146 `01 76 8D 01 00 A2 01 00 00` → 我方 0x00018D76 剩 418 血
//
// 敌方 288→278→…→2→0，我方 449→417，逐击递减，**这就是官方血条的唯一来源**。
//
// ⚠️ §28 曾按单机版 `0x4573C8`（AppendDword eid + AppendDword hp）推断「0xEF 是
// 血量广播」，并实现成 8 字节。官服实测推翻：
//
//	· 0xEF 全场 22 条，恒为 5 字节 `<eid:u32><1B 值>`，值只有 10(我方)/16(敌方)，
//	  全程不随血量变化 → 不是气血，暂定「受击/内伤状态」，不实现；
//	· 真正的气血走 0xD8，而 0xD8 的 9B ack 本仓库早已实现（buildCombatAck）。
//
// 故本函数只是 buildCombatAck 的语义别名，保留是为了让 0xDF 分支读起来自洽。
func buildBattleHpAck(eid uint32, hp int32) []byte {
	return buildCombatAck(eid, uint32(hp))
}
