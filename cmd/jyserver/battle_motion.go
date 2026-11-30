package main

// 战斗单位位置 / 攻击表现（文档 55 §11 / §12，2026-11-30 两次真服对照后重写）。
//
// 【真值】S→C 0xD4(6B) 尾 2B 是「目标单位在战斗棋盘上的二维格坐标」，
// C→S 0xD4[4:6] 是客户端上报的「一维格索引」。二者不是简单加减关系，
// 而是把线性索引拆成 <列 = v&3, 行 = v>>2> 后按本场棋盘原点平移/镜像：
//
//	ack = (v & 3) + base ± 4 * ((v - origin) / 4)
//
// 三场切磋真服抓包逐字节对照（共 23 组，零例外）：
//
//	· 样本③ 7 只白羊，origin=4  base=24 mirror=-4：4→24 … 7→27，8→20 … 11→23（15 组）
//	· 样本① 2 只黄狗，origin=24 base=10 mirror=+4：24→10 25→11 28→14（3 组）
//	· 11-30 单只黄狗，origin=32 base=12 mirror=-4：32→12 34→14 35→15 38→10 39→11（5 组）
//
// C1 挂机棋盘（文档 42，9 只怪）是另一套：x/y 恒为请求 −4（Y 偶有 +4），
// 与切磋棋盘的请求区间 32..39 重叠但结果完全不同 —— 必须按是否收到 0xD9 分流。
// 首版把两套棋盘混在一个函数里，是 11-30 00:13 联调「敌人仍在无效格」的根因。
//
// 【2026-11-30 10:11 真服纯切磋对照包（L2792–L2829）定案】
//
//	· C→S 0xD7 真服**完全不回包**（样本①②③④一致），旧实现每条回 0xD8 属多发；
//	· C→S 0xD3 真服**完全不回包**，不能借它驱动位置广播；
//	· 单/双怪场 0xD4 请求与 ack 严格 1:1（5:5 / 3:3 / 2:2），没有额外位置帧；
//	· 只有样本③（7 只怪）出现 20 请求 / 26 ack，多出的帧属于多怪 AI 移动。
//
// 因此默认不再补发任何位置帧；battle_motion_enabled 只控制「多怪场是否复刻
// 样本③的额外移动帧」，默认关闭。坐标映射属 bug 修复，无条件启用。

import (
	"encoding/binary"
)

// 上行命令字（C1 / 挂机初始化段，真服对这些帧均无独立回包）。
const (
	cmdBattleGridD9 = 0xD9 // 19B/17B：战斗格坐标池（3B 头 + N×<u8 x><u8 y>）
	cmdBattleInitD2 = 0xD2 // 5B：初始化标记
	cmdBattleDoneDB = 0xDB // 1B：初始化结束
	cmdBattleFxEF   = 0xEF // S→C：<u32 玩家 eid><u8 状态码>
	cmdBattlePing83 = 0x83 // 战后每 4 秒一次的心跳，真服无回包
)

const (
	battleFxPlayerState = 0x23 // C1：玩家自己的 0xD7 → 0xEF ... 23
	battleGridMin       = 4
	battleGridMax       = 0x1B // 切磋棋盘上限：四场真服 ack 最大值 27（样本③）
	battleGridC1Max     = 0x3F // C1 挂机棋盘上限
)

// battleGridPlane 描述一场战斗的棋盘平移参数。
type battleGridPlane struct {
	origin byte // 该场请求格索引的起始值
	base   byte // 该场 ack 基准
	mirror bool // true：每跨 4 格基准 −4（敌方在镜像半场）；false：+4
	name   string
}

// 按请求值量级自动选棋盘。三套区间互不重叠。
var battleGridPlanes = [...]battleGridPlane{
	{origin: 4, base: 24, mirror: true, name: "7 怪小格棋盘（样本③）"},
	{origin: 24, base: 10, mirror: false, name: "2 怪中格棋盘（样本①）"},
	{origin: 32, base: 12, mirror: true, name: "单怪大格棋盘（11-30 真服）"},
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

// battleGridAxis 把切磋路径 C→S 0xD4 的一个请求格索引映射成 ack 的棋盘坐标。
func battleGridAxis(v byte) byte {
	p := battleGridPlanes[0]
	for _, cand := range battleGridPlanes {
		if v >= cand.origin {
			p = cand
		}
	}
	seg := (int(v) - int(p.origin)) / 4
	out := int(p.base) + int(v&3)
	if p.mirror {
		out -= 4 * seg
	} else {
		out += 4 * seg
	}
	return clampGrid(out, battleGridMin, battleGridMax)
}

// battleGridFromRequest 派生一条切磋路径 0xD4 ack 的目标格坐标。
func battleGridFromRequest(a, b byte) (byte, byte) {
	return battleGridAxis(a), battleGridAxis(b)
}

// battleGridAxisC1 是 C1 挂机棋盘的映射（文档 42：x 恒 −4，y 多数 −4）。
func battleGridAxisC1(v byte) byte {
	return clampGrid(int(v)-4, battleGridMin, battleGridC1Max)
}

// battleGridFromRequestC1 派生 C1 挂机路径 0xD4 ack 的目标格坐标。
func battleGridFromRequestC1(a, b byte) (byte, byte) {
	return battleGridAxisC1(a), battleGridAxisC1(b)
}

// battleGridClampToPool 把 ack 格坐标收进本场 0xD9 上报的合法棋盘范围。
//
// 0xD9 是客户端告诉服务端「本场有哪些合法战斗格」。C1 抓包（文档 42）复核：
//
//	池 x31..45 / y30..43 → 后续 ack (34,41)(33,40)(34,40)(32,39)，全在范围内（10:45:06）
//	池 x15..29 / y19..30 → 后续 ack (20,20)(15,21)(18,20)(20,19)，全在范围内（10:45:39）
//
// 11-30 14:11 Go 服复测：0xD9 池 x8..14 / y8..17，同场 0xD3 上报的
// (10,12)(9,15)(9,16)(10,13)(10,8) 也全在范围内，但 0xD4 ack 回了 (4,20)，
// x 与 y 双双越界，客户端把黃狗插值到棋盘外 —— 用户看到的「跑到地图外」。
//
// 只做范围 clamp、不投影到池里的某个具体格：C1 真值 ack (34,41) 并不在池的
// 9 个具体格列表中，强制投影反而会改坏已验证的坐标。无 0xD9（纯切磋）时原样返回，
// 因此 §12 的 23 组切磋真值完全不受影响。
func battleGridClampToPool(x, y byte, pool [][2]byte) (byte, byte) {
	if len(pool) == 0 {
		return x, y
	}
	minX, maxX := pool[0][0], pool[0][0]
	minY, maxY := pool[0][1], pool[0][1]
	for _, p := range pool[1:] {
		if p[0] < minX {
			minX = p[0]
		}
		if p[0] > maxX {
			maxX = p[0]
		}
		if p[1] < minY {
			minY = p[1]
		}
		if p[1] > maxY {
			maxY = p[1]
		}
	}
	clamp := func(v, lo, hi byte) byte {
		if v < lo {
			return lo
		}
		if v > hi {
			return hi
		}
		return v
	}
	return clamp(x, minX, maxX), clamp(y, minY, maxY)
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
// 用户日志：`01 00 46 | 0D 08 0F 08 10 19 11 19 12 19 13 19 14 19 15 19`（8 组）。
// 坐标池同时是「本场是否走 C1 挂机棋盘」的判据（见 battleGridFromRequestC1）。
func handleBattleGridD9(c *Conn, args []byte) {
	pool := make([][2]byte, 0, 8)
	for off := 3; off+1 < len(args); off += 2 {
		pool = append(pool, [2]byte{args[off], args[off+1]})
	}
	c.mu.Lock()
	c.battleGridPool = pool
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
