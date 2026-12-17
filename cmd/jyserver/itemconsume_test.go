package main

import (
	"bytes"
	"testing"

	"jyserver/internal/jydata"
	"jyserver/internal/jyevents"
)

// 2026-12-09 用户实测：把天王保命丹吃完、下线重登，丹又整批回来了。
//
// 两个独立原因叠加：
//  1. 31255 只在 装备数据.csv（itemtype2=220 可消耗品），**不在 药品.csv**，
//     所以 findMedicine 永远匹配不到，使用请求被当成「未匹配到药品」直接丢弃；
//  2. 即使命中了药品表，扣账那一段也被 if cfg.ItemUseCheck 包着，而默认配置是 0，
//     于是吃药从来不记账 —— 重登 sendBackpackOnLogin 按账本补发，药就复活了。

// TestBaoMingDanIsConsumableNotMedicine 钉死根因：31255 在装备表、不在药品表。
// 这条断言一旦变红，说明有人把 31255 加进了 药品.csv，需要同步检查 itemBaoMingDan 分支是否重复结算。
func TestBaoMingDanIsConsumableNotMedicine(t *testing.T) {
	tbl, err := loadTables("data")
	if err != nil {
		t.Fatalf("加载 data 表失败: %v", err)
	}
	if _, ok := tbl.Medicine[itemBaoMingDan]; ok {
		t.Fatalf("%d 出现在药品表里，与 itemBaoMingDan 专用分支冲突", itemBaoMingDan)
	}
	eq := tbl.Equipment[itemBaoMingDan]
	if eq == nil {
		t.Fatalf("%d 不在装备表里", itemBaoMingDan)
	}
	if eq.Type2 != 220 {
		t.Fatalf("%d 的 itemtype2 = %d，期望 220（可消耗品）", itemBaoMingDan, eq.Type2)
	}
}

// TestConsumeItemRecordsEvenWithoutCheck 是本次修复的核心回归：
// item_use_check=0 只表示「不校验够不够」，**不表示不记账**。
func TestConsumeItemRecordsEvenWithoutCheck(t *testing.T) {
	oldCfg := cfg
	defer func() { cfg = oldCfg }()
	cfg = defaultServerConfig()
	cfg.ItemUseCheck = false

	c := &Conn{log: &Logger{}}
	c.evState = jyevents.NewState()
	c.evState.Items[31255] = 3

	left, ok := c.consumeItems(31255, 1)
	if !ok {
		t.Fatal("item_use_check=0 时不该拒绝")
	}
	if left != 2 || c.evState.Items[31255] != 2 {
		t.Fatalf("扣账后应剩 2 件，实际 left=%d 账本=%d", left, c.evState.Items[31255])
	}
}

// TestConsumeItemNeverGoesNegative 不校验时最多扣到 0，绝不让账本变负数。
func TestConsumeItemNeverGoesNegative(t *testing.T) {
	oldCfg := cfg
	defer func() { cfg = oldCfg }()
	cfg = defaultServerConfig()
	cfg.ItemUseCheck = false

	c := &Conn{log: &Logger{}}
	c.evState = jyevents.NewState()
	c.evState.Items[31255] = 1

	left, ok := c.consumeItems(31255, 5)
	if !ok {
		t.Fatal("不校验时不该拒绝")
	}
	if left != 0 {
		t.Fatalf("应扣到 0，实际 %d", left)
	}
	if _, exists := c.evState.Items[31255]; exists {
		t.Fatalf("扣到 0 后应从账本里删除，实际 %+v", c.evState.Items)
	}
}

// TestConsumeItemRejectsWhenCheckOn item_use_check=1 时账本不够要拒绝，且一件都不扣。
func TestConsumeItemRejectsWhenCheckOn(t *testing.T) {
	oldCfg := cfg
	defer func() { cfg = oldCfg }()
	cfg = defaultServerConfig()
	cfg.ItemUseCheck = true

	c := &Conn{log: &Logger{}}
	c.evState = jyevents.NewState()
	c.evState.Items[31255] = 1

	if _, ok := c.consumeItems(31255, 3); ok {
		t.Fatal("账本不够时应拒绝")
	}
	if c.evState.Items[31255] != 1 {
		t.Fatalf("拒绝时不能扣账，实际 %d", c.evState.Items[31255])
	}
}

// TestUseBaoMingDanConsumesAndFillsVitals 用真机帧跑完整链路：
// 扣 1 件 + 精/气/神/内 回满 + 0x0B 回声 + 0x7B 下发。
//
// 真机帧（15:34:50 日志）：17 7A 00 00 C8 01 46 02 00 00 0A
func TestUseBaoMingDanConsumesAndFillsVitals(t *testing.T) {
	oldCfg, oldTables := cfg, setup.tables
	defer func() { cfg, setup.tables = oldCfg, oldTables }()
	cfg = defaultServerConfig()
	cfg.ItemUseCheck = false
	setup.tables = jydata.NewTables()
	// 31255 刻意不放进 Medicine：它本来就不在药品表，这条分支就是要覆盖这个缺口。
	setup.tables.Equipment[itemBaoMingDan] = &jydata.Equipment{
		ItemID: itemBaoMingDan, Type2: 220, Name: "天王保命丹(绑)", Durability: 200,
	}

	sock := &captureSock{}
	c := &Conn{log: &Logger{}, sock: sock}
	c.evState = jyevents.NewState()
	c.evState.Items[itemBaoMingDan] = 30
	c.initVitals()
	// 先把四项扣掉一些，才能验证「回满」真的发生。
	c.addVitals(vitalsDelta{Jing: -100, Qi: -50, Shen: -100, Nei: -1})

	args := []byte{0x17, 0x7A, 0x00, 0x00, 0xC8, 0x01, 0x46, 0x02, 0x00, 0x00, 0x0A}
	handleUseItem(c, args)

	if got := c.evState.Items[itemBaoMingDan]; got != 29 {
		t.Fatalf("应扣 1 件剩 29，实际 %d", got)
	}

	v := c.vSnapshot()
	if v.Jing != v.JingMax || v.Qi != v.QiMax || v.Shen != v.ShenMax || v.Nei != v.NeiMax {
		t.Fatalf("精/气/神/内 应全部回满，实际 %+v", v)
	}

	echo := framesByCmd(sock, cmdUseItem0B)
	if len(echo) != 1 || len(echo[0]) != 6 {
		t.Fatalf("0x0B 回声应恰好一帧 6 字节，得到 %+v", echo)
	}
	for i := 0; i < 6; i++ {
		if echo[0][i] != args[i] {
			t.Fatalf("0x0B 回声第 %d 字节不一致：% X", i, echo[0])
		}
	}

	if len(framesByCmd(sock, cmdAttr7B)) == 0 {
		t.Fatal("回满后必须下发 0x7B，否则客户端面板还是旧值")
	}
	// 不该产生任何 0x77（这不是入包路径）
	if n := len(framesByCmd(sock, cmdItemIn77)); n != 0 {
		t.Fatalf("使用物品不该发 0x77，实际 %d 帧", n)
	}
}

// TestFindConsumableEquipmentIDSkipsNonConsumable 只有 itemtype2 ∈ {219,220} 才算可消耗品，
// 武器/防具/礼盒都不能被当成「吃掉的药」误扣账。
func TestFindConsumableEquipmentIDSkipsNonConsumable(t *testing.T) {
	oldTables := setup.tables
	defer func() { setup.tables = oldTables }()
	setup.tables = jydata.NewTables()
	setup.tables.Equipment[11047] = &jydata.Equipment{ItemID: 11047, Type2: 1, Name: "传家宝刀"}
	setup.tables.Equipment[itemBaoMingDan] = &jydata.Equipment{
		ItemID: itemBaoMingDan, Type2: 220, Name: "天王保命丹(绑)",
	}

	if id, _ := findConsumableEquipmentID([]byte{0xE7, 0x2B, 0x00, 0x00, 0xC8, 0x01}); id != 0 {
		t.Fatalf("武器 11047 不该被识别为可消耗品，得到 %d", id)
	}
	id, name := findConsumableEquipmentID([]byte{0x17, 0x7A, 0x00, 0x00, 0xC8, 0x01})
	if id != itemBaoMingDan {
		t.Fatalf("真机帧没识别出天王保命丹：got %d", id)
	}
	if name != "天王保命丹(绑)" {
		t.Fatalf("物品名 = %q", name)
	}
}

// TestMemoryBookRequiresFullStudyPoints 学点未满 65200 时拒绝使用记忆天书(空)。
func TestMemoryBookRequiresFullStudyPoints(t *testing.T) {
	oldCfg, oldTables := cfg, setup.tables
	defer func() { cfg, setup.tables = oldCfg, oldTables }()
	cfg = defaultServerConfig()
	cfg.ItemUseCheck = false
	setup.tables = jydata.NewTables()
	setup.tables.Equipment[memoryBookEmptyID] = &jydata.Equipment{
		ItemID: memoryBookEmptyID, Type2: 235, Name: "记忆天书(空)", Durability: 200,
	}
	setup.tables.Equipment[memoryBookFullID] = &jydata.Equipment{
		ItemID: memoryBookFullID, Type2: 235, Name: "记忆天书(满)", Durability: 200,
	}

	sock := &captureSock{}
	c := &Conn{log: &Logger{}, sock: sock}
	c.evState = jyevents.NewState()
	c.evState.Items[memoryBookEmptyID] = 1
	c.evState.Attrs[attrStudyPoints] = studyPointsCap - 1

	args := []byte{0x45, 0xE3, 0x00, 0x00, 0xC8, 0x01, 0x01, 0x00, 0x00, 0x00, 0x4E}
	handleUseItem(c, args)

	if got := c.evState.Items[memoryBookEmptyID]; got != 1 {
		t.Fatalf("学点未满时不该消耗空天书，实际 %d", got)
	}
	if got := c.evState.Items[memoryBookFullID]; got != 0 {
		t.Fatalf("学点未满时不该发满天书，实际 %d", got)
	}
	if got := c.evState.Attrs[attrStudyPoints]; got != studyPointsCap-1 {
		t.Fatalf("学点不应变化，实际 %d", got)
	}
	if n := len(framesByCmd(sock, cmdUseItem0B)); n != 0 {
		t.Fatalf("被拒时不该回 0x0B，实际 %d 帧", n)
	}
	if n := len(framesByCmd(sock, cmdItemIn77)); n != 0 {
		t.Fatalf("客户端不会扣除，被拒时不该补发 0x77，实际 %d 帧", n)
	}
	if n := len(framesByCmd(sock, cmdAttr7B)); n != 0 {
		t.Fatalf("客户端不会扣除，被拒时不该补发 0x7B，实际 %d 帧", n)
	}
	if n := len(framesByCmd(sock, cmdAccount)); n == 0 {
		t.Fatalf("被拒时应下发系统提示")
	}
}

// TestMemoryBookConvertsAndResetsStudyPoints 学点满 65200：空天书消失、满天书入包、学点清零。
func TestMemoryBookConvertsAndResetsStudyPoints(t *testing.T) {
	oldCfg, oldTables := cfg, setup.tables
	defer func() { cfg, setup.tables = oldCfg, oldTables }()
	cfg = defaultServerConfig()
	cfg.ItemUseCheck = false
	setup.tables = jydata.NewTables()
	setup.tables.Equipment[memoryBookEmptyID] = &jydata.Equipment{
		ItemID: memoryBookEmptyID, Type2: 235, Name: "记忆天书(空)", Durability: 200,
	}
	setup.tables.Equipment[memoryBookFullID] = &jydata.Equipment{
		ItemID: memoryBookFullID, Type2: 235, Name: "记忆天书(满)", Durability: 200,
	}

	sock := &captureSock{}
	c := &Conn{log: &Logger{}, sock: sock}
	c.evState = jyevents.NewState()
	c.evState.Items[memoryBookEmptyID] = 1
	c.evState.Attrs[attrStudyPoints] = studyPointsCap

	args := []byte{0x45, 0xE3, 0x00, 0x00, 0xC8, 0x01, 0x01, 0x00, 0x00, 0x00, 0x4E}
	handleUseItem(c, args)

	if got := c.evState.Items[memoryBookEmptyID]; got != 0 {
		t.Fatalf("空天书应被消耗，实际 %d", got)
	}
	if got := c.evState.Items[memoryBookFullID]; got != 1 {
		t.Fatalf("应获得 1 本记忆天书(满)，实际 %d", got)
	}
	if got := c.evState.Attrs[attrStudyPoints]; got != 0 {
		t.Fatalf("学点应清零，实际 %d", got)
	}

	// 客户端已本地扣掉空天书与学点，服务端只记账，不再发 0x0B/0x7B。
	if got := framesByCmd(sock, cmdUseItem0B); len(got) != 0 {
		t.Fatalf("不该回 0x0B 删除帧，得到 % X", got)
	}
	wantIn := []byte{0x46, 0xE3, 0x00, 0x00, 0xC8, 0x01} // 58182=0xE346，耐久 200
	if got := framesByCmd(sock, cmdItemIn77); len(got) != 1 || !bytes.Equal(got[0], wantIn) {
		t.Fatalf("0x77 应为 % X，得到 % X", wantIn, got)
	}
	if got := framesByCmd(sock, cmdAttr7B); len(got) != 0 {
		t.Fatalf("客户端已本地扣学点，不该再发 0x7B，得到 % X", got)
	}
	if got := framesByCmd(sock, cmdItemRefresh1B); len(got) != 0 {
		t.Fatalf("不是新获得物品，不该发 0x1B 新物品标记，得到 % X", got)
	}
	if n := len(framesByCmd(sock, cmdAccount)); n != 0 {
		t.Fatalf("不是新获得物品，不该发 0x14 系统通知，实际 %d 帧", n)
	}
}

// TestMemoryBookFullRequiresZeroStudyPoints 学点不为 0 时拒绝取出记忆天书(满)。
func TestMemoryBookFullRequiresZeroStudyPoints(t *testing.T) {
	oldCfg, oldTables := cfg, setup.tables
	defer func() { cfg, setup.tables = oldCfg, oldTables }()
	cfg = defaultServerConfig()
	cfg.ItemUseCheck = false
	setup.tables = jydata.NewTables()
	setup.tables.Equipment[memoryBookFullID] = &jydata.Equipment{
		ItemID: memoryBookFullID, Type2: 235, Name: "记忆天书(满)", Durability: 200,
	}

	sock := &captureSock{}
	c := &Conn{log: &Logger{}, sock: sock}
	c.evState = jyevents.NewState()
	c.evState.Items[memoryBookFullID] = 1
	c.evState.Attrs[attrStudyPoints] = 1

	args := []byte{0x46, 0xE3, 0x00, 0x00, 0xC8, 0x01, 0x09, 0x00, 0x00, 0x00, 0x02}
	handleUseItem(c, args)

	if got := c.evState.Items[memoryBookFullID]; got != 1 {
		t.Fatalf("学点不为 0 时不该消耗满天书，实际 %d", got)
	}
	if got := c.evState.Attrs[attrStudyPoints]; got != 1 {
		t.Fatalf("学点不应变化，实际 %d", got)
	}
	if n := len(framesByCmd(sock, cmdUseItem0B)); n != 0 {
		t.Fatalf("被拒时不该回 0x0B，实际 %d 帧", n)
	}
	if n := len(framesByCmd(sock, cmdItemIn77)); n != 0 {
		t.Fatalf("被拒时不该发 0x77，实际 %d 帧", n)
	}
	if n := len(framesByCmd(sock, cmdAttr7B)); n != 0 {
		t.Fatalf("被拒时不该发 0x7B，实际 %d 帧", n)
	}
	if n := len(framesByCmd(sock, cmdAccount)); n == 0 {
		t.Fatalf("被拒时应发 0x14 系统提示，实际 0 帧")
	}
}

// TestMemoryBookFullWithdrawsStudyPoints 学点为 0：满天书消耗、学点补满 65200、不补发空天书。
func TestMemoryBookFullWithdrawsStudyPoints(t *testing.T) {
	oldCfg, oldTables := cfg, setup.tables
	defer func() { cfg, setup.tables = oldCfg, oldTables }()
	cfg = defaultServerConfig()
	cfg.ItemUseCheck = false
	setup.tables = jydata.NewTables()
	setup.tables.Equipment[memoryBookFullID] = &jydata.Equipment{
		ItemID: memoryBookFullID, Type2: 235, Name: "记忆天书(满)", Durability: 200,
	}

	sock := &captureSock{}
	c := &Conn{log: &Logger{}, sock: sock}
	c.evState = jyevents.NewState()
	c.evState.Items[memoryBookFullID] = 1
	c.evState.Attrs[attrStudyPoints] = 0

	args := []byte{0x46, 0xE3, 0x00, 0x00, 0xC8, 0x01, 0x09, 0x00, 0x00, 0x00, 0x02}
	handleUseItem(c, args)

	if got := c.evState.Items[memoryBookFullID]; got != 0 {
		t.Fatalf("满天书应被消耗，实际 %d", got)
	}
	if got := c.evState.Items[memoryBookEmptyID]; got != 0 {
		t.Fatalf("不该补发空天书，实际 %d", got)
	}
	if got := c.evState.Attrs[attrStudyPoints]; got != studyPointsCap {
		t.Fatalf("学点应恢复上限 %d，实际 %d", studyPointsCap, got)
	}

	// 客户端已本地扣满天书、补学点，服务端只记账，不下发任何帧。
	if n := len(framesByCmd(sock, cmdUseItem0B)); n != 0 {
		t.Fatalf("不该回 0x0B，实际 %d 帧", n)
	}
	if n := len(framesByCmd(sock, cmdItemIn77)); n != 0 {
		t.Fatalf("不该发 0x77，实际 %d 帧", n)
	}
	if n := len(framesByCmd(sock, cmdAttr7B)); n != 0 {
		t.Fatalf("客户端已本地补学点，不该发 0x7B，实际 %d 帧", n)
	}
	if n := len(framesByCmd(sock, cmdItemRefresh1B)); n != 0 {
		t.Fatalf("不该发 0x1B，实际 %d 帧", n)
	}
	if n := len(framesByCmd(sock, cmdAccount)); n != 0 {
		t.Fatalf("不该发 0x14 系统通知，实际 %d 帧", n)
	}
}
