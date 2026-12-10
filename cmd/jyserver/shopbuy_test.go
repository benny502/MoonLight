package main

// 2026-12-09 定案（对应玩家反馈「客栈买鸡腿，价格 500 提示钱不够，我身上有 110000」）：
//
//  1. C→S 0x0A 的第二个 u32 是**价格**不是数量（私服 窗口1程序集.ecode:4376/4406/4412）。
//  2. S→C 0x0A 回执 = 每件 9 字节 <u8 01><u32 物品id><u32 扣款后余额>；
//     旧实现发 `03 … 00000000`，客户端把余额读成 0，于是钱永远「不够」。
//  3. 钱不够时只发 0x1A「钱不够！」+ 空 0x1B，不发回执、不入包、不扣钱。
//  4. 成功时帧序：0x7B 金钱 → 0x0A 回执 → 0x1B 新物品 → 0x1A「购买成功！」。

import (
	"bytes"
	"encoding/hex"
	"testing"

	"jyserver/internal/jydata"
	"jyserver/internal/jyevents"
	"jyserver/internal/jyproto"
)

// longFramesByCmd 取 F5 B3 长帧的载荷（sendLong 走这条，短帧辅助函数匹配不到）。
func longFramesByCmd(s *captureSock, cmd byte) [][]byte {
	var out [][]byte
	for _, f := range s.frames {
		if len(f) >= 5 && f[0] == 0xF5 && f[1] == 0xB3 && f[4] == cmd {
			out = append(out, f[5:])
		}
	}
	return out
}

// setupBuyTest 装一个只有鸡腿（31010，500 两）的客栈商店，返回连接与清理函数。
func setupBuyTest(t *testing.T, money int) (*Conn, *captureSock, func()) {
	t.Helper()
	oldShops, oldNames, oldMoney, oldCfg, oldTables := setup.shops, setup.shopNames, setup.money, cfg, setup.tables
	setup.shops = map[uint16][]shopItem{59: {{ID: 31010, Price: 500}}}
	setup.shopNames = map[uint16]string{59: "京城客栈掌柜"}
	setup.money = int64(money)
	setup.tables = &jydata.Tables{Equipment: map[uint32]*jydata.Equipment{
		31010: {ItemID: 31010, Name: "鸡腿", Durability: 50, Price: 500},
	}}
	cfg.ItemRefresh1B = true

	sock := &captureSock{}
	c := &Conn{log: &Logger{}, sock: sock}
	c.evState = jyevents.NewState()
	c.moneyNow, c.moneyInit = money, true
	c.shopID = 59

	return c, sock, func() {
		setup.shops, setup.shopNames, setup.money, cfg, setup.tables = oldShops, oldNames, oldMoney, oldCfg, oldTables
	}
}

// 真实上行帧 `22 79 00 00 F4 01 00 00`：买 1 个 500 两的鸡腿，身上 110000。
func TestBuy0ASuccessFrameOrder(t *testing.T) {
	c, sock, cleanup := setupBuyTest(t, 110000)
	defer cleanup()

	args, _ := hex.DecodeString("22790000f4010000")
	handleBuy0A(c, args)

	// 账本与金钱
	if got := c.evState.Items[31010]; got != 1 {
		t.Fatalf("账本 31010 应为 1，实际 %d", got)
	}
	if c.moneyNow != 109500 {
		t.Fatalf("扣款后余额应为 109500，实际 %d", c.moneyNow)
	}

	// 0x7B 金钱刷新：<u16 0x013C><u32 109500>
	r7b := framesByCmd(sock, cmdAttr7B)
	if len(r7b) != 1 {
		t.Fatalf("应发 1 帧 0x7B，实际 %d（全部帧 %v）", len(r7b), sock.frames)
	}
	if want, _ := hex.DecodeString("3c01bcab0100"); !bytes.Equal(r7b[0], want) {
		t.Fatalf("0x7B 载荷 = % X，期望 % X", r7b[0], want)
	}

	// 0x0A 回执：01 + 物品id + 余额
	acks := framesByCmd(sock, 0x0A)
	if len(acks) != 1 {
		t.Fatalf("应发 1 帧 0x0A，实际 %d", len(acks))
	}
	if want, _ := hex.DecodeString("0122790000bcab0100"); !bytes.Equal(acks[0], want) {
		t.Fatalf("0x0A 回执 = % X，期望 % X", acks[0], want)
	}

	// 0x1B 新物品标记：一条 9 字节 <u32 id><u8 耐久><u32 附加>
	r1b := longFramesByCmd(sock, cmdItemRefresh1B)
	if len(r1b) != 1 {
		t.Fatalf("应发 1 帧长 0x1B，实际 %d（全部帧 %v）", len(r1b), sock.frames)
	}
	if len(r1b[0]) != 9 {
		t.Fatalf("0x1B 载荷应为 9 字节，实际 %d：% X", len(r1b[0]), r1b[0])
	}
	if id := uint32(r1b[0][0]) | uint32(r1b[0][1])<<8 | uint32(r1b[0][2])<<16 | uint32(r1b[0][3])<<24; id != 31010 {
		t.Fatalf("0x1B 记录 id 应为 31010，实际 %d", id)
	}
	// 附加字段写卖出价（价格 500×60%=300）：卖出按钮靠它激活，
	// 写 0 会导致买完当场点卖出无响应，必须关窗重开才能卖。
	if extra := uint32(r1b[0][5]) | uint32(r1b[0][6])<<8 | uint32(r1b[0][7])<<16 | uint32(r1b[0][8])<<24; extra != 300 {
		t.Fatalf("0x1B 附加 = %d，期望卖出价 300", extra)
	}

	// 0x1A「购买成功！」
	texts := framesByCmd(sock, cmdSysText1A)
	if len(texts) != 1 {
		t.Fatalf("应发 1 帧 0x1A，实际 %d", len(texts))
	}
	want, err := jyproto.ToBig5(jyproto.SanitizeForBig5("购买成功！"))
	if err != nil {
		t.Fatalf("ToBig5: %v", err)
	}
	if !bytes.Equal(texts[0][1:], want) {
		t.Fatalf("0x1A 文本 = % X，期望 % X", texts[0][1:], want)
	}
	if texts[0][0] != sysTextPrefix {
		t.Fatalf("0x1A 前缀应为 %#x，实际 %#x", sysTextPrefix, texts[0][0])
	}
}

// 身上只有 400 两买 500 的东西：只发「钱不够！」+ 空 0x1B，不入包、不扣钱、不发回执。
func TestBuy0ANotEnoughMoney(t *testing.T) {
	c, sock, cleanup := setupBuyTest(t, 400)
	defer cleanup()

	args, _ := hex.DecodeString("22790000f4010000")
	handleBuy0A(c, args)

	if got := c.evState.Items[31010]; got != 0 {
		t.Fatalf("钱不够时不应入包，实际账本 %d", got)
	}
	if c.moneyNow != 400 {
		t.Fatalf("钱不够时不应扣钱，实际 %d", c.moneyNow)
	}
	if n := len(framesByCmd(sock, 0x0A)); n != 0 {
		t.Fatalf("钱不够时不应发 0x0A 回执，实际 %d 帧", n)
	}
	if n := len(framesByCmd(sock, cmdAttr7B)); n != 0 {
		t.Fatalf("钱不够时不应发 0x7B，实际 %d 帧", n)
	}

	texts := framesByCmd(sock, cmdSysText1A)
	if len(texts) != 1 {
		t.Fatalf("应发 1 帧 0x1A，实际 %d（全部帧 %v）", len(texts), sock.frames)
	}
	want, err := jyproto.ToBig5(jyproto.SanitizeForBig5("钱不够！"))
	if err != nil {
		t.Fatalf("ToBig5: %v", err)
	}
	if !bytes.Equal(texts[0][1:], want) {
		t.Fatalf("0x1A 文本 = % X，期望 % X", texts[0][1:], want)
	}

	// 私服失败分支的空 0x1B：F4 44 04 1B（短帧、零载荷）
	found := false
	for _, f := range sock.frames {
		if len(f) == 4 && f[0] == 0xF4 && f[3] == cmdItemRefresh1B {
			found = true
		}
	}
	if !found {
		t.Fatalf("失败分支应发空 0x1B，全部帧 %v", sock.frames)
	}
}

// 多件购买：两组 8 字节 → 两条回执，余额逐件递减。
func TestBuy0AMultipleItems(t *testing.T) {
	c, sock, cleanup := setupBuyTest(t, 1000)
	defer cleanup()
	setup.shops[59] = []shopItem{{ID: 31010, Price: 500}, {ID: 0x80E9, Price: 2}}

	args, _ := hex.DecodeString("22790000f4010000" + "e980000002000000")
	handleBuy0A(c, args)

	acks := framesByCmd(sock, 0x0A)
	if len(acks) != 1 {
		t.Fatalf("应发 1 帧 0x0A，实际 %d", len(acks))
	}
	if len(acks[0]) != 18 {
		t.Fatalf("两件回执应为 18 字节，实际 %d：% X", len(acks[0]), acks[0])
	}
	// 第一条余额 1000-500=500，第二条 500-2=498
	if want, _ := hex.DecodeString("0122790000f4010000" + "01e9800000f2010000"); !bytes.Equal(acks[0], want) {
		t.Fatalf("0x0A 回执 = % X，期望 % X", acks[0], want)
	}
	if c.moneyNow != 498 {
		t.Fatalf("余额应为 498，实际 %d", c.moneyNow)
	}
}

// 物品不在当前商店表里时退回客户端报价（不静默按 0 处理，否则等于白送）。
func TestBuy0AFallsBackToClientPrice(t *testing.T) {
	c, sock, cleanup := setupBuyTest(t, 1000)
	defer cleanup()

	args, _ := hex.DecodeString("34340000c8000000") // 物品 13364，报价 200
	handleBuy0A(c, args)

	if c.moneyNow != 800 {
		t.Fatalf("应按客户端报价扣 200，余额 800，实际 %d", c.moneyNow)
	}
	if n := len(framesByCmd(sock, 0x0A)); n != 1 {
		t.Fatalf("应发 1 帧 0x0A，实际 %d", n)
	}
}

// 存档里的金钱必须被采纳（否则买完重登钱又回来了）。
func TestAdoptSavedMoney(t *testing.T) {
	c := &Conn{log: &Logger{}}
	c.evState = jyevents.NewState()

	// 没有「金钱」键：不采纳，留给 moneyDefault
	c.adoptSavedMoneyLocked()
	if c.moneyInit {
		t.Fatal("存档没有金钱时不应置 moneyInit")
	}

	// 正常值：采纳
	c.evState.Attrs["金钱"] = 109500
	c.adoptSavedMoneyLocked()
	if !c.moneyInit || c.moneyNow != 109500 {
		t.Fatalf("应采纳 109500，实际 init=%v money=%d", c.moneyInit, c.moneyNow)
	}

	// 负数脏值：不采纳
	c2 := &Conn{log: &Logger{}}
	c2.evState = jyevents.NewState()
	c2.evState.Attrs["金钱"] = -300
	c2.adoptSavedMoneyLocked()
	if c2.moneyInit {
		t.Fatalf("负数不应被采纳，实际 money=%d", c2.moneyNow)
	}
}
