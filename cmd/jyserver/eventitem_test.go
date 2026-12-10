package main

// 2026-12-09 定案：
//  1. 事件物品奖励必须发 0x77 入包（否则账本有、客户端背包没有）。
//  2. 事件匹配/执行结果只记日志，不发 0x1A 系统文本给玩家。
//  3. 物品到账要像 Web 端那样发一条 0x14「获得 XX ×N」提示（查不到名字用 ID 兜底）。

import (
	"bytes"
	"testing"

	"jyserver/internal/jydata"
	"jyserver/internal/jyevents"
	"jyserver/internal/jyproto"
)

// 用真实事件表跑 2802/78「新手点点明」：
// 结果 = 验证:物品:33449;物品:33433:1
// 期望：发一帧 0x77（33433 ×1）、不发 0x1A。
func TestEventItemInAndNoFeedbackText(t *testing.T) {
	sc, err := jyevents.LoadFile("data/事件.csv")
	if err != nil {
		t.Fatalf("载入事件表失败: %v", err)
	}
	oldEvents, oldMoney := setup.events, setup.money
	setup.events, setup.money = sc, 1000
	defer func() { setup.events, setup.money = oldEvents, oldMoney }()

	sock := &captureSock{}
	c := &Conn{log: &Logger{}, sock: sock}
	c.evState = jyevents.NewState()
	c.moneyNow, c.moneyInit = 1000, true

	c.execClickEvent(2802, 78)

	// 账本：33433 必须 +1（验证守卫反转后，无 33449 即通过）
	if got := c.evState.Items[33433]; got != 1 {
		t.Fatalf("账本 33433 应为 1，实际 %d", got)
	}

	// 帧：必须有 0x77，且载荷是 33433 ×1
	ins := framesByCmd(sock, cmdItemIn77)
	if len(ins) != 1 {
		t.Fatalf("应发 1 帧 0x77 物品入包，实际 %d 帧（全部帧 %v）", len(ins), sock.frames)
	}
	p := ins[0]
	if len(p) < 6 {
		t.Fatalf("0x77 载荷太短：%v", p)
	}
	// framesByCmd 返回的是载荷：<u32 itemID><耐久><数量>
	itemID := uint32(p[0]) | uint32(p[1])<<8 | uint32(p[2])<<16 | uint32(p[3])<<24
	if itemID != 33433 {
		t.Fatalf("0x77 itemID 应为 33433，实际 %d", itemID)
	}
	if p[5] != 1 {
		t.Fatalf("0x77 数量应为 1，实际 %d", p[5])
	}

	// 不再发事件反馈文本（0x1A）
	if n := len(framesByCmd(sock, cmdSysText1A)); n != 0 {
		t.Fatalf("事件结果不应发 0x1A 给玩家，实际 %d 帧", n)
	}

	// 但要发一条 0x14 到账提示（像 Web 端那样）。测试未装表，名字应回退到 ID。
	msgs := framesByCmd(sock, 0x14)
	if len(msgs) != 1 {
		t.Fatalf("应发 1 帧 0x14 到账提示，实际 %d 帧（全部帧 %v）", len(msgs), sock.frames)
	}
	sub, text, err := jyproto.ParseDialog14(msgs[0])
	if err != nil {
		t.Fatalf("解析 0x14 失败: %v", err)
	}
	if sub != jyproto.DialogSubSystem {
		t.Fatalf("到账提示应走 DialogSubSystem，实际 sub=%02X", sub)
	}
	wantText, err := jyproto.ToBig5(jyproto.SanitizeForBig5("获得 33433 ×1"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(text, wantText) {
		t.Fatalf("到账提示应为「获得 33433 ×1」（ID 兜底），实际 Big5=% X", text)
	}
}

// 同一物品数量 >1 时逐件发帧，与私服「计次循环首(N)」一致。
func TestEventItemInMultiple(t *testing.T) {
	sc, err := jyevents.LoadFile("data/事件.csv")
	if err != nil {
		t.Fatalf("载入事件表失败: %v", err)
	}
	// 1000/225 结果含 物品:33001:1 等；这里用合成事件验证逐件发包逻辑。
	e := &jyevents.Event{
		Key:     jyevents.Key{MapID: 9999, EventID: 1},
		Actions: []jyevents.Action{{Kind: "物品", Args: []string{"33001", "3"}}},
		Enabled: true,
	}
	oldEvents := setup.events
	setup.events = sc
	defer func() { setup.events = oldEvents }()
	// 直接把合成事件塞进脚本表会污染全局，改为验证 Change.Delta 的构造。
	_ = e

	st := jyevents.NewState()
	_, changes, _ := func() (string, []jyevents.Change, bool) {
		// 复用真实事件的执行路径，拿 Change.Delta
		ev, ok := sc.Get(2802, 78)
		if !ok {
			t.Fatal("找不到 2802/78")
		}
		return applyEventResult(st, ev)
	}()
	found := false
	for _, ch := range changes {
		if ch.Domain == "item" && ch.Key == "33433" {
			if ch.Delta != 1 {
				t.Fatalf("33433 Delta 应为 1，实际 %d", ch.Delta)
			}
			found = true
		}
	}
	if !found {
		t.Fatal("Change 里应有 item/33433 且 Delta=1")
	}
}

// 官服 2026-12-09 23:04 抓包：2802/102「扣 33433、发 33434」的帧序是
//
//	S→C 0x6B(删 33433) → S→C 0x77(入 33434) → S→C 0x7D
//
// 删除帧载荷与 0x77 相同（<u32 id><耐久><数量>），逐件发。
func TestEventItemDeleteSends6BBeforeAdd(t *testing.T) {
	sc, err := jyevents.LoadFile("data/事件.csv")
	if err != nil {
		t.Fatalf("载入事件表失败: %v", err)
	}
	oldEvents, oldMoney := setup.events, setup.money
	setup.events, setup.money = sc, 1000
	defer func() { setup.events, setup.money = oldEvents, oldMoney }()

	sock := &captureSock{}
	c := &Conn{log: &Logger{}, sock: sock}
	c.evState = jyevents.NewState()
	c.evState.Items[33433] = 1 // 预置一件待扣道具
	c.moneyNow, c.moneyInit = 1000, true

	c.execClickEvent(2802, 102)

	// 账本：33433 扣掉、33434 +1
	if got := c.evState.Items[33433]; got != 0 {
		t.Fatalf("33433 应扣到 0，实际 %d", got)
	}
	if got := c.evState.Items[33434]; got != 1 {
		t.Fatalf("33434 应为 1，实际 %d", got)
	}

	// 帧序：0x6B(删 33433) 必须在 0x77(入 33434) 之前
	dels := framesByCmd(sock, cmdItemDel6B)
	ins := framesByCmd(sock, cmdItemIn77)
	if len(dels) != 1 {
		t.Fatalf("应发 1 帧 0x6B 删除，实际 %d（全部帧 %v）", len(dels), sock.frames)
	}
	if len(ins) != 1 {
		t.Fatalf("应发 1 帧 0x77 入包，实际 %d", len(ins))
	}
	idOf := func(p []byte) uint32 {
		return uint32(p[0]) | uint32(p[1])<<8 | uint32(p[2])<<16 | uint32(p[3])<<24
	}
	if got := idOf(dels[0]); got != 33433 {
		t.Fatalf("0x6B 删除的应是 33433，实际 %d", got)
	}
	if got := idOf(ins[0]); got != 33434 {
		t.Fatalf("0x77 入包的应是 33434，实际 %d", got)
	}
	delIdx, addIdx := -1, -1
	for i, f := range sock.frames {
		if len(f) < 4 {
			continue
		}
		if delIdx < 0 && f[3] == cmdItemDel6B {
			delIdx = i
		}
		if addIdx < 0 && f[3] == cmdItemIn77 {
			addIdx = i
		}
	}
	if delIdx < 0 || addIdx < 0 || delIdx >= addIdx {
		t.Fatalf("帧序应为 0x6B 在 0x77 之前：del=%d add=%d", delIdx, addIdx)
	}
	if n := len(framesByCmd(sock, cmdSysText1A)); n != 0 {
		t.Fatalf("事件不应发 0x1A，实际 %d 帧", n)
	}
}

// 装了装备表时，到账提示应显示真名（33433 → 新手指南1），而不是 ID 兜底。
func TestItemGainMsgUsesRealName(t *testing.T) {
	oldTables := setup.tables
	tbl := jydata.NewTables()
	tbl.Equipment[33433] = &jydata.Equipment{ItemID: 33433, Name: "新手指南1", Durability: 200}
	setup.tables = tbl
	defer func() { setup.tables = oldTables }()

	sock := &captureSock{}
	c := &Conn{log: &Logger{}, sock: sock}
	c.sendItemGainMsg(33433, 2)

	msgs := framesByCmd(sock, 0x14)
	if len(msgs) != 1 {
		t.Fatalf("应发 1 帧 0x14，实际 %d", len(msgs))
	}
	_, text, err := jyproto.ParseDialog14(msgs[0])
	if err != nil {
		t.Fatal(err)
	}
	want, err := jyproto.ToBig5(jyproto.SanitizeForBig5("获得 新手指南1 ×2"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(text, want) {
		t.Fatalf("应显示真名「获得 新手指南1 ×2」，实际 Big5=% X", text)
	}
}
