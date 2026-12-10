package main

// 商店卖出（官服真帧 C→S 0x32）回归测试。
// 2026-12-10 官服抓包定案：见 recycle.go / docs/商店卖出.md。
// 关键回归：0x32 绝不能当心跳吞掉，否则客户端点卖出后界面卡住。

import (
	"encoding/binary"
	"testing"

	"jyserver/internal/jydata"
	"jyserver/internal/jyevents"
)

func setupSellTest(t *testing.T, items map[int]int) (*Conn, *captureSock, func()) {
	t.Helper()
	oldCfg, oldTables, oldStore := cfg, setup.tables, setup.store
	cfg = defaultServerConfig()
	cfg.TradeSkillExpMul = 1
	setup.store = nil // 落盘自动跳过，测试不碰真实存档
	setup.tables = &jydata.Tables{Equipment: map[uint32]*jydata.Equipment{
		33001: {ItemID: 33001, Name: "清水", Durability: 200, Price: 2, Trade: 1},
		31007: {ItemID: 31007, Name: "寿桃", Durability: 50, Price: 4, Trade: 1},
		45001: {ItemID: 45001, Name: "钓竿", Durability: 60, Price: 20, Trade: 1},
		99999: {ItemID: 99999, Name: "绑定物", Durability: 60, Price: 10, Trade: 0},
	}}

	sock := &captureSock{}
	c := &Conn{log: &Logger{}, sock: sock}
	c.evState = jyevents.NewState()
	for id, n := range items {
		c.evState.Items[id] = n
	}
	c.moneyNow = 0
	c.moneyInit = true

	return c, sock, func() { cfg, setup.tables, setup.store = oldCfg, oldTables, oldStore }
}

func sellLineBytes(id uint32, dura byte, price uint32) []byte {
	b := make([]byte, 9)
	binary.LittleEndian.PutUint32(b[0:4], id)
	b[4] = dura
	binary.LittleEndian.PutUint32(b[5:9], price)
	return b
}

func TestParseSell32(t *testing.T) {
	args := append(sellLineBytes(33001, 200, 1), sellLineBytes(45001, 60, 12)...)
	lines := parseSell32(args)
	if len(lines) != 2 {
		t.Fatalf("解析出 %d 条，期望 2", len(lines))
	}
	if lines[0].ItemID != 33001 || lines[0].Dura != 200 || lines[0].Price != 1 {
		t.Fatalf("第 1 条解析错：%+v", lines[0])
	}
	if lines[1].ItemID != 45001 || lines[1].Price != 12 {
		t.Fatalf("第 2 条解析错：%+v", lines[1])
	}
	if got := parseSell32([]byte{1, 2, 3}); len(got) != 0 {
		t.Fatalf("不足 9 字节应忽略，实际 %d 条", len(got))
	}
}

// TestSell32SingleFrameBytes 单次卖出：逐字节对齐官服真帧。
// 官服样本：0x34 len=10 payload=01 E9 80 00 00 C8 0D 0C 03 00
func TestSell32SingleFrameBytes(t *testing.T) {
	c, sock, cleanup := setupSellTest(t, map[int]int{33001: 5})
	defer cleanup()

	handleSell32(c, sellLineBytes(33001, 200, 999)) // 客户端乱报价，服务端按装备表价

	dels := framesByCmd(sock, cmdItemDel34)
	if len(dels) != 1 {
		t.Fatalf("应发 1 帧 0x34，实际 %d", len(dels))
	}
	d := dels[0]
	if len(d) != 10 {
		t.Fatalf("0x34 长度 %d，期望 10", len(d))
	}
	if d[0] != 0x01 {
		t.Fatalf("0x34[0]=%02X，期望 01", d[0])
	}
	if id := binary.LittleEndian.Uint32(d[1:5]); id != 33001 {
		t.Fatalf("0x34 id=%d，期望 33001", id)
	}
	if d[5] != 200 {
		t.Fatalf("0x34 耐久=%d，期望 200", d[5])
	}

	// 清水价格 2 × 60% = 1（不采信客户端报价 999）
	acks := framesByCmd(sock, cmdAttr7B)
	if len(acks) != 1 {
		t.Fatalf("应发 1 帧 0x7B，实际 %d", len(acks))
	}
	a := acks[0]
	if len(a) != 12 {
		t.Fatalf("0x7B 长度 %d，期望 12", len(a))
	}
	if id := binary.LittleEndian.Uint16(a[0:2]); id != 0x01AC {
		t.Fatalf("0x7B 首属性 id=%04X，期望 01AC", id)
	}
	if id := binary.LittleEndian.Uint16(a[6:8]); id != 0x01AD {
		t.Fatalf("0x7B 次属性 id=%04X，期望 01AD", id)
	}
	if gain := binary.LittleEndian.Uint32(a[8:12]); gain != 1 {
		t.Fatalf("0x7B 收益=%d，期望 1（装备表价六折）", gain)
	}

	// 扣账本 + 金钱 + 熟练度
	if c.evState.Items[33001] != 4 {
		t.Fatalf("剩余清水 %d，期望 4", c.evState.Items[33001])
	}
	if c.moneyNow != 1 {
		t.Fatalf("金钱 %d，期望 1", c.moneyNow)
	}
	if c.evState.Attrs[attrTradeSkillExp] <= 0 {
		t.Fatalf("交易之道熟练度未增长：%d", c.evState.Attrs[attrTradeSkillExp])
	}
}

// TestSell32Batch 批量卖出（2 件）应一帧 0x34 带两条记录、一次扣清。
func TestSell32Batch(t *testing.T) {
	c, sock, cleanup := setupSellTest(t, map[int]int{33001: 2})
	defer cleanup()

	args := append(sellLineBytes(33001, 200, 1), sellLineBytes(33001, 200, 1)...)
	handleSell32(c, args)

	dels := framesByCmd(sock, cmdItemDel34)
	if len(dels) != 1 {
		t.Fatalf("应发 1 帧 0x34，实际 %d", len(dels))
	}
	if len(dels[0]) != 20 {
		t.Fatalf("批量 0x34 长度 %d，期望 20", len(dels[0]))
	}
	if _, ok := c.evState.Items[33001]; ok {
		t.Fatalf("卖完后背包不应还有清水：%d", c.evState.Items[33001])
	}
	if c.moneyNow != 2 {
		t.Fatalf("金钱 %d，期望 2", c.moneyNow)
	}
}

// TestSell32Reject 不可交易 / 数量不足整单拒绝，不扣任何东西、不发删物品帧。
func TestSell32Reject(t *testing.T) {
	c, sock, cleanup := setupSellTest(t, map[int]int{99999: 1})
	defer cleanup()

	args := append(sellLineBytes(99999, 60, 6), sellLineBytes(33001, 200, 1)...)
	handleSell32(c, args)

	if got := framesByCmd(sock, cmdItemDel34); len(got) != 0 {
		t.Fatalf("拒绝时不应发 0x34，实际 %d 帧", len(got))
	}
	if c.moneyNow != 0 {
		t.Fatalf("拒绝时金钱不应变化：%d", c.moneyNow)
	}
	if c.evState.Items[99999] != 1 {
		t.Fatalf("拒绝时物品不应扣：%d", c.evState.Items[99999])
	}
}

// TestSell32Empty0AAck 官服卖出后客户端发空 0x0A 请求提交，服务端必须回空包。
// 缺这一帧时客户端背包记录表不落账，关窗重开仍显示已卖掉的东西。
func TestSell32Empty0AAck(t *testing.T) {
	c, sock, cleanup := setupSellTest(t, nil)
	defer cleanup()

	handleBuy0A(c, nil)

	acks := framesByCmd(sock, cmdBuy0A)
	if len(acks) != 1 {
		t.Fatalf("应回 1 帧空 0x0A，实际 %d 帧", len(acks))
	}
	if len(acks[0]) != 0 {
		t.Fatalf("0x0A 应答应为空载荷，实际 % X", acks[0])
	}
}

// TestSell32IsNotNoisy 回归：0x32 不能在心跳白名单里，否则卖出请求被静默吞掉。
func TestSell32IsNotNoisy(t *testing.T) {
	if noisyCmds[cmdSell32] {
		t.Fatal("0x32 卖出请求被列为心跳，会被静默吞掉导致卖出界面卡住")
	}
}
