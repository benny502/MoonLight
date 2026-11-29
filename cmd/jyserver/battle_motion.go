package main

// 战斗单位位置 / 攻击表现（2026-11-30 实战联调修复）。
//
// 背景：文档 55 首版把 S→C 0xD4(6B) 的尾 2B 填成「玩家大地图坐标低字节」。
// 实测日志里攻击帧回的是 `4B 7D F6 05 53 AD`（83,173），而真服 22 组
// 0xD4 ack 的尾 2B 全在战斗格范围内 —— 客户端把这两个字节当作目标单位的
// 战斗格坐标，越界值会让单位停在无效格、点击攻击也判不到目标。
//
// 真值（S→C 0xD4 尾 2B，均来自真服抓包）：
//
//	切磋棋盘（文档55 样本③，7 只白羊，请求坐标 4..11）：
//	  (7,4)→(27,24) (10,4)→(22,24) (5,5)→(25,25) (6,4)→(26,24)
//	  (9,9)→(21,21) (11,11)→(23,23) (4,6)→(24,26) (4,10)→(24,22)
//	  (5,4)→(25,24) (4,11)→(24,23) (4,5)→(24,25) (6,5)→(26,25)
//	  (4,4)→(24,24) (11,5)→(23,25) (5,10)→(25,22)   —— 15 组零例外
//	C1 挂机棋盘（文档42，9 只怪，请求坐标 32..48）：
//	  (38,45)→(34,41) (37,44)→(33,40) (38,44)→(34,40)
//	  (36,35)→(32,39) (37,34)→(33,38) (38,46)→(34,42) (37,47)→(33,43)
//	  —— X 恒为请求 −4；Y 多数 −4、少数 +4（方向随单位朝向）
//
// 另一处差异：C1 挂机路径（客户端在 0xE3 后补发 0xD9/0xD2/0xDA/0xDB）里，
// eid 为玩家自己的 0xD7 真服回的是 `S→C 0xEF <玩家eid> 23`，而不是 0xD8 血条；
// 三场切磋没有 0xEF，仍回 0xD8。见 handleUnitStateD7。

import (
	"encoding/binary"
)

// 上行命令字（C1 / 挂机初始化段，真服对这些帧均无独立回包）。
const (
	cmdBattleGridD9 = 0xD9 // 19B/17B：战斗格坐标池（3B 头 + N×<u8 x><u8 y>）
	cmdBattleInitD2 = 0xD2 // 5B：初始化标记
	cmdBattleDoneDB = 0xDB // 1B：初始化结束
	cmdBattleFxEF   = 0xEF // S→C：<u32 玩家 eid><u8 状态码>
)

const (
	battleFxPlayerState = 0x23 // C1：玩家自己的 0xD7 → 0xEF ... 23
	battleGridMin       = 4
	battleGridMax       = 0x3F
)

// battleGridAxis 把 C→S 0xD4 的一个请求坐标映射成 S→C 0xD4 的战斗格坐标。
//
// 两套棋盘按量级自动区分：请求值 ≤ 0x1F 是小格棋盘（切磋，镜像到敌方半场），
// 否则是大格棋盘（C1 挂机，回退一格）。结果 clamp 在 4..0x3F 内，绝不越界。
func battleGridAxis(v byte) byte {
	var out int
	switch {
	case v <= 0x1F:
		if v < 8 {
			out = int(v) + 20
		} else {
			out = int(v) + 12
		}
	case v >= 4:
		out = int(v) - 4
	default:
		out = battleGridMin
	}
	if out < battleGridMin {
		out = battleGridMin
	}
	if out > battleGridMax {
		out = battleGridMax
	}
	return byte(out)
}

// battleGridFromRequest 派生一条 0xD4 ack 的目标格坐标。
func battleGridFromRequest(a, b byte) (byte, byte) {
	return battleGridAxis(a), battleGridAxis(b)
}

// buildBattleFxEF 构造 5B 的 0xEF：<u32 玩家 eid><u8 状态码>。
// 真值（C1 10:41:34.518）：`B3 11 05 00 23`。
func buildBattleFxEF(eid uint32, code byte) []byte {
	p := make([]byte, 5)
	binary.LittleEndian.PutUint32(p[0:4], eid)
	p[4] = code
	return p
}

// 位置抖动脉冲：让同一个单位在相邻格之间小幅移动，客户端才看得到「敌人在动」。
// 真服样本③每次攻击会额外给 1~2 个非目标单位补发 0xD4 位置帧（20 次攻击 / 26 条 ack）。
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
	clamp := func(v int) byte {
		if v < battleGridMin {
			v = battleGridMin
		}
		if v > battleGridMax {
			v = battleGridMax
		}
		return byte(v)
	}
	return clamp(int(baseX) + off), clamp(int(baseY) - off/2)
}

// broadcastBattleMotion 给本场敌方单位下发 S→C 0xD4 位置帧。
//
// 复刻真服样本③：每次攻击除了目标 ack，还会给其它参战单位补发位置帧。
// 只有 1 只怪时真服没有「其它单位」，但为了让单怪场也能看到敌人移动，
// 这里改为给唯一的目标怪补发一条带抖动的新位置（由 battle_motion_enabled 控制）。
// ⚠️ 不能在持 c.mu 时调用 c.send（send 内部会自己加锁），所以先取快照再发。
func (c *Conn) broadcastBattleMotion(baseX, baseY byte, primaryEID uint32) {
	if !cfg.BattleEnabled || !cfg.BattleMotionEnabled {
		return
	}
	c.mu.Lock()
	units := append([]battleUnit(nil), c.battleRoster...)
	c.mu.Unlock()
	if len(units) == 0 {
		return
	}
	for i, u := range units {
		// 多怪场：跳过已在 ack 里回过的目标，复刻真服「补发非目标单位」。
		if len(units) > 1 && u.EID == primaryEID {
			continue
		}
		seq := c.nextBattleMotionSeq() + uint32(i)
		x, y := motionPoint(baseX, baseY, seq)
		if err := c.send(cmdBattleActD4, buildBattleActAck(u.EID, x, y)); err != nil {
			c.log.Printf("[#%d] 0xD4 位置广播失败: %v", c.id, err)
		}
	}
}

// handleBattleGridD9 处理 C→S 0xD9：记录客户端上报的合法战斗格坐标池。
//
// 形态：`<u16 1><u8 头字节>` + N 组 `<u8 x><u8 y>`；三份真服样本均无独立回包。
// 用户日志：`01 00 46 | 0D 08 0F 08 10 19 11 19 12 19 13 19 14 19 15 19`（8 组）。
// 坐标池只作为诊断与后续扩展依据，当前位置广播仍以 0xD4 请求坐标派生为准。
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
