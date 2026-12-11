package main

import (
	"encoding/binary"
	"sort"

	"jyserver/internal/jyevents"
	"jyserver/internal/jyproto"
)

// 商店协议（官服 shop_tp 抓包实测 + 私服 窗口1程序集.ecode:4282「购买物品」）：
//
//	C→S 0x09  请求商品列表：u16 商店/商人 id │ u32 会话 id │ u8 ?
//	S→C 0x09  商品列表：  u8 0 │ 重复 { u32 物品id │ u32 价格 }（1 + 8N 字节）
//	S→C 0x1B  空包（列表结束标记）
//	C→S 0x0A  购买：      重复 { u32 物品id │ u32 价格 }（8 字节一件，可多件）
//	S→C 0x0A  购买回执：  重复 { u8 01 │ u32 物品id │ u32 剩余金钱 }（9 字节一件）
//	S→C 0x7B  金钱绝对值刷新
//	S→C 0xB9  u8 02 │ u16 0x0194 │ u8 08
//	S→C 0x1B  新物品标记（N × 9 字节）
//	S→C 0x1A  左上通知：「购买成功！」/「钱不够！」
//	C→S 0x2B  关闭商店（空）
//	C→S 0x6F  选择 NPC 菜单项（17 字节）
//
// ⚠️ **0x0A 的第二个 u32 是价格，不是数量**（2026-12-09 定案）。
// 私服 `窗口1程序集.ecode:4376` 明确把它读成 `物品金钱[i]`，紧接着 4406 用它做
// `金钱 - 物品金钱10[k] < 0` 的判定、4412 用它扣钱。客户端就是把自己在 0x09 里
// 收到的价格原样回传（本服日志 23:38:57 下发 `22 79 00 00 F4 01 00 00`，
// 23:39:09 上行一模一样），所以**一次购买只买一件，买 N 件就是 N 组 8 字节**。
//
// 旧实现把它当数量、不校验也不扣钱，导致客户端拿回执里「剩余金钱 = 0」判定成
// 钱不够（玩家身上 110000 买 500 的鸡腿照样弹「钱不够」）。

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
	// 记住这张表：随后的 0x0A 只带物品 id + 客户端报价，不带商店 id，
	// 只能按「刚打开的那个商店」核价（私服靠全局商品表校验，本服按店核更严）。
	c.shopID = shopID
	c.log.Infof("[#%d] 商店 %d（%s）→ %d 件商品", c.id, shopID, who, len(list))
	if err := c.send(0x09, buildShopList09(list)); err != nil {
		c.log.Errorf("[#%d] 回 0x09 失败: %v", c.id, err)
		return
	}
	if cfg.ShopSellList1B {
		c.sendShopSellList1B()
	} else {
		_ = c.send(0x1B, nil) // 列表结束标记（旧行为，卖出页看不到持有物）
	}

	// 住店不走这里：客户端选「住宿」后自己发 0x57 三步握手，见 rest.go。
}

// sendShopSellList1B 打开商店后随商品列表下发一条带背包物品的 0x1B 长包。
//
// 私服 `窗口1程序集.ecode:4351-4357` 回 0x09 商品列表时紧接着拼了一条
// `F5 B3 0E 00 1B <9字节>` 并再单独发一条；本服以前只发空 `F4 44 04 1B`，
// 结果商店「卖出」页不显示玩家持有的东西。
//
// 0x1B 载荷每条 9 字节 `<u32 id><u8 耐久><u32 附加>`：
//   - 耐久必须与 0x77 入包时一致，否则客户端按 (id低16,id高16,耐久) 匹配不到；
//   - 附加写进 rec+7..10，卖出页显示的是**该物品的卖出价**。
//
// 私服样本两条记录分别是寿桃 31007（装备表价格 4，耐久 50，附加 2）和
// 钓竿 45001（装备表价格 20，耐久 60，附加 12）：附加 = 价格 × 60%，
// 与 `宝典.txt`「交易之道 60%~90%」的起始档一致。旧实现把附加当数量写，
// 卖出页虽然能显示条目，但按钮本地状态机拿不到正确价格，点击后直接关窗、不发卖出请求。
//
// 与「购买成功后打新物品位」不同（那里按件摊平）：卖出页这里严格照私服样本，
// **每种物品一条记录、附加字段 = 该物品卖出价**。
func (c *Conn) sendShopSellList1B() {
	if c.evState == nil {
		_ = c.send(0x1B, nil)
		return
	}

	type itemStack struct {
		id    uint32
		count int
	}
	c.mu.Lock()
	stacks := make([]itemStack, 0, len(c.evState.Items))
	for id, n := range c.evState.Items {
		if n <= 0 || id <= 0 || id > 0xFFFF {
			continue
		}
		stacks = append(stacks, itemStack{uint32(id), n})
	}
	c.mu.Unlock()
	sort.Slice(stacks, func(i, j int) bool { return stacks[i].id < stacks[j].id })

	entries := make([]itemRefreshEntry, 0, len(stacks))
	for _, stack := range stacks {
		if len(entries) >= maxItemRefreshRecords {
			break
		}
		entries = append(entries, itemRefreshEntry{
			ItemID: stack.id,
			Dura:   loginItemDurability(stack.id),
			Extra:  loginItemSellPrice(stack.id), // 卖出页读 rec+7..10 当卖出价
		})
	}

	if len(entries) == 0 {
		_ = c.send(0x1B, nil)
		return
	}
	// 一次发一条长包（私服同款）。背包上限 499，单帧装得下。
	if err := c.sendLong(cmdItemRefresh1B, buildItemRefreshPayload(entries)); err != nil {
		c.log.Errorf("[#%d] 商店卖出页 0x1B 下发失败: %v", c.id, err)
		return
	}
	c.log.Infof("[#%d] 商店卖出页：下发 %d 条背包物品（0x1B 长包，附加=卖出价）", c.id, len(entries))
}

// loginItemSellPrice 算卖出页 0x1B 附加字段（卖出价）。
//
// 私服两条样本：寿桃 31007 价格 4 → 附加 2，钓竿 45001 价格 20 → 附加 12，
// 都是装备表价格的 60%（`宝典.txt`：交易之道 60%~90%，每 10 级升一档）。
// 这里先按起始档 60% 发，等级加成以后确证了再补；查不到价格时发 0。
// 另加最低 1 两：装备表里 17408 件可交易物品有 17135 件价格写成 1，
// 60% 向下取整为 0；客户端卖出页 0x1B 附加价为 0 时点击物品无反应
// （2026-12-11 木剑 12048 实测，木刀 11001 价 100→60 可卖），所以给个下限。
func loginItemSellPrice(itemID uint32) uint32 {
	if setup.tables == nil {
		return 0
	}
	eq := setup.tables.Equipment[itemID]
	if eq == nil || eq.Price == 0 {
		return 0
	}
	v := uint64(eq.Price) * 3 / 5
	if v == 0 {
		v = 1
	}
	if v > 0xFFFFFFFF {
		return 0xFFFFFFFF
	}
	return uint32(v)
}

// buyLine 是 0x0A 里的一件商品（8 字节一组）。
//
// price 是客户端按 0x09 商品表回传的单价，**不是数量**。
// 服务端核价优先用自己下发的价（同一张表，理应一致），
// 只有物品不在当前商店表里时才退回客户端报价并记日志。
type buyLine struct {
	ID    uint32
	Price uint32
}

// parseBuy0A 把 0x0A 载荷按 8 字节切成若干件商品。
func parseBuy0A(args []byte) []buyLine {
	out := make([]buyLine, 0, len(args)/8)
	for i := 0; i+8 <= len(args); i += 8 {
		out = append(out, buyLine{
			ID:    binary.LittleEndian.Uint32(args[i:]),
			Price: binary.LittleEndian.Uint32(args[i+4:]),
		})
	}
	return out
}

// buildBuyAck0A 构造购买回执：每件 9 字节 <u8 01><u32 物品id><u32 剩余金钱>。
//
// 首字节对齐私服 `窗口1程序集.ecode:4414`（`" 01 " + 物品名称[k] + " " + 四字节十转十六(金钱)`）。
// 末字段是**扣款后的余额**，不是本次花费 —— 客户端拿它回写自己的金钱字段，
// 旧实现固定发 0，客户端当成「余额 0」，于是 110000 买 500 的东西也弹「钱不够」。
func buildBuyAck0A(recs []buyAckRec) []byte {
	out := make([]byte, 0, 9*len(recs))
	for _, r := range recs {
		out = append(out, 0x01)
		out = binary.LittleEndian.AppendUint32(out, r.ItemID)
		out = binary.LittleEndian.AppendUint32(out, uint32(r.Money))
	}
	return out
}

// buyAckRec 是回执里的一条：物品 id + 扣款后余额。
type buyAckRec struct {
	ItemID uint32
	Money  int
}

// handleBuy0A 处理 C→S 0x0A —— 购买。
//
// 帧序对齐私服（`窗口1程序集.ecode:4401-4430`）：
//
//	核价/核余额 → 扣钱+入包 → 0x7B 金钱 → 0x0A 回执 → 0x1B 新物品 → 0x1A「购买成功！」
//
// 钱不够时只发 0x1A「钱不够！」+ 空 0x1B，**不发 0x0A 回执**、不入包、不扣钱
// （私服 4406-4409 同序）。
func handleBuy0A(c *Conn, args []byte) {
	// 官服卖出流程里，客户端在收到 0x34/0x7B 后会发一条**空 0x0A** 请求提交，
	// 服务端必须原样回一条空 0x0A，客户端才会把这笔交易真正落进背包记录表。
	// 旧实现把它当「购买包太短」丢掉，结果账本扣了、卖出页也刷新了，
	// 唯独背包窗口仍保留了卖掉的东西（关窗重开也不变）。
	if len(args) == 0 {
		if err := c.send(cmdBuy0A, nil); err != nil {
			c.log.Errorf("[#%d] 卖出后空 0x0A 应答失败: %v", c.id, err)
		} else {
			c.log.Debugf("[#%d] 卖出提交确认：已回空 0x0A", c.id)
		}
		return
	}
	if len(args) < 8 {
		c.log.Infof("[#%d] 购买 0x0A 太短: %s", c.id, jyproto.Hex(args))
		return
	}
	if len(args)%8 != 0 {
		c.log.Infof("[#%d] 购买 0x0A 长度 %d 不是 8 的整数倍，按 8 字节分组截断", c.id, len(args))
	}
	lines := parseBuy0A(args)
	if len(lines) == 0 {
		return
	}

	// 按「客户端刚打开的那个商店」的商品表核价（0x09 下发的就是这张表）。
	list, who := shopFor(c.shopID)
	for i := range lines {
		p, ok := shopPriceOf(list, lines[i].ID)
		if !ok {
			c.log.Infof("[#%d] 购买 0x0A 物品=%d 不在商店 %d（%s）的商品表里，改用客户端报价 %d",
				c.id, lines[i].ID, c.shopID, who, lines[i].Price)
			p = lines[i].Price
		}
		lines[i].Price = p
	}

	// 逐件累加：私服是逐件判定「金钱 - 单价 < 0」，任何一件不够就整单失败。
	need := 0
	for _, l := range lines {
		need += int(l.Price)
	}
	if money := c.curMoney(); money < need {
		c.log.Infof("[#%d] 购买 0x0A 钱不够：共需 %d 两，现有 %d 两（商店 %d %s）",
			c.id, need, money, c.shopID, who)
		c.sendSysText("钱不够！")
		// 私服失败分支同样发一条空 0x1B（窗口1程序集.ecode:4407 `F4 44 04 1B`）：
		// 空载荷 = 本次没有新增，客户端据此清掉「新物品」标记，不会重画窗口。
		_ = c.send(cmdItemRefresh1B, nil)
		return
	}

	// 扣钱 + 入包放同一锁段，避免 tick/其它协程读到半更新状态。
	c.mu.Lock()
	if c.evState == nil {
		c.evState = jyevents.NewState()
	}
	if !c.moneyInit {
		c.moneyNow = int(setup.money)
		c.moneyInit = true
	}
	recs := make([]buyAckRec, 0, len(lines))
	counts := make(map[int]int, len(lines))
	refresh := make([]itemRefreshEntry, 0, len(lines))
	for _, l := range lines {
		c.moneyNow -= int(l.Price)
		c.evState.Items[int(l.ID)] += 1
		c.evState.Attrs["金钱"] = c.moneyNow
		counts[int(l.ID)] = c.evState.Items[int(l.ID)]
		recs = append(recs, buyAckRec{ItemID: l.ID, Money: c.moneyNow})
		refresh = append(refresh, itemRefreshEntry{
			ItemID: l.ID,
			Dura:   loginItemDurability(l.ID),
			// 卖出页的「卖出」按钮读记录尾 4 字节当卖出价：写 0 时按钮不激活，
			// 买完当场点卖出没反应（关窗重开走 0x09 发正确价才能卖）。
			// 与 sendShopSellList1B / 官服卖出页同源，买完即可直接卖。
			Extra: loginItemSellPrice(l.ID),
		})
	}
	money := c.moneyNow
	c.mu.Unlock()

	c.saveItems(counts)
	c.saveAttr("金钱", money)

	// 私服先 `改变自身属性("金钱")` 再发回执（4413 在 4418 之前），客户端靠这条刷金钱显示。
	if err := c.sendAttrRefresh(map[string]int{"金钱": money}); err != nil {
		c.log.Errorf("[#%d] 购买后发 0x7B 金钱失败: %v", c.id, err)
	}
	if err := c.send(0x0A, buildBuyAck0A(recs)); err != nil {
		c.log.Errorf("[#%d] 回 0x0A 失败: %v", c.id, err)
		return
	}
	_ = c.send(0xB9, []byte{0x02, 0x94, 0x01, 0x08})

	// 0x0A 回执已经让客户端把物品写进背包数组，但不会重画物品窗口
	// （私服购买成功后紧跟着发的就是 0x1B，见 itemrefresh.go）。
	// 注意 0x1B 只是给这几件打「新物品」位，不会让已打开的窗口重排格子；
	// 客户端这一层没给服务端任何入口，所以只在日志里留一句提醒。
	// 耐久按物品表取：客户端在 0x0A 里入包用的也是物品表的值，两边同源才对得上。
	if len(refresh) <= maxItemRefreshRecords {
		if err := c.sendItemRefresh(refresh); err != nil {
			c.log.Errorf("[#%d] 购买后发 0x1B 新物品标记失败: %v", c.id, err)
		}
	}
	// 私服最后一条是左上通知「购买成功！」（窗口1程序集.ecode:4431）。
	c.sendSysText("购买成功！")

	if len(lines) >= bagReopenHintMinItems {
		c.log.Infof("[#%d] 已回购买成功：%d 件，余 %d 两 —— %s", c.id, len(lines), money, bagReopenHint)
	} else {
		c.log.Infof("[#%d] 已回购买成功：%d 件，余 %d 两", c.id, len(lines), money)
	}
}

// shopPriceOf 在商品表里查单价。
func shopPriceOf(list []shopItem, id uint32) (uint32, bool) {
	for _, it := range list {
		if it.ID == id {
			return it.Price, true
		}
	}
	return 0, false
}
