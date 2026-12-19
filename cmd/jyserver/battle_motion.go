package main

// 战斗单位位置 / 攻击表现（文档 55 §14，2026-11-30 20:31 复测后重写）。
//
// 【定案】S→C 0xD4(6B) 尾 2B = C→S 0xD4[4:6] XOR 一个「每场固定」的掩码 K。
// 不是坐标平移、不是平面映射、不是大地图坐标低字节。合计 157 组逐字节零例外：
//
//	· 样本① 2 只黃狗   L680–L685   K=18  3 组
//	· 样本② 陶孟邪     L932–L936   K=6   2 组
//	· 样本③ 7 只白羊   L1122–L1199 K=28 20 组（+6 条多怪额外位置帧解扰后同样合法）
//	· 11-30 真服单怪   L2802–L2821 K=44  5 组
//	· 文档 42 C1 抓包（带 0xD9）  按 0xD9 分 8 段，127 组全部「双轴同掩码、段内唯一恒定」：
//	  K = 4 / 43 / 10 / 9 / 17 / 21 / 17 / 22
//
// 也就是说：客户端把战斗格坐标按本场掩码加扰后上报，服务端解扰后把明文格坐标
// 放进 ack 尾 2B。K 由 **userid + arandseed** 决定（§19/§20），与目标怪的 eid 无关；
// 每进一场战斗换一个 arandseed，故 **逐场变、场内恒定**（C1 的 8 段互不相同，
// 正是每场重掷的证据）。handleBattleGridD9 仍会清缓存，防止同一场重发 0xD9 时沿用旧值。
//
// 【K 的来源已定案，文档 55 §19（修正 §18）】K 是**确定性**的，不是服务端随机数：
//
//	K = (userid + arandseed + 6) % 50
//
// userid 在登录（0x01）时写入会话对象 +0x48，整场会话不变；arandseed 由客户端在
// 0x30（战斗请求）包里上传，写入 +0x9F8，一场战斗内不变，重新进战斗时更换。
// 证据是 2010 单机版 JyPanda.exe 运行时反汇编（0xD4 handler @0x453DF0：
// lea eax,[eax+edx+6] / mov ecx,0x32 / div ecx）与两条日志格式串
// （0x47F108 的 userid[%u]、0x47E780 的 arandseed[%d]）。
//
// 这同样解释了「逐场变、场内固定、网上扫不到、与 eid/时间/棋盘都无关」。
// 2026-12-03 §20 又用官服同日 10 场真战斗抓包反推 K 复核：**10/10 全中**，
// 三条独立证据（单机版反汇编、官服抓包、Go 实现）闭环，公式即定案。
// （同一批私服抓包 15 个 K 样本 0 命中 —— 私服分发的是它自己改造过的客户端，
//  不适用本公式，也不作为参考基准。）
//
// 【历史上的两次误判，保留作溯源】
//
//	· §12 的「ack = (v&3)+base±4*((v-origin)/4) 三套棋盘」只是在请求值落在
//	  4..39 窄区间时与 XOR 的数值巧合，换一场就失效；
//	· §13 的「clamp 到 0xD9 池 min/max」会把解扰后越界的值推到棋盘四角，
//	  14:11 回 (8,17)、20:31 回 (14,17)→(14,8)，两次攻击间跳 9 格，
//	  这正是用户看到的「敌人移动很随机 / 第二次直接移出地图外」。
//
// 【当前实现】**默认直接按公式算**：userid 来自 0x01，arandseed 来自 0x30 args[14:18]
// （battleSeedFrom30 挡掉 100B+ 的非战斗 0x30），本场 K 算出后缓存固定。
// 只有拿不到 arandseed（老包/截断）时才退回「按 0xD9 合法矩形反推」的兜底；
// 仍可用 battle_grid_mask 手动指定 K 逐字节复刻某一场真服。

import (
	"encoding/binary"
)

// 上行命令字（站位初始化段，真服对这些帧均无独立回包）。
const (
	cmdBattleGridD9 = 0xD9 // 19B/17B：战斗格坐标池（3B 头 + N×<u8 x><u8 y>）
	cmdBattleInitD2 = 0xD2 // 5B：初始化标记
	cmdBattleDoneDB = 0xDB // 1B：初始化结束
	cmdBattleFxEF   = 0xEF // S→C：<u32 玩家 eid><u8 状态码>
)

const (
	// battleFxYiJinJing 是易筋經绝内的浮字动作号（docs/战斗机制.md §4.2 表① 0x23）。
	// 旧代码把它当「玩家自己的 0xD7 应答」无条件发，导致没学易筋经的角色也冒字；
	// 2026-12-19 修正为只在易筋經绝内触发时发（见 battle_damage.go）。
	battleFxYiJinJing = 0x23
	// battleFxEnemyState 是「敌方」状态码 16，对应官服真帧里 0xEF 的两个取值之一
	// （另一档 10 是玩家自己）。私服在「空内力却用非基础武功」时发
	// `0xEF <eid> 0x10` 并中断攻击（名门程序集.ecode:159 战斗扣内）。
	battleFxEnemyState = 0x10
	// battleFxMiss 是 0xEF 动作号 0x0A（值 1–19 / 70 这一支客户端都写「Miss」浮字，
	// docs/战斗机制.md §4.2）。服务端掷出闪避时发这一帧，且不扣血、不发 0xD8。
	battleFxMiss  = 0x0A
	battleGridMin = 4    // 四场真服 ack 的最小格坐标
	battleGridMax = 0x1B // 四场真服 ack 的最大格坐标 27
)

// battleGridRect 是本场合法战斗格矩形。
type battleGridRect struct{ loX, hiX, loY, hiY byte }

// battleGridDefaultRect：纯切磋路径没有 0xD9，用四场真服 ack 的并集 4..27。
var battleGridDefaultRect = battleGridRect{loX: battleGridMin, hiX: battleGridMax, loY: battleGridMin, hiY: battleGridMax}

// battleGridRectFromPool 由 C→S 0xD9 的格池求出本场合法矩形。
// 0xD9 只列出双方初始站位，不是全部合法格，所以取 x/y 的 min/max 作为包围盒。
func battleGridRectFromPool(pool [][2]byte) battleGridRect {
	if len(pool) == 0 {
		return battleGridDefaultRect
	}
	r := battleGridRect{loX: pool[0][0], hiX: pool[0][0], loY: pool[0][1], hiY: pool[0][1]}
	for _, p := range pool[1:] {
		if p[0] < r.loX {
			r.loX = p[0]
		}
		if p[0] > r.hiX {
			r.hiX = p[0]
		}
		if p[1] < r.loY {
			r.loY = p[1]
		}
		if p[1] > r.hiY {
			r.hiY = p[1]
		}
	}
	return r
}

func clampGrid(v, lo, hi int) byte {
	if v < lo {
		v = lo
	}
	if v > hi {
		v = hi
	}
	return byte(v)
}

func (r battleGridRect) clamp(v byte, axisX bool) byte {
	lo, hi := r.loY, r.hiY
	if axisX {
		lo, hi = r.loX, r.hiX
	}
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

// battleGridMaskMax 是本场掩码 K 的取值上界（含）。
//
// 文档 55 §19（修正 §18）：K = (userid + arandseed + 6) % 50，上界自然是 49。
// 全部真服抓包合计 23 个 K 样本全部 ≤49（若真实上界是 64，全 ≤49 的概率仅
// 1.1e-5）。兜底反推时优先在此范围内搜索，避免误配到 50..255 的假解。
const battleGridMaskMax = 49

// battleSeedFrom30 从 C→S 0x30 里抽本场 arandseed（args[14:18]）。
//
// 只接受「真战斗形态」：官服 10 场真战斗都是 **27B**。抓包里另有一类 100B+ 的 0x30
// （含 CHINAJOY 名串，10 分钟出现 3 次），args[14:18] 不是 arandseed —— 取错会让
// 整场 K 全错、所有敌人位置一起偏。故长度限定 18..32B，越界返回 ok=false。
func battleSeedFrom30(args []byte) (int32, bool) {
	if len(args) < 18 || len(args) > 32 {
		return 0, false
	}
	return int32(binary.LittleEndian.Uint32(args[14:18])), true
}

// battleGridMask 按原版公式算本场 K —— 这是 0xD4 坐标解扰的唯一来源。
//
// 原版（单机版 JyPanda.exe 0x453DF0 反汇编 + 官服 10/10 抓包核对）：
//
//	K = (userid + arandseed + 6) % 50，两轴共用同一个 K，ack = 请求值 XOR K。
//
// userid 取 0x01 登录包 args[0:4]，arandseed 取 0x30 args[14:18]。
// 注意原版是 `xor edx,edx` + `div ecx`（无符号除），故和按 uint32 取模。
func battleGridMask(userID int32, aRandSeed int32) byte {
	sum := uint32(userID) + uint32(aRandSeed) + 6
	return byte(sum % 50)
}

// battleGridAutoMask 从第一条请求反推本场掩码。
//
// 判据：解扰后的 (x,y) 必须都落进合法矩形；在满足者里选离矩形中心曼哈顿距离
// 最小的 K；并列时取最小 K，保证结果确定、可测。若没有任何 K 能让两轴同时
// 落进矩形（异常棋盘），退回「只约束 X 轴」的中心最优值。
//
// 搜索分两轮：先在定案上界 0..battleGridMaskMax(49) 内找，找不到才放宽到 0..255
// 兜底（兼容罕见的超范围样本，正常对局不会走到第二轮）。
func battleGridAutoMask(rx, ry byte, r battleGridRect) byte {
	cx := (int(r.loX) + int(r.hiX)) / 2
	cy := (int(r.loY) + int(r.hiY)) / 2
	bestK, bestDist, found := byte(0), 1<<30, false
	bestXK, bestXDist := byte(0), 1<<30
	for _, hi := range []int{battleGridMaskMax, 255} {
		for k := 0; k <= hi; k++ {
			x, y := int(rx^byte(k)), int(ry^byte(k))
			dx, dy := x-cx, y-cy
			if dx < 0 {
				dx = -dx
			}
			if dy < 0 {
				dy = -dy
			}
			if x >= int(r.loX) && x <= int(r.hiX) {
				if d := dx + dy; d < bestXDist {
					bestXK, bestXDist = byte(k), d
				}
			}
			if x < int(r.loX) || x > int(r.hiX) || y < int(r.loY) || y > int(r.hiY) {
				continue
			}
			if d := dx + dy; d < bestDist {
				bestK, bestDist, found = byte(k), d, true
			}
		}
		if found {
			break
		}
	}
	if found {
		return bestK
	}
	return bestXK
}

// battleGridDecode 解扰一条 0xD4 请求，得到要回给客户端的明文格坐标。
// clamped 表示 XOR 结果本场首次越出合法矩形、被额外收敛过。
func battleGridDecode(rx, ry, mask byte, r battleGridRect) (x, y byte, clamped bool) {
	x, y = rx^mask, ry^mask
	cx, cy := r.clamp(x, true), r.clamp(y, false)
	clamped = cx != x || cy != y
	return cx, cy, clamped
}

// battleGridDecodeOpen 与 battleGridDecode 相同，但不做矩形收敛。
//
// 默认走这条：0xD9 只是双方**初始站位**的包围盒，不是全图合法格。
// 官服 2026-12-02 20:51 不良少年场实测 ack 会越出它（矩形 x21..27，真值 ack x=19），
// 按矩形收敛会把 19 改成 21，怪的位置整体偏一格 —— 正是「怪跑到地图边上」的来源。
func battleGridDecodeOpen(rx, ry, mask byte) (x, y byte) {
	return rx ^ mask, ry ^ mask
}

// 【已删除 battleGridMirrorDecode】2026-12-03 17:55 收口。
//
// 它解码的是「ack = base − 请求值」的镜像坐标，样本全部来自 2026-12-01 连**私服**
// 的六怪场。已确认私服分发的是自己改造过的客户端（协议编码与官方不同），
// 而我们的目标是官方客户端 —— 官服/原版的 0xD4 一律是 ack = v XOR K，
// K 由 (userid + arandseed + 6) % 50 算出（见 §20），没有任何镜像形态。
// 保留 mirror 分支只会让人手配 battle_grid_mirror_base 把敌人全部解错位置，故移除。

// buildBattleFxEF 构造 5B 的 0xEF：<u32 玩家 eid><u8 状态码>。
// 真值（C1 10:41:34.518）：`B3 11 05 00 23`。
func buildBattleFxEF(eid uint32, code byte) []byte {
	p := make([]byte, 5)
	binary.LittleEndian.PutUint32(p[0:4], eid)
	p[4] = code
	return p
}

// 位置抖动脉冲：只用于「多怪场复刻样本③额外移动帧」的可选路径。
var battleMotionOffsets = [...]int8{0, 2, -2, 4, -4, 1, -1, 3, -3}

// nextBattleMotionSeq 取并递增本场位置序号。
func (c *Conn) nextBattleMotionSeq() uint32 {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.battleMotionSeq++
	return c.battleMotionSeq
}

// motionPoint 在基准格坐标上叠加一个确定性抖动，结果始终留在合法棋盘内。
func motionPoint(baseX, baseY byte, seq uint32) (byte, byte) {
	off := int(battleMotionOffsets[int(seq)%len(battleMotionOffsets)])
	clamp := func(v int) byte { return clampGrid(v, battleGridMin, battleGridMax) }
	return clamp(int(baseX) + off), clamp(int(baseY) - off/2)
}

// broadcastBattleMotion 给多怪场的其它参战单位补发 S→C 0xD4 位置帧。
//
// ⚠️ 默认不启用：真服单怪场 5:5、双怪场 3:3、NPC 单怪场 2:2 都是严格 1:1，
// 只有样本③（7 只怪）出现 20 请求 / 26 ack。11-30 10:11 真服对照包证明
// 单怪场多发位置帧反而会让客户端战斗状态机收不到预期的 1:1 应答。
// 仅当 battle_motion_enabled=1 且敌方单位 ≥3 时才复刻样本③。
// ⚠️ 不能在持 c.mu 时调用 c.send（send 内部会自己加锁），所以先取快照再发。
func (c *Conn) broadcastBattleMotion(baseX, baseY byte, primaryEID uint32) {
	if !cfg.BattleMotionEnabled {
		return
	}
	c.mu.Lock()
	units := append([]battleUnit(nil), c.battleRoster...)
	c.mu.Unlock()
	if len(units) < 3 {
		return
	}
	for i, u := range units {
		if u.EID == primaryEID {
			continue
		}
		seq := c.nextBattleMotionSeq() + uint32(i)
		x, y := motionPoint(baseX, baseY, seq)
		if err := c.send(cmdBattleActD4, buildBattleActAck(u.EID, x, y)); err != nil {
			c.log.Errorf("[#%d] 0xD4 多怪位置广播失败: %v", c.id, err)
		}
	}
}

// handleBattleGridD9 处理 C→S 0xD9：记录客户端上报的合法战斗格坐标池。
//
// 形态：`<u16 1><u8 头字节>` + N 组 `<u8 x><u8 y>`；真服样本均无独立回包。
// 池的 x/y 包围盒用来求本场合法矩形（§14），不再作为「C1 / 切磋」路径判据。
func handleBattleGridD9(c *Conn, args []byte) {
	pool := make([][2]byte, 0, 8)
	for off := 3; off+1 < len(args); off += 2 {
		pool = append(pool, [2]byte{args[off], args[off+1]})
	}
	c.mu.Lock()
	c.battleGridPool = pool
	c.battleGridMaskSet = false // 换了棋盘就重新求掩码
	c.mu.Unlock()
	c.log.Debugf("[#%d] 0xD9 战斗格坐标池：%d 组（真服不回包）", c.id, len(pool))
}

// handleBattleInitD2 处理 C→S 0xD2（5B 初始化标记），真服无回包。
func handleBattleInitD2(c *Conn, args []byte) {
	c.log.Debugf("[#%d] 0xD2 战斗初始化标记 len=%d（真服不回包）", c.id, len(args))
}

// handleBattleDoneDB 处理 C→S 0xDB（1B 初始化结束），真服无回包。
//
// 兜底：E3 时把敌方 D5 延后了（所有地图统一），正常应由 0xDA 定稿后下发。
// 若 0xDA 没来、或上报的 eid 全部无法反查 mob（名册为空没发），
// 这里补发 E3 时预置的占位名册（兜底怪 ×1），避免客户端整场没有敌方名单。
func handleBattleDoneDB(c *Conn, args []byte) {
	c.mu.Lock()
	pending := c.battleEnemyD5Pend
	units := append([]battleUnit(nil), c.battleRoster...)
	if pending {
		c.battleEnemyD5Pend = false
	}
	c.mu.Unlock()

	if pending && len(units) > 0 {
		if err := c.send(cmdBattleRosterD5, buildBattleRoster(units)); err != nil {
			c.log.Errorf("[#%d] 0xDB 兜底发 0xD5 敌方名单失败: %v", c.id, err)
		} else {
			c.log.Debugf("[#%d] 0xDB 兜底：0xDA 未定稿，按预置名册发 0xD5（%d 只）", c.id, len(units))
		}
	}
	c.log.Debugf("[#%d] 0xDB 战斗初始化结束 len=%d（真服不回包）", c.id, len(args))
}
