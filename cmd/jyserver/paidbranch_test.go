package main

// 文档 72 §34/§35：拜师标记 50505 的真实协议载体。
//
// 旧版曾用改写 0x7D 的办法模拟"已付费树"，已推翻：真机证明 0x7D 改不了客户端
// 本地对话树，客户端点「我想学武」仍发页1；官服服务端根本不改写对话页。
// 真正机制：
//   付款当场 S→C 0x77 [50505][C8][01]  （pay_snapshot.log 18:06:02.779）
//   重登恢复 S→C 0x1E 物品区带 50505   （relogin_snapshot.log 18:10:00.491 @0x214）
// 客户端据此把 50505 当普通物品放进本地持有物列表，自己翻对话树。

import (
	"bytes"
	"strings"
	"testing"

	"jyserver/internal/jyevents"
	"jyserver/internal/jyproto"
)

// 用真表形状构造会扣 300 的 (2824,3)。
//
// 2026-12-13 起 0x6B 的选项数由 type 列决定（私服 `奖励数`），所以这里必须
// 把用例用到的页一并声明，否则表缺项会退化成「默认回 1 个」。
func paidBranchEvents(t *testing.T) *jyevents.Script {
	t.Helper()
	sc, err := jyevents.Load(strings.NewReader(
		"//map,_,eventid,name,type,need,excl,result,enabled\n" +
			"2824,0,1,,1, , , ,1\n" +
			"2824,0,3,拜师,3, , ,属:金钱:-300;标记:50505:1,1\n" +
			"2824,0,5,,2, , , ,1\n"))
	if err != nil {
		t.Fatalf("构造 (2824,3) 事件失败: %v", err)
	}
	return sc
}

// 官服付款真帧载荷：itemID=50505 + 00 00 + 耐久200 + 数量1。
var l1MarkItemIn = []byte{0x49, 0xC5, 0x00, 0x00, 0xC8, 0x01}

// 付款末级：官服只发 0x7B 金钱 + 0x77 标记入包，对话树由客户端自己翻。
// 这里同时确认 0x7B 在前、0x77 在后（真帧顺序）。
func TestPaidEventSendsMarkItemIn(t *testing.T) {
	savedSetup := setup
	defer func() { setup = savedSetup }()
	setup.events = paidBranchEvents(t)
	setup.money = 1000

	sock := &captureSock{}
	c := &Conn{log: &Logger{}, sock: sock, moneyNow: 1000, moneyInit: true}
	c.evState = jyevents.NewState()

	c.execClickEvent(2824, 3)

	frames := framesByCmd(sock, 0x77)
	if len(frames) != 1 {
		t.Fatalf("首次付费应发 1 帧 0x77，实际 %d", len(frames))
	}
	if !bytes.Equal(frames[0], l1MarkItemIn) {
		t.Fatalf("0x77 = % X，want 官服真帧 % X", frames[0], l1MarkItemIn)
	}
	// 顺序：0x7B（金钱）在前，0x77（标记入包）在后。
	all := sock.frames
	idx7B, idx77 := -1, -1
	for i, f := range all {
		if len(f) < 4 || f[0] != 0xF4 {
			continue
		}
		if f[3] == 0x7B && idx7B < 0 {
			idx7B = i
		}
		if f[3] == 0x77 && idx77 < 0 {
			idx77 = i
		}
	}
	if idx7B < 0 || idx77 < 0 || idx7B >= idx77 {
		t.Fatalf("顺序应为 0x7B 先于 0x77，实际 idx7B=%d idx77=%d", idx7B, idx77)
	}
	if c.evState.Marks[50505] != 1 {
		t.Fatalf("标记 50505 应为 1，实际 %d", c.evState.Marks[50505])
	}
}

// 已持有 50505 时重复点末级：账本侧跳过扣钱，也不再发 0x77（官服只有首次付费才发）。
func TestPaidEventAlreadyHasMarkNoResend(t *testing.T) {
	savedSetup := setup
	defer func() { setup = savedSetup }()
	setup.events = paidBranchEvents(t)
	setup.money = 1000

	sock := &captureSock{}
	c := &Conn{log: &Logger{}, sock: sock, moneyNow: 1000, moneyInit: true}
	c.evState = jyevents.NewState()
	c.evState.Marks[50505] = 1

	c.execClickEvent(2824, 3)

	if n := len(framesByCmd(sock, 0x77)); n != 0 {
		t.Fatalf("标记已存在不应再发 0x77，实际 %d 帧", n)
	}
	if c.moneyNow != 1000 {
		t.Fatalf("标记已存在不应重复扣钱，金钱变成 %d", c.moneyNow)
	}
}

// 0x6B 的页号永远是客户端请求的那一页——服务端不改写对话树。
// 选项数按事件表 type 倒取（2026-12-13 起），所以三条真帧分别对应
// type=1 / 表缺项默认 1 / type=2，服务端只照表回，不替客户端选树。
func TestClick6BAlwaysEchoesRequestedPage(t *testing.T) {
	savedSetup := setup
	defer func() { setup = savedSetup }()
	setup.events = paidBranchEvents(t)

	for _, tc := range []struct {
		name string
		hex  string
		want []byte
	}{
		{
			"付款树页1",
			"5B 03 00 00 08 0B 01 00 02 00 00 00 46 00 79 86 FD FF 02 00 00 01 00 01 00 00 00",
			[]byte{0x01, 0x00, 0x01, 0x00},
		},
		{
			// 官服 L1 clearpoint_reference.log #807 真帧。
			"已付费树页4",
			"11 04 00 00 08 0B 04 00 47 00 00 00 7C 00 0B 85 FD FF 01 04 00 06 00 9C 04",
			[]byte{0x04, 0x00, 0x06, 0x00},
		},
		{
			"已付费树页5",
			"C8 02 00 00 08 0B 05 00 4C 00 00 00 D0 01 0A D4 00 00 01 05 00 07 00 08 00 9C 04",
			[]byte{0x05, 0x00, 0x07, 0x00, 0x08, 0x00},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sock := &captureSock{}
			c := &Conn{log: &Logger{}, sock: sock, moneyNow: 100000, moneyInit: true}
			c.evState = jyevents.NewState()
			c.evState.Marks[50505] = 1

			raw, err := parseHex(tc.hex)
			if err != nil {
				t.Fatal(err)
			}
			handleClick6B(c, raw)

			frames := framesByCmd(sock, 0x7D)
			if len(frames) != 1 {
				t.Fatalf("应回 1 帧 0x7D，实际 %d", len(frames))
			}
			if !bytes.Equal(frames[0], tc.want) {
				t.Fatalf("0x7D = % X，want（原样回显）% X", frames[0], tc.want)
			}
		})
	}
}

// 重登：0x1E 物品区要带上存档已有的 50505。
//
// 2026-12-07 修正：官服模板物品区是写满的（1413 样本 90/90），没有空槽可覆盖，
// 所以标记是「在物品区末尾插一条 + 条数加 1」，载荷从 1413 变 1418。
// 旧实现扫空槽会一路扫进装备区（0x1C9 = 头盔槽），标记其实从没进过背包。
func TestCharDataMarksPaidBranch(t *testing.T) {
	raw := jyproto.CharTemplateNew()
	countBefore, err := charDataItemCount(raw)
	if err != nil {
		t.Fatalf("读模板条数失败: %v", err)
	}

	st := jyevents.NewState()
	st.Marks[50505] = 1
	out, n, err := patchCharDataMarks(raw, st)
	if err != nil {
		t.Fatalf("写标记失败: %v", err)
	}
	if n != 1 {
		t.Fatalf("应写 1 个标记，实际 %d", n)
	}
	if len(out) != len(raw)+charItemSlotStep {
		t.Fatalf("载荷长度 = %d，期望 %d", len(out), len(raw)+charItemSlotStep)
	}
	countAfter, err := charDataItemCount(out)
	if err != nil {
		t.Fatalf("读新条数失败: %v", err)
	}
	if countAfter != countBefore+1 {
		t.Fatalf("物品条数 = %d，期望 %d", countAfter, countBefore+1)
	}

	// 插入位置必须是物品区末尾（即原装备区起点 0x1C9），且记录内容对
	slotBase := charItemSlotStart + countBefore*charItemSlotStep
	want := []byte{0x49, 0xC5, 0x00, 0x00, 0xC8}
	if !bytes.Equal(out[slotBase:slotBase+charItemSlotStep], want) {
		t.Fatalf("插入槽 = % X，want % X", out[slotBase:slotBase+charItemSlotStep], want)
	}
	// 物品记录区必须逐字节不变（只有 0x5 的条数字段会变），装备区还没动过
	if !bytes.Equal(out[charItemSlotStart:slotBase], raw[charItemSlotStart:slotBase]) {
		t.Fatalf("原有物品记录被改动")
	}
	t.Logf("50505 插入 Go 1413 模板 @0x%X（idx=%d），新条数 %d", slotBase, countBefore, countAfter)
}

// 重复调用不能写两次；空状态不写；无 L1 证据的标记不写。
func TestCharDataMarksIdempotent(t *testing.T) {
	raw := jyproto.CharTemplateNew()
	st := jyevents.NewState()
	st.Marks[50505] = 1
	st.Marks[50058] = 1 // 西夏武馆标记没有 0x77 入包真帧，不应写 0x1E

	out, n, err := patchCharDataMarks(raw, st)
	if err != nil || n != 1 {
		t.Fatalf("首次应写 1 个，实际 n=%d err=%v", n, err)
	}
	out2, n2, err := patchCharDataMarks(out, st)
	if err != nil || n2 != 0 {
		t.Fatalf("重复应写 0 个，实际 n=%d err=%v", n2, err)
	}
	if len(out2) != len(out) {
		t.Fatalf("重复调用改变了载荷长度：%d → %d", len(out), len(out2))
	}
	// 确认只有一个 50505 记录，且只在物品区内
	cnt := 0
	total, _ := charDataItemCount(out2)
	for i := 0; i < total; i++ {
		off := charItemSlotStart + i*charItemSlotStep
		if uint16(out2[off])|uint16(out2[off+1])<<8 == 50505 {
			cnt++
		}
	}
	if cnt != 1 {
		t.Fatalf("50505 记录应有 1 个，实际 %d", cnt)
	}
}

// TestTemplateInitialItems 模板物品区 = 新号初始物品来源，清水应为 5 件。
func TestTemplateInitialItems(t *testing.T) {
	items := templateInitialItems(jyproto.CharTemplateNew())
	if items[33001] != 5 {
		t.Fatalf("模板初始清水 = %d，期望 5", items[33001])
	}
	total := 0
	for _, n := range items {
		total += n
	}
	if total != 90 {
		t.Fatalf("模板初始物品总件数 = %d，期望 90", total)
	}
}

// TestApplyBuildCharSeedsTemplateItems 建角时模板物品必须一次性写进新账号账本，
// 之后该账号的物品只读自己的存档，模板不再参与。
func TestApplyBuildCharSeedsTemplateItems(t *testing.T) {
	oldStore := setup.store
	setup.store = nil // 落盘跳过，不碰真实存档
	defer func() { setup.store = oldStore }()

	c := &Conn{log: &Logger{}, newAccount: true, evState: jyevents.NewState()}
	c.applyBuildChar(&buildCharReq{Map: 2822})

	if got := c.evState.Items[33001]; got != 5 {
		t.Fatalf("建角后账本清水 = %d，期望模板初始的 5 件", got)
	}
	total := 0
	for _, n := range c.evState.Items {
		total += n
	}
	if total != 90 {
		t.Fatalf("建角后账本物品总件数 = %d，期望 90", total)
	}
}

// TestPatchCharDataBackpackOldAccount 老号物品区直接由存档构造：
// 模板里的 90 件（含 5 瓶清水）不能出现，存档里的物品按件展开写进去。
func TestPatchCharDataBackpackOldAccount(t *testing.T) {
	raw := jyproto.CharTemplateNew()

	st := jyevents.NewState()
	st.Items[33001] = 2 // 真账本里的 2 瓶清水
	st.Items[31007] = 1 // 寿桃

	out, err := patchCharDataBackpack(raw, st, false)
	if err != nil {
		t.Fatalf("老号构造物品区失败: %v", err)
	}
	n, err := charDataItemCount(out)
	if err != nil {
		t.Fatalf("读新条数失败: %v", err)
	}
	if n != 3 {
		t.Fatalf("物品条数 = %d，期望存档 2+1=3 件", n)
	}
	got := map[uint16]int{}
	for i := 0; i < n; i++ {
		off := charItemSlotStart + i*charItemSlotStep
		id := uint16(out[off]) | uint16(out[off+1])<<8
		got[id]++
		if out[off+2] != 0 || out[off+3] != 0 {
			t.Fatalf("记录 %d 保留字节应为 00 00，实际 % X", i, out[off:off+5])
		}
	}
	if got[33001] != 2 || got[31007] != 1 {
		t.Fatalf("物品区 = %v，期望 33001×2 + 31007×1", got)
	}
	// 模板里的其他物品（37682 等）不能残留
	if got[37682] != 0 {
		t.Fatalf("模板物品 37682 未被清掉")
	}
}

// TestPatchCharDataBackpackNewAccount 新号保留模板物品区（首次背包）。
func TestPatchCharDataBackpackNewAccount(t *testing.T) {
	raw := jyproto.CharTemplateNew()
	out, err := patchCharDataBackpack(raw, nil, true)
	if err != nil {
		t.Fatalf("新号构造物品区失败: %v", err)
	}
	if !bytes.Equal(out, raw) {
		t.Fatal("新号应原样保留模板物品区")
	}
}

// TestClearTemplateBagItems 模板里烘焙的 5 瓶清水必须清掉。
// 它们不在服务端账本里，卖出页看不见，喝完重登又会被下一包 0x1E 写回来。
func TestClearTemplateBagItems(t *testing.T) {
	raw := jyproto.CharTemplateNew()
	n, err := charDataItemCount(raw)
	if err != nil {
		t.Fatalf("读模板条数失败: %v", err)
	}
	water := 0
	for i := 0; i < n; i++ {
		off := charItemSlotStart + i*charItemSlotStep
		if uint16(raw[off])|uint16(raw[off+1])<<8 == 33001 {
			water++
		}
	}
	if water != 5 {
		t.Fatalf("模板应含 5 瓶清水，实际 %d", water)
	}

	out, err := clearTemplateBagItems(raw)
	if err != nil {
		t.Fatalf("清理模板物品区失败: %v", err)
	}
	if len(out) != len(raw) {
		t.Fatalf("清理改变了包长：%d → %d", len(raw), len(out))
	}
	n2, err := charDataItemCount(out)
	if err != nil || n2 != n {
		t.Fatalf("清理改变了条数：%d → %d err=%v", n, n2, err)
	}
	for i := 0; i < n; i++ {
		off := charItemSlotStart + i*charItemSlotStep
		for j := 0; j < charItemSlotStep; j++ {
			if out[off+j] != 0 {
				t.Fatalf("槽 %d 未清空：% X", i, out[off:off+charItemSlotStep])
			}
		}
	}
	// 装备区起点必须不变（条数未变）
	if off1, _ := charDataItemEquipOffset(raw); off1 != charItemSlotStart+n*charItemSlotStep {
		t.Fatalf("原装备区起点算错：%X", off1)
	}
	if off2, _ := charDataItemEquipOffset(out); off2 != charItemSlotStart+n*charItemSlotStep {
		t.Fatalf("清理后装备区起点变了：%X", off2)
	}

	// 清槽后再写标记，标记仍应出现在物品区末尾且只有一条。
	st := jyevents.NewState()
	st.Marks[50505] = 1
	marked, nMark, err := patchCharDataMarks(out, st)
	if err != nil || nMark != 1 {
		t.Fatalf("写标记失败 n=%d err=%v", nMark, err)
	}
	if got := uint16(marked[charItemSlotStart+n*charItemSlotStep]) |
		uint16(marked[charItemSlotStart+n*charItemSlotStep+1])<<8; got != 50505 {
		t.Fatalf("标记槽 id=%d，期望 50505", got)
	}
}

// 官服 1493 真帧金标准：0x1E len=1493，物品区 0x7 起步长5，
// 50505 在 idx=105（0x214）；之后的 0x219 起为空槽。
// 这里用真帧的槽字节钉死网格与载荷格式（不依赖抓包文件）。
func TestOfficial1493ItemSlotGrid(t *testing.T) {
	// 真帧 0x214 槽字节 = 49 C5 00 00 C8，与 0x77 入包载荷前 5 字节一致。
	officialSlot := []byte{0x49, 0xC5, 0x00, 0x00, 0xC8}
	if !bytes.Equal(officialSlot, l1MarkItemIn[:5]) {
		t.Fatalf("真帧 0x1E 槽字节与 0x77 载荷前 5 字节不符")
	}
	// idx=105 对应绝对偏移 0x7 + 105*5 = 0x214。
	off := charItemSlotStart + 105*charItemSlotStep
	if off != 0x214 {
		t.Fatalf("idx=105 应落在 0x214，实际 0x%X", off)
	}
	// 50505 是最后一个有效槽；下一个槽 0x219 为空（全 0）。
	if off+charItemSlotStep != 0x219 {
		t.Fatalf("下一槽应为 0x219，实际 0x%X", off+charItemSlotStep)
	}
}
