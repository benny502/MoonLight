package main

// 商店「卖出」页的背包列表来源：私服 `窗口1程序集.ecode:4351-4357`
// 在回 0x09 商品列表时紧跟一条带背包物品的 0x1B 长包（寿桃 31007 耐久50、
// 钓竿 45001 耐久60），本服以前只发空 0x1B，结果卖出页看不到玩家持有的东西。
// 附加字段是卖出价：装备表价格 × 60%，样本 4→2、20→12。

import (
	"encoding/binary"
	"testing"

	"jyserver/internal/jydata"
	"jyserver/internal/jyevents"
)

// setupShopSellTest 装一个空商店 + 带若干背包物品的连接。
func setupShopSellTest(t *testing.T, items map[int]int) (*Conn, *captureSock, func()) {
	t.Helper()
	oldShops, oldNames, oldCfg, oldTables := setup.shops, setup.shopNames, cfg, setup.tables
	setup.shops = map[uint16][]shopItem{59: {{ID: 31010, Price: 500}}}
	setup.shopNames = map[uint16]string{59: "京城客栈掌柜"}
	setup.tables = &jydata.Tables{Equipment: map[uint32]*jydata.Equipment{
		31007: {ItemID: 31007, Name: "寿桃", Durability: 50, Price: 4},
		45001: {ItemID: 45001, Name: "钓竿", Durability: 60, Price: 20},
	}}
	cfg.ShopSellList1B = true

	sock := &captureSock{}
	c := &Conn{log: &Logger{}, sock: sock}
	c.evState = jyevents.NewState()
	for id, n := range items {
		c.evState.Items[id] = n
	}

	return c, sock, func() {
		setup.shops, setup.shopNames, cfg, setup.tables = oldShops, oldNames, oldCfg, oldTables
	}
}

// TestShop09SendsBackpackIn1B 打开商店后随 0x09 下发带背包物品的 0x1B 长包。
// 附加字段写卖出价（装备表价格 × 60%），耐久取装备表，与登录 0x77 一致。
func TestShop09SendsBackpackIn1B(t *testing.T) {
	c, sock, cleanup := setupShopSellTest(t, map[int]int{31007: 2, 45001: 3})
	defer cleanup()

	args := []byte{0x3B, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00}
	handleShop09(c, args)

	// 0x09 商品列表
	lists := framesByCmd(sock, 0x09)
	if len(lists) != 1 {
		t.Fatalf("应发 1 帧 0x09 商品列表，实际 %d", len(lists))
	}

	// 带物品的 0x1B 长包
	r1b := longFramesByCmd(sock, cmdItemRefresh1B)
	if len(r1b) != 1 {
		t.Fatalf("应发 1 帧长 0x1B，实际 %d（全部帧 %v）", len(r1b), sock.frames)
	}
	entries := parseItemRefreshPayload(r1b[0])

	// 物品按 id 升序：寿桃 31007、钓竿 45001，各摊成一条
	wantIDs := []uint32{31007, 45001}
	if len(entries) != len(wantIDs) {
		t.Fatalf("0x1B 记录数 = %d，期望 %d：%+v", len(entries), len(wantIDs), entries)
	}
	wantDura := map[uint32]byte{31007: 50, 45001: 60}
	wantPrice := map[uint32]uint32{31007: 2, 45001: 12}
	for i, want := range wantIDs {
		if entries[i].ItemID != want {
			t.Fatalf("记录 %d id = %d，期望 %d", i, entries[i].ItemID, want)
		}
		if entries[i].Dura != wantDura[want] {
			t.Fatalf("记录 %d id=%d 耐久 = %d，期望 %d", i, want, entries[i].Dura, wantDura[want])
		}
		// 附加字段 = 卖出价：装备表价格 4/20 的 60% = 2/12
		if entries[i].Extra != wantPrice[want] {
			t.Fatalf("记录 %d id=%d 附加 = %d，期望卖出价 %d", i, want, entries[i].Extra, wantPrice[want])
		}
	}
}

// TestShop09SellList1BOff 关掉开关时退回空 0x1B（旧行为）。
func TestShop09SellList1BOff(t *testing.T) {
	c, sock, cleanup := setupShopSellTest(t, map[int]int{31007: 2})
	defer cleanup()
	cfg.ShopSellList1B = false

	handleShop09(c, []byte{0x3B, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00})

	if r1b := longFramesByCmd(sock, cmdItemRefresh1B); len(r1b) != 0 {
		t.Fatalf("关掉开关后不应有带物品的长 0x1B，实际 %d 帧", len(r1b))
	}
}

// TestShopSellList1BPrice 照私服样本：每种物品一条记录、附加字段=卖出价。
func TestShopSellList1BPrice(t *testing.T) {
	c, sock, cleanup := setupShopSellTest(t, map[int]int{31007: 3})
	defer cleanup()

	c.sendShopSellList1B()

	r1b := longFramesByCmd(sock, cmdItemRefresh1B)
	if len(r1b) != 1 {
		t.Fatalf("应发 1 帧长 0x1B，实际 %d", len(r1b))
	}
	entries := parseItemRefreshPayload(r1b[0])
	if len(entries) != 1 {
		t.Fatalf("同种物品应只有 1 条记录（附加带卖出价），实际 %d", len(entries))
	}
	if entries[0].ItemID != 31007 {
		t.Fatalf("id = %d，期望 31007", entries[0].ItemID)
	}
	if entries[0].Extra != 2 {
		t.Fatalf("附加 = %d，期望卖出价 2（价格 4 的 60%%）", entries[0].Extra)
	}
}

// TestShopSellList1BEmpty 背包空时发空 0x1B，不发长包。
func TestShopSellList1BEmpty(t *testing.T) {
	c, sock, cleanup := setupShopSellTest(t, nil)
	defer cleanup()

	c.sendShopSellList1B()

	if r1b := longFramesByCmd(sock, cmdItemRefresh1B); len(r1b) != 0 {
		t.Fatalf("背包空时不应发长 0x1B，实际 %d 帧", len(r1b))
	}
}

// TestShopSellList1BFrameBytes 逐字节对齐私服样本：寿桃 31007 耐久50 → <u32 id><u8 dura><u32 卖出价>。
func TestShopSellList1BFrameBytes(t *testing.T) {
	entries := []itemRefreshEntry{{ItemID: 31007, Dura: 50, Extra: 2}}
	got := buildItemRefreshPayload(entries)
	if len(got) != 9 {
		t.Fatalf("载荷长度 = %d，期望 9", len(got))
	}
	if id := binary.LittleEndian.Uint32(got[0:4]); id != 31007 {
		t.Fatalf("id = %d，期望 31007", id)
	}
	if got[4] != 50 {
		t.Fatalf("耐久 = %d，期望 50", got[4])
	}
	if extra := binary.LittleEndian.Uint32(got[5:9]); extra != 2 {
		t.Fatalf("附加 = %d，期望卖出价 2", extra)
	}
}

// 装备表价为 1 的物品（如木剑 12048）60% 取整后是 0，
// 客户端卖出页收到 0 就不会把物品放进卖出栏，必须给最低 1 两。
func TestLoginItemSellPriceMinOne(t *testing.T) {
	_, _, cleanup := setupShopSellTest(t, nil)
	defer cleanup()
	setup.tables.Equipment[12048] = &jydata.Equipment{ItemID: 12048, Name: "木剑", Price: 1}

	if got := loginItemSellPrice(12048); got != 1 {
		t.Fatalf("价格 1 的木剑卖出价 = %d，期望最低 1", got)
	}
	if got := loginItemSellPrice(31007); got != 2 {
		t.Fatalf("价格 4 的寿桃卖出价 = %d，期望 2（60%%）", got)
	}
	if got := loginItemSellPrice(45001); got != 12 {
		t.Fatalf("价格 20 的钓竿卖出价 = %d，期望 12（60%%）", got)
	}
}
