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
// 放进 ack 尾 2B。K 与角色 eid 无关（样本①②③同一个号却分别是 18/6/28），
// **段内恒定、每收到一次 0xD9 就换一段**（C1 的 8 段掩码互不相同，正是证据），
// 所以 handleBattleGridD9 会清除已缓存的掩码、让下一条 0xD4 重新求 K。
// K 究竟由开战序列哪个字段下发仍未定案（§9 #24）——扫描过
// 0x30/0xD1/0x82/0xDC/0xD5/0xE3/0xD9/0x6F 的全部字节，没有逐场恒等于 K 的位置。
//
// 【历史上的两次误判，保留作溯源】
//
//	· §12 的「ack = (v&3)+base±4*((v-origin)/4) 三套棋盘」只是在请求值落在
//	  4..39 窄区间时与 XOR 的数值巧合，换一场就失效；
//	· §13 的「clamp 到 0xD9 池 min/max」会把解扰后越界的值推到棋盘四角，
//	  14:11 回 (8,17)、20:31 回 (14,17)→(14,8)，两次攻击间跳 9 格，
//	  这正是用户看到的「敌人移动很随机 / 第二次直接移出地图外」。
//
// 【当前实现】运行时自动求本场 K：以第一条 0xD4 请求为样本，在 0..255 中选一个
// 使解扰格落进本场合法矩形、且离矩形中心最近的掩码，本场缓存固定。
// 合法矩形来自 C→S 0xD9 池的 x/y 范围；无 0xD9（纯切磋）时用四场真服 ack 的
// 并集 4..27。仍可用 battle_grid_mask 手动指定 K，精确复刻某一场真服。

import (
	"encoding/binary"
)

// 上行命令字（站位初始化段，真服对这些帧均无独立回包）。
const (
	cmdBattleGridD9 = 0xD9 // 19B/17B：战斗格坐标池（3B 头 + N×<u8 x><u8 y>）
	cmdBattleInitD2 = 0xD2 // 5B：初始化标记
	cmdBattleDoneDB = 0xDB // 1B：初始化结束
	cmdBattleFxEF   = 0xEF // S→C：<u32 玩家 eid><u8 状态码>
	cmdBattlePing83 = 0x83 // 战后每 4 秒一次的心跳，真服无回包
)

const (
	battleFxPlayerState = 0x23 // C1：玩家自己的 0xD7 → 0xEF ... 23
	battleGridMin       = 4    // 四场真服 ack 的最小格坐标
	battleGridMax       = 0x1B // 四场真服 ack 的最大格坐标 27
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

// battleGridAutoMask 从第一条请求反推本场掩码。
//
// 判据：解扰后的 (x,y) 必须都落进合法矩形；在满足者里选离矩形中心曼哈顿距离
// 最小的 K；并列时取最小 K，保证结果确定、可测。若没有任何 K 能让两轴同时
// 落进矩形（异常棋盘），退回「只约束 X 轴」的中心最优值。
func battleGridAutoMask(rx, ry byte, r battleGridRect) byte {
	cx := (int(r.loX) + int(r.hiX)) / 2
	cy := (int(r.loY) + int(r.hiY)) / 2
	bestK, bestDist, found := byte(0), 1<<30, false
	bestXK, bestXDist := byte(0), 1<<30
	for k := 0; k <= 255; k++ {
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
	if !cfg.BattleEnabled || !cfg.BattleMotionEnabled {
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
			c.log.Printf("[#%d] 0xD4 多怪位置广播失败: %v", c.id, err)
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
	c.log.Printf("[#%d] 0xD9 战斗格坐标池：%d 组（真服不回包）", c.id, len(pool))
}

// handleBattleInitD2 处理 C→S 0xD2（5B 初始化标记），真服无回包。
func handleBattleInitD2(c *Conn, args []byte) {
	c.log.Printf("[#%d] 0xD2 战斗初始化标记 len=%d（真服不回包）", c.id, len(args))
}

// handleBattleDoneDB 处理 C→S 0xDB（1B 初始化结束），真服无回包。
func handleBattleDoneDB(c *Conn, args []byte) {
	c.log.Printf("[#%d] 0xDB 战斗初始化结束 len=%d（真服不回包）", c.id, len(args))
}

// handleBattlePing83 处理 C→S 0x83：战后每 4 秒的心跳，真服无任何回包。
func handleBattlePing83(c *Conn, args []byte) {}
