package main

// 玩家间交易单测。重点不是「能成交」，而是私服那几个漏洞真的堵住了：
//   - 单方连发两次确认不能成交
//   - 首确认必须双方各一票
//   - 确认后改内容必须重置确认
//   - 校验失败必须整笔放弃，不能半成交

import (
	"encoding/binary"
	"testing"

	"jyserver/internal/jydata"
	"jyserver/internal/jyevents"
)

func tradeResetState(t *testing.T) {
	t.Helper()
	trades.mu.Lock()
	trades.byAcc = map[uint32]*tradeSlot{}
	trades.mu.Unlock()
	oldE, oldS := cfg.TradeEnabled, cfg.TradeSendItemFrames
	cfg.TradeEnabled = true
	cfg.TradeSendItemFrames = false
	t.Cleanup(func() {
		cfg.TradeEnabled, cfg.TradeSendItemFrames = oldE, oldS
	})
}

func tradeTestTables(t *testing.T) {
	t.Helper()
	old := setup.tables
	t.Cleanup(func() { setup.tables = old })
	setup.tables = &jydata.Tables{
		Equipment: map[uint32]*jydata.Equipment{
			44201: {ItemID: 44201, Name: "稻米种子", Durability: 200, Trade: 1},
			50001: {ItemID: 50001, Name: "珍珠", Durability: 200, Trade: 1},
			99999: {ItemID: 99999, Name: "绑定物", Durability: 1, Trade: 0},
		},
	}
}

func tradeTestConn(t *testing.T, id int, acc uint32, mapID uint16, items map[int]int, money int) (*Conn, *captureSock) {
	t.Helper()
	sock := &captureSock{}
	c := &Conn{id: id, log: &Logger{}, sock: sock, account: acc, lastMap: mapID}
	c.authed = true
	c.entered = true
	c.evState = jyevents.NewState()
	for k, n := range items {
		c.evState.Items[k] = n
	}
	c.moneyNow = money
	c.moneyInit = true
	c.evState.Attrs["金钱"] = money
	onlineAdd(c)
	t.Cleanup(func() {
		onlineRemove(c)
		trades.mu.Lock()
		tradeDropLocked(tradeSlotOfLocked(acc))
		trades.mu.Unlock()
	})
	return c, sock
}

func tradeU32(v uint32) []byte {
	b := make([]byte, 4)
	binary.LittleEndian.PutUint32(b, v)
	return b
}

func tradePutArgs(itemID uint32, dura byte) []byte {
	return append([]byte{0x01}, append(tradeU32(itemID), dura)...)
}

// count23 统计某条连接收到的 0x23 帧里，指定子命令出现了几次。
func count23(s *captureSock, sub byte) int {
	n := 0
	for _, p := range framesByCmd(s, cmdTradeConfirm23) {
		if len(p) > 0 && p[0] == sub {
			n++
		}
	}
	return n
}

// TestTradeSingleSideCannotFinal 单方连发两次次确认不能成交。
// 私服只数消息条数，会在这里直接把对方的物品转走。
func TestTradeSingleSideCannotFinal(t *testing.T) {
	tradeResetState(t)
	tradeTestTables(t)
	a, as := tradeTestConn(t, 1, 1, 5000, map[int]int{44201: 1}, 1000)
	b, bs := tradeTestConn(t, 2, 2, 5000, map[int]int{50001: 1}, 1000)

	handleTrade1C(a, tradeU32(2))
	handleTrade1E(a, tradePutArgs(44201, 200))
	handleTrade1E(b, tradePutArgs(50001, 200))

	// 连发两次次确认：私服会在这里成交。
	handleTrade1D(a, []byte{tradeSubFinal})
	handleTrade1D(a, []byte{tradeSubFinal})

	if len(framesByCmd(as, cmdTradeDone22)) != 0 || len(framesByCmd(bs, cmdTradeDone22)) != 0 {
		t.Fatal("单方连发两次次确认竟然成交了（私服漏洞未修）")
	}
	if a.evState.Items[44201] != 1 || b.evState.Items[50001] != 1 {
		t.Fatal("单方确认后物品被转移")
	}
}

// TestTradeFirstConfirmOneVotePerAccount 首确认必须双方各一票。
func TestTradeFirstConfirmOneVotePerAccount(t *testing.T) {
	tradeResetState(t)
	tradeTestTables(t)
	a, _ := tradeTestConn(t, 1, 1, 5000, map[int]int{44201: 1}, 1000)
	b, bs := tradeTestConn(t, 2, 2, 5000, map[int]int{50001: 1}, 1000)

	handleTrade1C(a, tradeU32(2))
	handleTrade1D(a, []byte{tradeSubFirst})
	handleTrade1D(a, []byte{tradeSubFirst})

	if got := count23(bs, 0x01); got != 2 {
		t.Fatalf("A 连发两次首确认，B 应收到两条 0x23 01（各自通知），得到 %d 条", got)
	}
	if got := count23(bs, 0x04); got != 0 {
		t.Fatalf("A 连发两次首确认不应解锁次确认（0x23 04 出现 %d 次）", got)
	}

	handleTrade1D(b, []byte{tradeSubFirst})
	if got := count23(bs, 0x04); got != 1 {
		t.Fatalf("双方各确认一次后应解锁次确认，0x23 04 出现 %d 次", got)
	}
}

// TestTradeEditResetsConfirm 确认后改内容，双方确认作废。
func TestTradeEditResetsConfirm(t *testing.T) {
	tradeResetState(t)
	tradeTestTables(t)
	a, as := tradeTestConn(t, 1, 1, 5000, map[int]int{44201: 2}, 1000)
	b, bs := tradeTestConn(t, 2, 2, 5000, map[int]int{50001: 1}, 1000)

	handleTrade1C(a, tradeU32(2))
	handleTrade1E(a, tradePutArgs(44201, 200))
	handleTrade1E(b, tradePutArgs(50001, 200))
	handleTrade1D(a, []byte{tradeSubFirst})
	handleTrade1D(b, []byte{tradeSubFirst})

	// 首确认完成后 A 又塞一件，之前两票必须作废。
	handleTrade1E(a, tradePutArgs(44201, 200))
	handleTrade1D(a, []byte{tradeSubFinal})
	handleTrade1D(b, []byte{tradeSubFinal})

	if len(framesByCmd(as, cmdTradeDone22)) != 0 || len(framesByCmd(bs, cmdTradeDone22)) != 0 {
		t.Fatal("确认后改了物品，旧的确认竟然还能成交")
	}
}

// TestTradeHappyPath 正常成交：物品互换 + 金钱对冲，账本与帧序都正确。
func TestTradeHappyPath(t *testing.T) {
	tradeResetState(t)
	tradeTestTables(t)
	a, as := tradeTestConn(t, 1, 1, 5000, map[int]int{44201: 1}, 1000)
	b, bs := tradeTestConn(t, 2, 2, 5000, map[int]int{50001: 1}, 1000)

	handleTrade1C(a, tradeU32(2))
	handleTrade1E(a, tradePutArgs(44201, 200))
	handleTrade1E(b, tradePutArgs(50001, 200))
	handleTrade1F(a, tradeU32(300))
	handleTrade1F(b, tradeU32(200))

	handleTrade1D(a, []byte{tradeSubFirst})
	handleTrade1D(b, []byte{tradeSubFirst})
	handleTrade1D(a, []byte{tradeSubFinal})
	handleTrade1D(b, []byte{tradeSubFinal})

	if a.evState.Items[44201] != 0 || a.evState.Items[50001] != 1 {
		t.Fatalf("A 背包错：44201=%d 50001=%d", a.evState.Items[44201], a.evState.Items[50001])
	}
	if b.evState.Items[50001] != 0 || b.evState.Items[44201] != 1 {
		t.Fatalf("B 背包错：50001=%d 44201=%d", b.evState.Items[50001], b.evState.Items[44201])
	}
	if a.moneyNow != 900 || b.moneyNow != 1100 {
		t.Fatalf("金钱错：A=%d B=%d（期望 900/1100）", a.moneyNow, b.moneyNow)
	}
	if len(framesByCmd(as, cmdTradeDone22)) != 1 || len(framesByCmd(bs, cmdTradeDone22)) != 1 {
		t.Fatal("成交帧 0x22 没有各发一次")
	}
	// 默认不补 0x77：照私服帧序，由客户端自行增减。
	if len(framesByCmd(bs, cmdItemIn77)) != 0 || len(framesByCmd(as, cmdItemIn77)) != 0 {
		t.Fatal("默认配置下不该补发 0x77")
	}
}

// TestTradeShortageAbortsAll 校验失败必须整笔放弃。
// 私服在结算时逐件转移，前一件扣掉后才发现后一件不足 —— 会留下半截交易。
func TestTradeShortageAbortsAll(t *testing.T) {
	tradeResetState(t)
	tradeTestTables(t)
	a, as := tradeTestConn(t, 1, 1, 5000, map[int]int{44201: 1}, 1000)
	b, bs := tradeTestConn(t, 2, 2, 5000, map[int]int{50001: 1}, 1000)

	handleTrade1C(a, tradeU32(2))
	handleTrade1E(a, tradePutArgs(44201, 200))
	handleTrade1E(b, tradePutArgs(50001, 200))
	handleTrade1D(a, []byte{tradeSubFirst})
	handleTrade1D(b, []byte{tradeSubFirst})

	// 确认后 A 的物品被别的路径消耗掉（模拟并发扣物品）。
	delete(a.evState.Items, 44201)

	handleTrade1D(a, []byte{tradeSubFinal})
	handleTrade1D(b, []byte{tradeSubFinal})

	if len(framesByCmd(as, cmdTradeDone22)) != 0 || len(framesByCmd(bs, cmdTradeDone22)) != 0 {
		t.Fatal("物品不足却仍发了成交帧")
	}
	if b.evState.Items[50001] != 1 || b.evState.Items[44201] != 0 {
		t.Fatal("校验失败却发生了部分转移")
	}
}

// TestTradeRejectsCrossMap 跨图不能发起交易（私服没有这条校验）。
func TestTradeRejectsCrossMap(t *testing.T) {
	tradeResetState(t)
	tradeTestTables(t)
	a, as := tradeTestConn(t, 1, 1, 5000, nil, 1000)
	tradeTestConn(t, 2, 2, 8101, nil, 1000)

	handleTrade1C(a, tradeU32(2))
	if len(framesByCmd(as, cmdTradeOpen1F)) != 0 {
		t.Fatal("跨图竟然发起了交易")
	}
	trades.mu.Lock()
	ok := tradeSlotOfLocked(1) != nil
	trades.mu.Unlock()
	if ok {
		t.Fatal("跨图请求竟然占了交易槽")
	}
}

// TestTradeRejectsUntradable 装备表标记不可交易的物品不能放入。
func TestTradeRejectsUntradable(t *testing.T) {
	tradeResetState(t)
	tradeTestTables(t)
	a, as := tradeTestConn(t, 1, 1, 5000, map[int]int{99999: 1}, 1000)
	tradeTestConn(t, 2, 2, 5000, nil, 1000)

	handleTrade1C(a, tradeU32(2))
	handleTrade1E(a, tradePutArgs(99999, 1))
	if len(framesByCmd(as, cmdTradeItem20)) != 0 {
		t.Fatal("不可交易物品竟然同步给了对方")
	}
	trades.mu.Lock()
	s := tradeSlotOfLocked(1)
	n := len(s.itemsA)
	trades.mu.Unlock()
	if n != 0 {
		t.Fatalf("不可交易物品进入了交易列表：%d 件", n)
	}
}

// TestTradeForgetOnDisconnect 掉线必须释放交易槽，否则双方永久卡住。
func TestTradeForgetOnDisconnect(t *testing.T) {
	tradeResetState(t)
	tradeTestTables(t)
	a, _ := tradeTestConn(t, 1, 1, 5000, nil, 1000)
	b, _ := tradeTestConn(t, 2, 2, 5000, nil, 1000)

	handleTrade1C(a, tradeU32(2))
	tradeForget(a.account)

	trades.mu.Lock()
	sa, sb := tradeSlotOfLocked(1), tradeSlotOfLocked(2)
	trades.mu.Unlock()
	if sa != nil || sb != nil {
		t.Fatal("掉线后交易槽没有释放")
	}
	// 释放后 B 应能重新发起交易。
	handleTrade1C(b, tradeU32(1))
	trades.mu.Lock()
	sb = tradeSlotOfLocked(2)
	trades.mu.Unlock()
	if sb == nil {
		t.Fatal("槽位释放后仍无法发起新交易")
	}
}
