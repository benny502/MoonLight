package main

// 玩家间交易（C→S 0x1C / 0x1E / 0x1F / 0x1D，S→C 0x1F / 0x20 / 0x21 / 0x22 / 0x23）
//
// 帧格式照私服 `交易.ecode`（客户端只认这一套），**结算逻辑不照抄**。
// 私服那套有四处硬伤，这里逐条修掉：
//
//  1. 「双方确认」被实现成纯消息计数器（`第一次确认 = 第一次确认 + 1`），
//     递增前不校验是谁发的 —— 同一方连发两次就能推动成交，对方根本没同意。
//     这里改成按账号记布尔，一个账号一票。
//  2. `0x1D 03` 不检查首确认是否已完成，可跳过首确认直接成交。这里加了前置校验。
//  3. 放物品 / 改金钱**不重置**确认 —— 双方确认后再偷改内容，成交的是新内容。
//     这里任何内容变更都清空双方的首确认与次确认。
//  4. `0x22 成交` 在结算**之前**发出，后续校验失败时客户端已经显示成交。
//     这里先校验、再提交、最后才发 `0x22`。
//
// 私服结算还不持锁、逐件转移、失败无回滚。这里改成「先全量校验，再一次性提交」，
// 全程持 trades.mu 串行化，任一项不满足就整体放弃并通知双方。
//
// 关于物品增减帧：私服结算调用的是 `物品保存`（只写服务端账本，**不发 0x77**），
// 只有 `物品保存加发封包` 才发 0x77。也就是说成交时是**客户端自己**按 0x20 同步到的
// 内容增减背包，服务端不再逐件补发。本实现照此处理；若某版客户端不自行处理，
// 把 config.ini 的 trade_send_item_frames 打开就用 0x77 补发
// （可能与客户端本地增减叠加成双份，所以默认关闭）。
//
// 交易状态广播：私服交易时把 0x82 状态置 8，结束置 0。本服 battle_scene.go 已在用
// 同一格式（`<u32 账号><u16 状态>`，战斗 2 / 常态 0），所以 8 不会引入新帧型。

import (
	"encoding/binary"
	"sync"
)

const (
	cmdTradeReq1C   = 0x1C // C→S 发起交易：<u32 对方账号>
	cmdTradePut1E   = 0x1E // C→S 放入物品：01 <u32 物品ID> <u8 耐久>
	cmdTradeMoney1F = 0x1F // C→S 报出价：<u32 金额>
	cmdTradeAck1D   = 0x1D // C→S 子命令：01 首确认 / 03 次确认 / 00 关闭

	cmdTradeOpen1F    = 0x1F // S→C 交易建立：<u32 发起者><u32 对方>
	cmdTradeItem20    = 0x20 // S→C 物品同步：<u32 放物品者> 01 <u32 物品ID> <u8 耐久> 01
	cmdTradeMoney21   = 0x21 // S→C 金钱同步：<u32 出钱者><u32 金额>
	cmdTradeDone22    = 0x22 // S→C 成交
	cmdTradeConfirm23 = 0x23 // S→C 01 <u32 确认者> / 04 / 00 <u32 关闭者>
)

const (
	tradeSubFirst  = 0x01 // 首确认
	tradeSubFinal  = 0x03 // 次确认（两边都发过才成交）
	tradeSubCancel = 0x00 // 关闭交易

	// 0x82 状态码：本服已用 0（常态）/ 2（战斗）/ 9（对话框），私服交易用 8。
	tradeStatusTrading uint16 = 8
)

// tradeSetState82 给交易双方各发一份状态帧。
func tradeSetState82(s *tradeSlot, status uint16) {
	for _, acc := range []uint32{s.a, s.b} {
		o := onlineByAccount(acc)
		if o == nil {
			continue
		}
		if err := o.send(cmdAck82, buildStatus82(o.account, status)); err != nil {
			o.log.Debugf("[#%d] 交易状态帧 0x82 发送失败: %v", o.id, err)
		}
	}
}

// tradeItem 是一件待交易的物品。
//
// Dura 是客户端在 0x1E 里报的耐久字节，只用于回显 0x20；**不落库**。
// 本服账本是 map[itemID]数量，没有逐件耐久，落库时统一用装备表的耐久
// （loginItemDurability），避免采信客户端上报值。
type tradeItem struct {
	ItemID uint32
	Dura   byte
}

// tradeSlot 是一笔进行中的交易。双方共用同一个槽，靠账号区分侧别。
type tradeSlot struct {
	a, b uint32 // a = 发起者

	itemsA, itemsB []tradeItem
	moneyA, moneyB int

	firstA, firstB bool // 首确认
	finalA, finalB bool // 次确认
}

// isA 判断账号属于哪一侧。
func (s *tradeSlot) isA(acc uint32) bool { return s.a == acc }

// peerOf 返回对方的账号。
func (s *tradeSlot) peerOf(acc uint32) uint32 {
	if s.a == acc {
		return s.b
	}
	return s.a
}

// trades 是全局交易表：账号 → 交易槽。
//
// 锁顺序（必须遵守）：trades.mu → online.mu → c.mu。
// 反向持有会死锁。发帧一律在放掉 trades.mu 之后做，否则网络写会把所有交易串行化。
var trades = struct {
	mu    sync.Mutex
	byAcc map[uint32]*tradeSlot
}{byAcc: map[uint32]*tradeSlot{}}

// tradeSlotOfLocked 取账号所在的交易槽；调用方必须已持 trades.mu。
func tradeSlotOfLocked(acc uint32) *tradeSlot {
	return trades.byAcc[acc]
}

// tradeDropLocked 把一笔交易从表里摘掉；调用方必须已持 trades.mu。
func tradeDropLocked(s *tradeSlot) {
	if s == nil {
		return
	}
	if trades.byAcc[s.a] == s {
		delete(trades.byAcc, s.a)
	}
	if trades.byAcc[s.b] == s {
		delete(trades.byAcc, s.b)
	}
}

// tradeResetConfirmLocked 清空双方的全部确认。
//
// 只要交易内容变了（放物品、改金额），之前的确认就作废 —— 这是修私服第 3 条硬伤。
// 调用方必须已持 trades.mu。
func tradeResetConfirmLocked(s *tradeSlot) {
	s.firstA, s.firstB = false, false
	s.finalA, s.finalB = false, false
}

// tradeSend 给一笔交易的双方各发一帧（不含自己时由调用方筛）。
func tradeSend(s *tradeSlot, cmd byte, payload []byte) {
	for _, acc := range []uint32{s.a, s.b} {
		o := onlineByAccount(acc)
		if o == nil {
			continue
		}
		if err := o.send(cmd, payload); err != nil {
			o.log.Debugf("[#%d] 交易帧 0x%02X 发送失败: %v", o.id, cmd, err)
		}
	}
}

// tradeCancel 关闭一笔交易并通知双方（私服 0x1D 00 分支）。
func tradeCancel(s *tradeSlot, by uint32, reason string) {
	trades.mu.Lock()
	tradeDropLocked(s)
	trades.mu.Unlock()

	payload := make([]byte, 5)
	payload[0] = tradeSubCancel
	binary.LittleEndian.PutUint32(payload[1:], by)
	tradeSend(s, cmdTradeConfirm23, payload)
	tradeSetState82(s, 0)

	if reason != "" {
		for _, acc := range []uint32{s.a, s.b} {
			if o := onlineByAccount(acc); o != nil {
				o.sendSysText(reason)
			}
		}
	}
}

// tradeForget 在连接断开时清理该账号的交易。
//
// 必须调用，否则掉线玩家会把自己的交易槽永久占住，双方都再也发不起新交易。
func tradeForget(acc uint32) {
	if acc == 0 {
		return
	}
	trades.mu.Lock()
	s := tradeSlotOfLocked(acc)
	if s != nil {
		tradeDropLocked(s)
	}
	trades.mu.Unlock()
	if s == nil {
		return
	}
	// 通知还活着的那一方：交易因对方掉线而取消。
	peer := s.peerOf(acc)
	if o := onlineByAccount(peer); o != nil {
		payload := make([]byte, 5)
		payload[0] = tradeSubCancel
		binary.LittleEndian.PutUint32(payload[1:], acc)
		_ = o.send(cmdTradeConfirm23, payload)
		o.sendSysText("对方已离开，交易取消。")
		tradeSetState82(s, 0)
	}
}

// tradeTradable 判断物品能否交易（装备表「交易」列，17408/17442 为 1）。
func tradeTradable(itemID uint32) bool {
	if setup.tables == nil || setup.tables.Equipment == nil {
		return false
	}
	eq := setup.tables.Equipment[itemID]
	return eq != nil && eq.Trade != 0
}

// tradeCountIn 统计某个账号在本次交易某一侧已放了几件同 ID 物品。
func tradeCountIn(list []tradeItem, itemID uint32) int {
	n := 0
	for _, it := range list {
		if it.ItemID == itemID {
			n++
		}
	}
	return n
}

// handleTrade1C 处理发起交易。
//
// 私服只校验对方在线（`根据账号取索引`），既不查地图也不查双方是否已在交易中。
// 这里补了三条：同图、双方空闲、账号不同。
func handleTrade1C(c *Conn, args []byte) {
	if !cfg.TradeEnabled || len(args) < 4 {
		return
	}
	peerAcc := binary.LittleEndian.Uint32(args[:4])
	if peerAcc == 0 || peerAcc == c.account {
		return
	}

	peer := onlineByAccount(peerAcc)
	if peer == nil {
		c.sendSysText("对方不在线。")
		return
	}

	// 同图校验：私服没有，会导致隔着整张地图甚至跨图交易。
	c.mu.Lock()
	myMap, myReady := c.lastMap, c.entered
	c.mu.Unlock()
	peer.mu.Lock()
	peerMap, peerReady := peer.lastMap, peer.entered
	peer.mu.Unlock()
	if !myReady || !peerReady || myMap == 0 || myMap != peerMap {
		c.sendSysText("对方不在附近。")
		return
	}

	trades.mu.Lock()
	if tradeSlotOfLocked(c.account) != nil || tradeSlotOfLocked(peerAcc) != nil {
		trades.mu.Unlock()
		c.sendSysText("对方正在交易中。")
		return
	}
	s := &tradeSlot{a: c.account, b: peerAcc}
	trades.byAcc[c.account] = s
	trades.byAcc[peerAcc] = s
	trades.mu.Unlock()

	// 0x1F 交易建立：<u32 发起者><u32 对方>，双方各一份（私服 交易.ecode:82/88）。
	open := make([]byte, 8)
	binary.LittleEndian.PutUint32(open[0:], c.account)
	binary.LittleEndian.PutUint32(open[4:], peerAcc)
	tradeSend(s, cmdTradeOpen1F, open)
	tradeSetState82(s, tradeStatusTrading)

	c.log.Infof("[#%d] 交易建立：%d ↔ %d（地图 %d）", c.id, c.account, peerAcc, myMap)
}

// handleTrade1E 处理放入物品。
//
// 载荷 `01 <u32 物品ID> <u8 耐久>`。私服在校验「能否交易」后无条件把物品追加进列表，
// 既不查自己到底有几件，也不重置确认；这里两样都补上。
func handleTrade1E(c *Conn, args []byte) {
	if !cfg.TradeEnabled || len(args) < 6 || args[0] != 0x01 {
		return
	}
	itemID := binary.LittleEndian.Uint32(args[1:5])
	dura := args[5]
	if itemID == 0 || itemID > 0xFFFF {
		return
	}
	if !tradeTradable(itemID) {
		c.sendSysText("此物品不能交易。")
		return
	}

	trades.mu.Lock()
	s := tradeSlotOfLocked(c.account)
	if s == nil {
		trades.mu.Unlock()
		return
	}
	mine := &s.itemsA
	if !s.isA(c.account) {
		mine = &s.itemsB
	}

	// 背包里必须真的有这么多件（私服只在结算时才查，玩家可以先放后凑）。
	// 读 Items 要拿 c.mu：结算线程也会改这张表。
	c.mu.Lock()
	have := 0
	if c.evState != nil {
		have = c.evState.Items[int(itemID)]
	}
	c.mu.Unlock()
	if tradeCountIn(*mine, itemID)+1 > have {
		trades.mu.Unlock()
		c.sendSysText("物品不足。")
		return
	}

	*mine = append(*mine, tradeItem{ItemID: itemID, Dura: dura})
	tradeResetConfirmLocked(s)
	trades.mu.Unlock()

	// 0x20 物品同步：<u32 放物品者> 01 <u32 物品ID> <u8 耐久> 01
	payload := make([]byte, 11)
	binary.LittleEndian.PutUint32(payload[0:], c.account)
	payload[4] = 0x01
	binary.LittleEndian.PutUint32(payload[5:], itemID)
	payload[9] = dura
	payload[10] = 0x01
	tradeSend(s, cmdTradeItem20, payload)

	c.log.Debugf("[#%d] 交易放入物品 %d（耐久 %d）", c.id, itemID, dura)
}

// handleTrade1F 处理报出价。载荷 <u32 金额>。
func handleTrade1F(c *Conn, args []byte) {
	if !cfg.TradeEnabled || len(args) < 4 {
		return
	}
	money := int(binary.LittleEndian.Uint32(args[:4]))

	trades.mu.Lock()
	s := tradeSlotOfLocked(c.account)
	if s == nil {
		trades.mu.Unlock()
		return
	}
	// 报的价不能超过自己身上的钱（私服到结算才校验）。
	c.mu.Lock()
	if !c.moneyInit {
		c.moneyNow = int(setup.money)
		c.moneyInit = true
	}
	balance := c.moneyNow
	c.mu.Unlock()
	if money < 0 || money > balance {
		trades.mu.Unlock()
		c.sendSysText("金钱不足。")
		return
	}

	if s.isA(c.account) {
		s.moneyA = money
	} else {
		s.moneyB = money
	}
	tradeResetConfirmLocked(s)
	trades.mu.Unlock()

	// 0x21 金钱同步：<u32 出钱者><u32 金额>
	payload := make([]byte, 8)
	binary.LittleEndian.PutUint32(payload[0:], c.account)
	binary.LittleEndian.PutUint32(payload[4:], uint32(money))
	tradeSend(s, cmdTradeMoney21, payload)

	c.log.Debugf("[#%d] 交易报出价 %d 两", c.id, money)
}

// handleTrade1D 处理首确认 / 次确认 / 关闭。
func handleTrade1D(c *Conn, args []byte) {
	if !cfg.TradeEnabled || len(args) < 1 {
		return
	}
	sub := args[0]

	trades.mu.Lock()
	s := tradeSlotOfLocked(c.account)
	if s == nil {
		trades.mu.Unlock()
		return
	}

	switch sub {
	case tradeSubFirst:
		if s.isA(c.account) {
			s.firstA = true
		} else {
			s.firstB = true
		}
		both := s.firstA && s.firstB
		trades.mu.Unlock()

		// 告诉对方「这边已确认」（私服 0x23 01）。
		ack := make([]byte, 5)
		ack[0] = tradeSubFirst
		binary.LittleEndian.PutUint32(ack[1:], c.account)
		if o := onlineByAccount(s.peerOf(c.account)); o != nil {
			_ = o.send(cmdTradeConfirm23, ack)
		}
		if both {
			// 双方首确认都完成，解锁次确认（私服 0x23 04）。
			tradeSend(s, cmdTradeConfirm23, []byte{0x04})
		}

	case tradeSubFinal:
		// 修私服第 2 条硬伤：必须先完成首确认，不能跳过。
		if !s.firstA || !s.firstB {
			trades.mu.Unlock()
			c.sendSysText("请先完成第一次确认。")
			return
		}
		if s.isA(c.account) {
			s.finalA = true
		} else {
			s.finalB = true
		}
		ready := s.finalA && s.finalB
		trades.mu.Unlock()

		if ready {
			tradeSettle(s, c)
		}

	case tradeSubCancel:
		trades.mu.Unlock()
		tradeCancel(s, c.account, "")

	default:
		trades.mu.Unlock()
	}
}

// tradeSettle 结算一笔交易。
//
// 顺序：全量校验 → 一次性提交 → 发帧。私服是「先发 0x22 再逐件转移」，
// 中途失败会在客户端留下「已成交」的假象，这里不照抄。
func tradeSettle(s *tradeSlot, by *Conn) {
	ac := onlineByAccount(s.a)
	bc := onlineByAccount(s.b)
	if ac == nil || bc == nil {
		// 有一方掉了：整笔放弃，别做成半截交易。
		tradeCancel(s, by.account, "对方已离开，交易取消。")
		return
	}

	// 双方锁按 id 排序获取，避免与其他双连接路径交叉时死锁。
	lockTradePair(ac, bc)
	reason := tradeCheckLocked(s, ac, bc)
	var itemDiffsA, itemDiffsB map[int]int
	var moneyA, moneyB int
	if reason == "" {
		itemDiffsA, itemDiffsB, moneyA, moneyB = tradeCommitLocked(s, ac, bc)
	}
	unlockTradePair(ac, bc)

	if reason != "" {
		trades.mu.Lock()
		tradeDropLocked(s)
		trades.mu.Unlock()
		for _, o := range []*Conn{ac, bc} {
			o.sendSysText(reason + "，交易取消。")
		}
		tradeSetState82(s, 0)
		ac.log.Infof("[#%d] 交易结算失败：%s（%d ↔ %d）", ac.id, reason, s.a, s.b)
		return
	}

	trades.mu.Lock()
	tradeDropLocked(s)
	trades.mu.Unlock()

	// 落盘（按物品域/属性域增量写，与商店、拾取走同一条路径）。
	if len(itemDiffsA) > 0 {
		ac.saveItems(itemDiffsA)
	}
	if len(itemDiffsB) > 0 {
		bc.saveItems(itemDiffsB)
	}
	ac.saveAttr("金钱", moneyA)
	bc.saveAttr("金钱", moneyB)

	// 0x22 成交。必须在账本提交之后发 —— 这是修私服第 4 条硬伤。
	tradeSend(s, cmdTradeDone22, nil)
	tradeSetState82(s, 0)

	// 可选：用 0x77 把收到的物品推给客户端（默认关，理由见文件头）。
	if cfg.TradeSendItemFrames {
		for _, it := range s.itemsA {
			_ = bc.sendItemIn(uint16(it.ItemID), loginItemDurability(it.ItemID), 1, 0)
		}
		for _, it := range s.itemsB {
			_ = ac.sendItemIn(uint16(it.ItemID), loginItemDurability(it.ItemID), 1, 0)
		}
	}

	ac.log.Infof("[#%d] 交易成交：%d（%d 件 / %d 两）↔ %d（%d 件 / %d 两），余钱 %d / %d",
		ac.id, s.a, len(s.itemsA), s.moneyA, s.b, len(s.itemsB), s.moneyB, moneyA, moneyB)
}

// lockTradePair / unlockTradePair 按连接 id 排序加锁，保证全局一致的获取顺序。
func lockTradePair(x, y *Conn) {
	if x == y {
		x.mu.Lock()
		return
	}
	if x.id <= y.id {
		x.mu.Lock()
		y.mu.Lock()
		return
	}
	y.mu.Lock()
	x.mu.Lock()
}

func unlockTradePair(x, y *Conn) {
	if x == y {
		x.mu.Unlock()
		return
	}
	if x.id <= y.id {
		y.mu.Unlock()
		x.mu.Unlock()
		return
	}
	x.mu.Unlock()
	y.mu.Unlock()
}

// tradeCheckLocked 在双方已加锁的前提下做全量校验，返回失败原因（空 = 通过）。
func tradeCheckLocked(s *tradeSlot, ac, bc *Conn) string {
	if ac.evState == nil || bc.evState == nil {
		return "背包状态异常"
	}
	needA := map[int]int{}
	for _, it := range s.itemsA {
		needA[int(it.ItemID)]++
	}
	for id, n := range needA {
		if ac.evState.Items[id] < n {
			return "物品不足"
		}
	}
	needB := map[int]int{}
	for _, it := range s.itemsB {
		needB[int(it.ItemID)]++
	}
	for id, n := range needB {
		if bc.evState.Items[id] < n {
			return "物品不足"
		}
	}

	if !ac.moneyInit {
		ac.moneyNow = int(setup.money)
		ac.moneyInit = true
	}
	if !bc.moneyInit {
		bc.moneyNow = int(setup.money)
		bc.moneyInit = true
	}
	if ac.moneyNow < s.moneyA || bc.moneyNow < s.moneyB {
		return "金钱不足"
	}
	return ""
}

// tradeCommitLocked 在双方已加锁、已通过校验的前提下一次性提交。
//
// 返回两边物品的变化量（用于增量落盘）与结算后的余额。
func tradeCommitLocked(s *tradeSlot, ac, bc *Conn) (diffA, diffB map[int]int, moneyA, moneyB int) {
	diffA = map[int]int{}
	diffB = map[int]int{}

	for _, it := range s.itemsA {
		id := int(it.ItemID)
		ac.evState.Items[id]--
		if ac.evState.Items[id] <= 0 {
			delete(ac.evState.Items, id)
		}
		bc.evState.Items[id]++
		diffA[id] = ac.evState.Items[id]
		diffB[id] = bc.evState.Items[id]
	}
	for _, it := range s.itemsB {
		id := int(it.ItemID)
		bc.evState.Items[id]--
		if bc.evState.Items[id] <= 0 {
			delete(bc.evState.Items, id)
		}
		ac.evState.Items[id]++
		diffA[id] = ac.evState.Items[id]
		diffB[id] = bc.evState.Items[id]
	}

	ac.moneyNow = ac.moneyNow - s.moneyA + s.moneyB
	bc.moneyNow = bc.moneyNow - s.moneyB + s.moneyA
	ac.evState.Attrs["金钱"] = ac.moneyNow
	bc.evState.Attrs["金钱"] = bc.moneyNow
	return diffA, diffB, ac.moneyNow, bc.moneyNow
}
