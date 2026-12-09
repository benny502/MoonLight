package main

// S→C / C→S 0x99「飞天行空」——官服真帧定案（2026-12-09 17:41~17:43 抓包）。
//
// 飞天行空是城镇/门派快捷栏里的 NPC 快速传送：按分类列出 NPC，点选后传到目标身边。
// 三次实抓的帧序完全一致：
//
//	C→S 0x99 22 04                      开窗请求（2 字节）
//	S→C 0xB9 21 76 8D 01 00 04          开窗应答；缺这一帧客户端不会发 2D
//	  分类切换纯客户端本地，也不发任何上行包
//	C→S 0x99 2D <u32 序号>              选目标（序号 1-based）
//	S→C 0x08 <u16 map><u16 x><u16 y>07  45~65ms 内直接下发目的地
//
// 开窗应答在 feitian_final.log 的三次开窗后都出现，freshacct_final.log
// 的新号抓包里更是唯一一帧：17:47:27.762 开窗 → .810 0xB9 → 17:47:31.442 发 2D。
// 本服此前「开窗不应答」的假设是错的，导致客户端停在开窗态、点击无上行包。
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

	"jyserver/internal/jyproto"
)

// feitianOpenArgs 是开窗请求 `22 04` 的精确载荷。
// 0x22 = 功能号，0x04 = 打开；三个样本（含切到「买卖」分类那次）完全相同，
// 说明它不携带分类参数，服务端不需要按它做分支。
var feitianOpenArgs = []byte{0x22, 0x04}

// feitianOpenAckB9 是开窗后必须回的 0xB9，四次官服样本逐字节一致
// （feitian_final.log 三次 + freshacct_final.log 新号一次）。
// 注意不是 0x99 应答：命令字仍是 B9，只是载荷固定为这 6 字节。
var feitianOpenAckB9 = []byte{0x21, 0x76, 0x8D, 0x01, 0x00, 0x04}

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
	case feitianOpenArgs[0]:
		// 开窗：列表由客户端本地 cityportals.dat 提供，但必须回 0xB9 解锁帧。
		// 缺这一帧时客户端停在开窗态，点条目不会发 0x99 2D（本服实测 4 次开窗全无 2D）。
		c.log.Debugf("[#%d] 飞天行空开窗请求 %s → 回 0xB9 解锁帧", c.id, jyproto.Hex(args))
		_ = c.send(0xB9, feitianOpenAckB9)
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

	default:
		c.log.Debugf("[#%d] 飞天行空 0x99 未知子命令 0x%02X：%s", c.id, args[0], jyproto.Hex(args))
	}
}
