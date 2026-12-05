package main

import (
	"bytes"
	"testing"

	"jyserver/internal/jyevents"
	"jyserver/internal/jyproto"
)

// 收费事件的结果列同时写了 属:金钱:-N 和 标记:xxxx:1，
// paidMarkOf 要把这个「已付费标记」认出来，否则每次点末级都会重复扣钱。
func TestPaidMarkOfFromRealTable(t *testing.T) {
	sc, err := jyevents.LoadFile("data/事件.csv")
	if err != nil {
		t.Fatalf("载入事件表失败: %v", err)
	}
	for _, tc := range []struct {
		mapID, eventID int
		wantMark       uint32
	}{
		{2824, 3, 50505}, // 用户 21:35 实测反复扣 300 的那条
		{1311, 6, 50058}, // 西夏武馆拜师，同类结构
	} {
		e, ok := sc.Get(tc.mapID, tc.eventID)
		if !ok {
			t.Fatalf("事件表缺 (%d,%d)", tc.mapID, tc.eventID)
		}
		got, ok := paidMarkOf(e)
		if !ok || got != tc.wantMark {
			t.Fatalf("(%d,%d) 已付费标记应=%d，实际=%d（识别=%v，结果=%s）",
				tc.mapID, tc.eventID, tc.wantMark, got, ok, e.RawResult)
		}
	}
}

// 回归：2824/3 连点两次，300 两只能扣一次。
func TestPaidEventDoesNotChargeTwice(t *testing.T) {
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

	c.execClickEvent(2824, 3)
	if c.moneyNow != 700 {
		t.Fatalf("第一次点击应扣 300 → 700，实际 %d", c.moneyNow)
	}
	if c.evState.Marks[50505] != 1 {
		t.Fatalf("第一次点击应写标记 50505=1，实际 %d", c.evState.Marks[50505])
	}

	// 真实流程里客户端有标记后走另一棵对话树，不会重发付款页；
	// 这里模拟"状态没同步"的异常重发，账本必须挡住，且不能自造 0x1A 提示。
	before := len(framesByCmd(sock, cmdSysText1A))
	c.execClickEvent(2824, 3)
	if c.moneyNow != 700 {
		t.Fatalf("第二次点击不应再扣钱，期望 700，实际 %d（又扣了 %d）",
			c.moneyNow, 700-c.moneyNow)
	}
	if after := len(framesByCmd(sock, cmdSysText1A)); after != before {
		t.Fatalf("重复缴费分支不应发 0x1A 提示，提示帧 %d → %d", before, after)
	}
}

// 事件反馈文本来自简体数据表，0x1A 发出前必须简→繁，否则整条提示被丢掉。
func TestSendSysTextSimplifiedChinese(t *testing.T) {
	sock := &captureSock{}
	c := &Conn{log: &Logger{}, sock: sock}
	c.sendSysText("【事件3】金钱 -300")

	frames := framesByCmd(sock, cmdSysText1A)
	if len(frames) != 1 {
		t.Fatalf("简体提示应能发出 1 帧 0x1A，实际 %d 帧", len(frames))
	}
	want, err := jyproto.ToBig5(jyproto.SanitizeForBig5("【事件3】金钱 -300"))
	if err != nil {
		t.Fatalf("测试期望值无法编码: %v", err)
	}
	if !bytes.Contains(frames[0], want) {
		t.Fatalf("0x1A 载荷缺繁体文本：帧=% X，期望含=% X", frames[0], want)
	}
}
