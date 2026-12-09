package main

import (
	"encoding/binary"

	"jyserver/internal/jyevents"
	"jyserver/internal/jyproto"
)

// 商店协议（官服 shop_tp 抓包实测）：
//
//	C→S 0x09  请求商品列表：u16 商店/商人 id │ u32 会话 id │ u8 ?
//	S→C 0x09  商品列表：  u8 0 │ 重复 { u32 物品id │ u32 价格 }（1 + 8N 字节）
//	S→C 0x1B  空包（列表结束标记）
//	C→S 0x0A  购买：      u32 物品id │ u32 数量
//	S→C 0x0A  购买回执：  u8 状态(03=成功) │ u32 物品id │ u32 余数
//	S→C 0xB9  u8 02 │ u16 0x0194 │ u8 08
//	C→S 0x2B  关闭商店（空）
//	C→S 0x6F  选择 NPC 菜单项（17 字节）

// shopItem 是一件商品。
type shopItem struct {
	ID    uint32
	Price uint32
}

// shopCatalog 是当前商品表。
//
// 默认值直接取自官服那次抓包（古墓派附近的杂货铺，20 件），
// 其中 0x80E9 就是"水"，标价 2 —— 与实测购买记录一致。
var shopCatalog = []shopItem{
	{0x9089, 40}, {0x908A, 50}, {0x908B, 60}, {0x792F, 7}, {0x7934, 5},
	{0x791A, 10}, {0x80E9, 2}, {0xAFCF, 20}, {0xAFD2, 20}, {0xAFC9, 20},
	{0xAFCA, 20}, {0x6D78, 50}, {0x6D75, 100}, {0xAFCE, 20}, {0xAFD5, 20},
	{0xAFD6, 20}, {0xAFCB, 20}, {0xAFCC, 20}, {0x6D8B, 60}, {0x6D8F, 200},
}

// buildShopList09 构造 S→C 0x09 的商品列表。
func buildShopList09(items []shopItem) []byte {
	out := make([]byte, 1+8*len(items))
	out[0] = 0
	for i, it := range items {
		binary.LittleEndian.PutUint32(out[1+i*8:], it.ID)
		binary.LittleEndian.PutUint32(out[1+i*8+4:], it.Price)
	}
	return out
}

// parseShopList09 解析 S→C 0x09（自检/测试用）。
func parseShopList09(p []byte) []shopItem {
	var out []shopItem
	for i := 1; i+8 <= len(p); i += 8 {
		out = append(out, shopItem{
			ID:    binary.LittleEndian.Uint32(p[i:]),
			Price: binary.LittleEndian.Uint32(p[i+4:]),
		})
	}
	return out
}

// handleShop09 处理 C→S 0x09 —— 客户端请求商品列表。
func handleShop09(c *Conn, args []byte) {
	var shopID uint16
	if len(args) >= 2 {
		shopID = binary.LittleEndian.Uint16(args)
	}
	list, who := shopFor(shopID)
	if who == "" {
		who = "内置默认"
	}
	c.log.Infof("[#%d] 商店 %d（%s）→ %d 件商品", c.id, shopID, who, len(list))
	if err := c.send(0x09, buildShopList09(list)); err != nil {
		c.log.Errorf("[#%d] 回 0x09 失败: %v", c.id, err)
		return
	}
	_ = c.send(0x1B, nil) // 列表结束标记

	// 住店不走这里：客户端选「住宿」后自己发 0x57 三步握手，见 rest.go。
}

// handleBuy0A 处理 C→S 0x0A —— 购买。
func handleBuy0A(c *Conn, args []byte) {
	if len(args) < 8 {
		c.log.Infof("[#%d] 购买 0x0A 太短: %s", c.id, jyproto.Hex(args))
		return
	}
	itemID := binary.LittleEndian.Uint32(args)
	want := binary.LittleEndian.Uint32(args[4:])

	_, _ = shopFor(0) // 保持签名一致（购买按默认目录查价，够用）
	var price uint32
	found := false
	for _, it := range shopCatalog {
		if it.ID == itemID {
			price, found = it.Price, true
			break
		}
	}
	c.log.Infof("[#%d] 购买请求 0x0A 物品=%d 数量=%d（标价 %d，在售=%v）",
		c.id, itemID, want, price, found)

	// 记账：写进事件状态（存档会持久化）
	c.mu.Lock()
	if c.evState == nil {
		c.evState = jyevents.NewState()
	}
	c.evState.Items[int(itemID)] += int(want)
	got := c.evState.Items[int(itemID)]
	c.mu.Unlock()
	c.saveItem(int(itemID), got)

	// 回执：03 物品id 00000000（03 = 成功；官服样本第三字段为 0）
	ack := make([]byte, 9)
	ack[0] = 0x03
	binary.LittleEndian.PutUint32(ack[1:], itemID)
	if err := c.send(0x0A, ack); err != nil {
		c.log.Errorf("[#%d] 回 0x0A 失败: %v", c.id, err)
		return
	}
	_ = c.send(0xB9, []byte{0x02, 0x94, 0x01, 0x08})

	// 0x0A 回执已经让客户端把物品写进背包数组，但不会重画物品窗口
	// （私服购买成功后紧跟着发的就是 0x1B，见 itemrefresh.go）。
	// 注意 0x1B 只是给这几件打「新物品」位，不会让已打开的窗口重排格子；
	// 客户端这一层没给服务端任何入口，所以只在日志里留一句提醒。
	// 耐久按物品表取：客户端在 0x0A 里入包用的也是物品表的值，两边同源才对得上。
	if n := int(want); n > 0 && n <= maxItemRefreshRecords {
		if err := c.sendItemRefresh(itemRefreshEntries(itemID, loginItemDurability(itemID), n)); err != nil {
			c.log.Errorf("[#%d] 购买后发 0x1B 新物品标记失败: %v", c.id, err)
		}
	}
	if int(want) >= bagReopenHintMinItems {
		c.log.Infof("[#%d] 已回购买成功：物品 %d ×%d —— %s", c.id, itemID, want, bagReopenHint)
	} else {
		c.log.Infof("[#%d] 已回购买成功：物品 %d ×%d", c.id, itemID, want)
	}
}
