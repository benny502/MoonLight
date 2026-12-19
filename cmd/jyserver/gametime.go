// 游戏时间计数器与周期同步帧（cmd=0x33）。
//
// 证据链：
//   - L1 官服真帧（JYOnline逆向/_re/cap_20261207_221547.log、_cap-archive/packets.jsonl）：
//     S→C 0x33 每 75 秒一条，载荷 8 字节 <u32 计数器><u32 计时>，计数器每帧 +1。
//     例：af120000906d1100 → b01200009a6d1100（间隔 75s，counter 4783→4784）。
//   - 客户端 S→C 0x1E handler FUN_00661734 从偏移 1 读 4 字节经 FUN_00717074
//     写全局时钟；S→C 0x33 handler FUN_00661f38 从偏移 1 读 4 字节（FUN_00534dfc
//     换序）经 FUN_007170e8 写全局时钟 —— 0x33 就是登录后的时间推进帧。
//   - 客户端串「遊戲時間1日等於真實時間2小時」= 96 刻 × 75s，吻合 75s 间隔。
//
// 根因（2026-12-19 实测）：客户端面板时间**不会自己走**，只在收到 0x1E/0x33
// 时刷新。本服先前只在登录发 0x1E 初值，没有周期 0x33，时间就停在登录注入值
// （用户实测停在 6月28日 戌/卯时7刻）。修复=按官服每 75s 广播 0x33。
// 服务端用墙钟算 counter，重登/重启都不回退；计数器全局一条，不落库。
package main

import (
	"encoding/binary"
	"time"
)

const (
	// gameTimeBaseCounter 是模板 char_1e_1413.bin 里的值（6月24日 戌时7刻）。
	gameTimeBaseCounter uint32 = 3403575
	// gameTimeKeMs 是一「刻」对应的真实毫秒数（= 0x33 的发射间隔）。
	gameTimeKeMs int64 = 75000
	// gameTimeTickInterval 是 0x33 的广播周期，官服真帧实测 75 秒。
	gameTimeTickInterval = 75 * time.Second
	// gameTimeAuxBase 是 0x33 第二个 u32 的基准，取自官服真帧 1142160。
	// 该字段语义未定案（客户端存 entity+0x770，s2c_bd 拿它和 0x4b0 比），
	// 这里只保证正数、随时钟递增，贴近真帧量级，不冒充官服机制。
	gameTimeAuxBase uint32 = 1142160
)

// gameTimeEpoch 是 gameTimeBaseCounter 对应的真实时刻。
//
// 取 2026-12-19 00:00 UTC（本服开启时间流逝的日期）：今天首次启用时游戏时间
// 仍从 6月24日 戌时7刻 起算，之后随真实时间持续前进；之后任何一天重启服务
// 都从同一条墙钟曲线取 counter，不会因为重启把时间拨回去。
var gameTimeEpoch = time.Date(2026, 12, 19, 0, 0, 0, 0, time.UTC)

// gameTimeCounterAt 计算 now 时刻应下发的游戏时间计数器。
// 纯函数，便于用固定时间逐点断言。
//
// 系统时间早于锚点也允许往前走（counter 相应变小），只有下溢到 0 才钳住。
func gameTimeCounterAt(now time.Time) uint32 {
	delta := now.Sub(gameTimeEpoch).Milliseconds() / gameTimeKeMs
	v := int64(gameTimeBaseCounter) + delta
	if v < 0 {
		return 0
	}
	return uint32(v)
}

// currentGameTimeCounter 返回当前应下发的游戏时间计数器。
func currentGameTimeCounter() uint32 {
	return gameTimeCounterAt(time.Now())
}

// gameTimeAuxAt 计算 0x33 的第二个 u32。语义未定案，只在真帧基准上
// 随 counter 每刻 +10 递增，保持正数且贴近官服量级（见 gameTimeAuxBase 注释）。
func gameTimeAuxAt(counter uint32) uint32 {
	if counter < gameTimeBaseCounter {
		return gameTimeAuxBase
	}
	return gameTimeAuxBase + (counter-gameTimeBaseCounter)*10
}

// buildGameTimeFrame 构造 S→C 0x33 的 8 字节载荷：
//
//	<u32 LE 游戏时间计数器><u32 LE 计时>
//
// 与官服真帧逐字节同构（见本文件头 af120000906d1100 例）。
func buildGameTimeFrame(counter uint32) []byte {
	out := make([]byte, 8)
	binary.LittleEndian.PutUint32(out[0:4], counter)
	binary.LittleEndian.PutUint32(out[4:8], gameTimeAuxAt(counter))
	return out
}

// sendGameTime 给本连接推一条 0x33 时间帧。
func (c *Conn) sendGameTime() {
	payload := buildGameTimeFrame(currentGameTimeCounter())
	if err := c.send(cmdGameTime, payload); err != nil {
		c.log.Errorf("[#%d] 下发 0x33 游戏时间失败: %v", c.id, err)
	}
}

// startGameTimeTick 启动本连接的游戏时间广播（每 75s 一条 0x33）。
// 重复调用无副作用。登录后立即发第一条，避免登录到首个 tick 之间出现空窗。
func (c *Conn) startGameTimeTick() {
	c.mu.Lock()
	if c.gameTickOn {
		c.mu.Unlock()
		return
	}
	c.gameTickOn = true
	c.mu.Unlock()

	c.sendGameTime()
	go func() {
		t := time.NewTicker(gameTimeTickInterval)
		defer t.Stop()
		for range t.C {
			if c.isClosed() {
				return
			}
			c.sendGameTime()
		}
	}()
}
