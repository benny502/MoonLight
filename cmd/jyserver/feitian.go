package main

// S→C / C→S 0x99「飞天行空」——官服真帧定案（2026-12-09 17:41~17:43 / 20:55 两次抓包）。
//
// 飞天行空是城镇/门派快捷栏里的 NPC 快速传送：按分类列出 NPC，点选后传到目标身边。
//
// 【分工（2026-12-09 用户定案）】开窗、切分类、选地点全部由客户端本地维护
//（列表来自 cityportals.dat），期间不发任何上行包。服务端只在玩家点「传送」时介入。
//
// 四次实抓的完整帧序（20:55 那次按 5 秒间隔逐步操作，时序最干净）：
//
//	[玩家点传送按钮]
//	C→S 0x99 22 04                        请求传送确认（2 字节，不含目标）
//	  ~127ms 后 S→C 0xB9 21 <u32 玩家jyid> 04   ← 确认应答，关键！
//	[客户端收到 B9 后才真正发] C→S 0x99 2D <u32 序号>   （序号 1-based）
//	S→C 0x08 <u16 map><u16 x><u16 y>07    45~65ms 内直接下发目的地
//
// ⚠️ 收到 22 04 必须回 0xB9，客户端才会发 2D；不回则客户端卡住、反复只发 22 04
//（本服 20:27~20:48 多次实测）。0xB9 的 u32 是**玩家自己的账号 jyid**：
// 20:55 官服登录帧 `0x01 ... 76 8D 01 00` 与 B9 `21 76 8D 01 00 04` 中的一致。
// 2026-12-09 第一次补 B9 时照抄了官服 jyid，与本服账号不符，
// 客户端拿别人的实体 ID 切自己窗口状态 → 关窗。必须改用 c.account 动态构造。
//
// 客户端 B9 handler (FUN_0067ff2c) 的 0x21 走 FUN_006c13f4 的 '!' 分支，
// 解析「u32 实体 ID + 模式字节」做实体/窗口状态切换；模式 04 是本流程用的值。
//
// 与传送员的关键区别：传送员是服务端回 0x7D 菜单、客户端自己算好目的地再回 0x08；
// 飞天行空请求里**只有序号**，服务端必须自己查表下发 0x08。
//
// 三次样本（序号 → NPC → 0x08）：
//
//	1      張希熙   F1 0A BD 00 F9 0C 07  → map 2801 (189, 3321)
//	9      武術大師 F0 0A AA 01 90 06 07  → map 2800 (426, 1680)
//	0x26=38 柴火商   F1 0A 17 10 07 07 07  → map 2801 (4119, 1799)
//
// 三个坐标与客户端 cityportals.dat 逐字节吻合；该表已导出到 data/飞天行空.csv。
// 末字节 07 三次恒定（与 0x5D 换图的 01/05 不同），照抄真帧。
//
// Note: 0x61/0xBA/0xBD 等场景数据帧是官服换图时顺带发的，
// 我们的 sendSceneEntry 沿用既有落地序列，不凭空造这些帧。

import (
	"encoding/binary"
	"time"

	"jyserver/internal/jyproto"
)

// feitianAckDelay 对齐官服传送确认应答延迟（20:55 抓包 127ms，17:41 三次 48~107ms）。
const feitianAckDelay = 120 * time.Millisecond

// feitianAckMode 是传送确认应答 B9 的模式字节，官服四次样本恒为 04。
const feitianAckMode byte = 0x04

// buildFeitianAck 构造传送确认应答 0xB9 21 <u32 jyid> 04。
// 关键：u32 必须是**当前玩家账号**（不是抓包里的固定值），否则客户端切错实体状态、直接关窗。
func buildFeitianAck(jyid uint32) []byte {
	p := make([]byte, 6)
	p[0] = 0x21
	binary.LittleEndian.PutUint32(p[1:5], jyid)
	p[5] = feitianAckMode
	return p
}

// feitianRequestArgs 是玩家点「传送」按钮后发的 `22 04` 精确载荷。
// 0x22 = 功能号，0x04 = 动作；四次样本（含切到「买卖」分类那次）完全相同，
// 不携带目标序号——目标由后续的 2D 帧给出。
var feitianRequestArgs = []byte{0x22, 0x04}

// cmdFeitianAck 是传送确认应答命令字 0xB9（与场景/商店的 B9 共用命令字，靠载荷首字节区分）。
const cmdFeitianAck byte = 0xB9

// feitianSelectSub 是选目标请求的首字节。
const feitianSelectSub byte = 0x2D

// feitianLandingFlag 是飞天行空 0x08 的末字节，官服三次真帧都是 07。
const feitianLandingFlag byte = 0x07

// handleFeitian99 处理 C→S 0x99。
func handleFeitian99(c *Conn, args []byte) {
	if len(args) == 0 {
		c.log.Debugf("[#%d] 飞天行空 0x99 空载荷，忽略", c.id)
		return
	}

	switch args[0] {
	case feitianRequestArgs[0]:
		// 玩家点了「传送」按钮：开窗/选点都是客户端本地做的，这里才第一次到服务端。
		// 必须回 0xB9（用玩家自己的 jyid），客户端才会发 2D 带出目标序号。
		// 异步延迟对齐官服 ~120ms 时序，不阻塞读循环。
		c.mu.Lock()
		jyid := c.account
		c.mu.Unlock()
		c.log.Debugf("[#%d] 飞天行空传送请求 %s → 延迟回 0xB9 jyid=%d", c.id, jyproto.Hex(args), jyid)
		go func() {
			time.Sleep(feitianAckDelay)
			if err := c.send(cmdFeitianAck, buildFeitianAck(jyid)); err != nil {
				c.log.Debugf("[#%d] 飞天行空传送确认应答发送失败：%v", c.id, err)
			}
		}()
		return

	case feitianSelectSub:
		if len(args) < 5 {
			c.log.Debugf("[#%d] 飞天行空选目标请求太短（%d 字节）：%s", c.id, len(args), jyproto.Hex(args))
			return
		}
		seq := binary.LittleEndian.Uint32(args[1:5])
		if setup.tables == nil || len(setup.tables.FeitianTargets) == 0 {
			c.log.Errorf("[#%d] 飞天行空序号 %d：目标表未加载，无法传送", c.id, seq)
			return
		}
		t := setup.tables.FeitianTargets[seq]
		if t == nil {
			c.log.Infof("[#%d] 飞天行空序号 %d 不在表中（共 %d 条），忽略",
				c.id, seq, len(setup.tables.FeitianTargets))
			return
		}
		c.log.Infof("[#%d] 飞天行空序号 %d「%s」→ 地图 %d (%d,%d)",
			c.id, seq, t.Name, t.MapID, t.X, t.Y)
		c.sendSceneEntry(t.MapID, t.X, t.Y, feitianLandingFlag)

	case recycleSub:
		// 同一个 0x99 命令字，私服里「飞天行空」和「回收」共用，靠首字节分流。
		handleRecycle23(c, args)

	default:
		c.log.Debugf("[#%d] 飞天行空 0x99 未知子命令 0x%02X：%s", c.id, args[0], jyproto.Hex(args))
	}
}
