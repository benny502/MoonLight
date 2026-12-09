package main

// S→C 0x1B 物品「新入包」标记帧。
//
// 结论先行（2026-12-09 反汇编定案）：**没有任何服务端帧能让已打开的物品窗口重排格子。**
// 这一帧的真实作用是给刚入包的记录打「新物品」标记，不是刷新界面。
// 别再把它当刷新帧用 —— 玩家必须关掉物品栏再打开，格子才会按新的物品数重建。
//
// 证据一：0x77 完全不碰界面。
//
//	0x77 的处理器 FUN_00665a88 落到 FUN_0080c34c，后者只写五张 11 字节记录表
//	（基址 ctx+0x1F8 / 0x1819 / 0x2E3A / 0x445B / 0x5B33，计数在
//	ctx+0xF8 / 0x100 / 0x108 / 0x110 / 0x118），函数体内零界面调用。
//
// 证据二：0x1B 只置标记位，不新建记录、不重画。
//
//	FUN_00668b9c 先调 FUN_007fd168 把五张表所有记录的 (rec+6) &= 0x7F（清「新」位），
//	再逐条调 FUN_0080a354：按 (rec+0=id 低 16, rec+2=id 高 16, rec+4=耐久) 匹配，
//	命中就 `or byte [rec+6], 0x80` 并把 4 字节附加写到 rec+7..10。
//	全程没有新增记录，也没有任何列表控件的 Add/重排调用。
//
// 证据三：记录布局与 0x77 载荷一一对应，可交叉验证上面的字段偏移。
//
//	rec+0..5 = <u16 id><u16 id高><u8 耐久><u8 数量>，正好等于 0x77 的 6 字节载荷；
//	rec+6 位 0x80 = 「新物品」标记；rec+7..10 = u32 附加。
//
// 私服同样无解（不是我们没找到）：
//   - 辅助.ecode:4052 `物品保存加发封包` 只发 `F5 B3 0B 00 77 <u32 id><耐久> 01`，**不带 0x1B**；
//   - 窗口1程序集.ecode 批量购买分支里留着注释「批量购买，需重登后显示！」。
//
// 所以批量入包后服务端不做补救，只在日志里留一句说明（itemuse.go 的 bagReopenHint）。
//
// 仍然保留本帧的原因：它把刚发的几件标成「新」，玩家重开窗口时能一眼看出哪些是新拿的；
// 且与私服购买成功后的行为一致（窗口1程序集.ecode:4430 / 4511）：
//
//	物品刷新成功封包 = Σ (" " + 物品ID四字节 + 物品耐久单字节 + " 00 00 00 00")
//	物品刷新封包 = "F5 B3 44 00 1B " + 包内容
//	物品刷新封包 = F5封包长度替换 (物品刷新封包)
//	发送数据 (物品刷新封包, 取回客户)
//
// 即**长包 0x1B**，载荷 = N × 9 字节 `<u32 itemID><u8 耐久><u32 附加>`，每条前进 9 字节。
// 空载荷 `F4 44 04 1B` 是私服的「购买失败」分支（窗口1程序集.ecode:4405 / 4484），
// 语义 = 本次没有新增；所以本文件在没有任何条目时**不发**空包，
// 避免与 shop.go 里那条列表结束标记混在一起。

import (
	"encoding/binary"
)

// cmdItemRefresh1B 是物品列表刷新命令字。
const cmdItemRefresh1B = 0x1B

// itemRefreshExtraDefault 是记录尾 4 字节的取值。
//
// 私服三个样本：单件购买 `00 00 00 00`、批量购买 `02 00 00 00`、
// 硬编码示例里还有 `0C 00 00 00`。语义未定案，取最常见的 0
// （单件购买是玩家实际最常走的路径）。
const itemRefreshExtraDefault uint32 = 0

// maxItemRefreshRecords 是单帧最多带多少条记录。
// 私服的背包硬上限是 499（窗口1程序集.ecode:4439「身上总数超过499」），照抄这个数。
const maxItemRefreshRecords = 499

// itemRefreshEntry 是 0x1B 载荷里的一条记录。
type itemRefreshEntry struct {
	ItemID uint32 // 物品 id（u32 小端）
	Dura   byte   // 耐久（单字节，与 0x77 的第 5 字节同源）
	Extra  uint32 // 尾部 4 字节，语义未定案
}

// buildItemRefreshPayload 把记录列表拼成 0x1B 的载荷：每条 9 字节。
//
// 回归锚点（私服窗口1程序集.ecode:4357 的硬编码帧）：
//
//	F5 B3 0E 00 1B C9 AF 00 00 3C 0C 00 00 00
//	→ 长包、总长 0x000E=14、cmd=1B、一条记录 {id=0x00AFC9, 耐久=0x3C, 附加=0x0C}
func buildItemRefreshPayload(items []itemRefreshEntry) []byte {
	out := make([]byte, 0, 9*len(items))
	for _, it := range items {
		out = append(out,
			byte(it.ItemID), byte(it.ItemID>>8), byte(it.ItemID>>16), byte(it.ItemID>>24),
			it.Dura,
			byte(it.Extra), byte(it.Extra>>8), byte(it.Extra>>16), byte(it.Extra>>24),
		)
	}
	return out
}

// parseItemRefreshPayload 反向解析 0x1B 载荷（自检/测试用）。
func parseItemRefreshPayload(p []byte) []itemRefreshEntry {
	var out []itemRefreshEntry
	for i := 0; i+9 <= len(p); i += 9 {
		out = append(out, itemRefreshEntry{
			ItemID: binary.LittleEndian.Uint32(p[i:]),
			Dura:   p[i+4],
			Extra:  binary.LittleEndian.Uint32(p[i+5:]),
		})
	}
	return out
}

// sendItemRefresh 发一帧 0x1B，把刚入包的记录标成「新物品」。
//
// 注意它**不会**让已打开的物品窗口重排格子（见文件头定案），
// 玩家想看见新物品只能自己关窗重开，服务端这边只写日志（bagReopenHint）。
//
// 条目超过 maxItemRefreshRecords 时拆成多帧，每帧之间不插延迟：
// 0x77 的连发实测没有问题（早期「丢帧」是内存扫描步长写错造成的误判），
// 本帧同理，而且它只置位不改状态，重复发也无副作用。
func (c *Conn) sendItemRefresh(items []itemRefreshEntry) error {
	if len(items) == 0 {
		return nil
	}
	if !cfg.ItemRefresh1B {
		c.log.Debugf("[#%d] item_refresh_1b=0，跳过 0x1B 新物品标记（%d 条）", c.id, len(items))
		return nil
	}
	sent := 0
	for start := 0; start < len(items); start += maxItemRefreshRecords {
		end := start + maxItemRefreshRecords
		if end > len(items) {
			end = len(items)
		}
		if err := c.sendLong(cmdItemRefresh1B, buildItemRefreshPayload(items[start:end])); err != nil {
			return err
		}
		sent += end - start
	}
	c.log.Infof("[#%d] 已发 0x1B 新物品标记：%d 条", c.id, sent)
	return nil
}

// itemRefreshEntries 把「同一件物品 × n，耐久为 dura」摊成记录列表。
// 客户端背包不按 itemID 堆叠，一件一条记录，所以必须摊平。
//
// dura 必须与「客户端入包时存下的那个字节」一致，否则客户端按
// (id 低16, id 高16, 耐久) 逐字段比对时匹配不到，标记会静默失效（不报错、不生效）。
func itemRefreshEntries(id uint32, dura byte, n int) []itemRefreshEntry {
	if n <= 0 {
		return nil
	}
	out := make([]itemRefreshEntry, 0, n)
	for i := 0; i < n; i++ {
		out = append(out, itemRefreshEntry{
			ItemID: id,
			Dura:   dura,
			Extra:  itemRefreshExtraDefault,
		})
	}
	return out
}
