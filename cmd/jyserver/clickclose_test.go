package main

// 文档 72 §36：末级空选项点击（如「不需要」）的 0x7D 必须只有页ID，零选项。
//
// 官服 L1（officeneed_snapshot.log 18:30:26，49.234.105.15）：
//
//	C→S 0x6B len=21 args=36 01 00 00 08 0B 31 00 08 00 00 00 3E 01 00 00 00 00 00 A6 05
//	S→C 0x82 len=6 payload=76 8D 01 00 09 00       （关框）
//	S→C 0x7D len=2 payload=31 00                   （页49，零选项 → 客户端关闭对话）
//
// Go 服旧代码给空选项兜底 [1,1]，回 0x7D 31 00 01 00 01 00，
// 客户端把假选项渲染成菜单，跳回拜师页（用户 18:24 截图实测）。

import (
	"bytes"
	"testing"

	"jyserver/internal/jyevents"
)

// 官服真帧：蒋宥治疗对话点「不需要」，末级、空选项。
func TestNoNeedClickClosesDialog(t *testing.T) {
	savedSetup := setup
	defer func() { setup = savedSetup }()
	setup.events = paidBranchEvents(t) // 无关事件，确认不会误执行

	sock := &captureSock{}
	c := &Conn{log: &Logger{}, sock: sock, moneyNow: 100000, moneyInit: true}
	c.evState = jyevents.NewState()

	raw, err := parseHex("36 01 00 00 08 0B 31 00 08 00 00 00 3E 01 00 00 00 00 00 A6 05")
	if err != nil {
		t.Fatal(err)
	}
	// 确认这条真帧被解析成末级 + 空列表。
	req := parseClick6B(raw)
	if req.PageID != 49 {
		t.Fatalf("页应为 49，实际 %d", req.PageID)
	}
	if len(req.pageOptions()) != 0 {
		t.Fatalf("官服「不需要」帧应为空选项，实际 %v", req.pageOptions())
	}

	handleClick6B(c, raw)

	frames := framesByCmd(sock, 0x7D)
	if len(frames) != 1 {
		t.Fatalf("应回 1 帧 0x7D，实际 %d", len(frames))
	}
	// 官服真帧：只有页ID 31 00，len=2，零选项。
	want := []byte{0x31, 0x00}
	if !bytes.Equal(frames[0], want) {
		t.Fatalf("0x7D = % X，want 官服真帧 % X（零选项关框）", frames[0], want)
	}
	// 末级空选项不该执行任何事件（不扣钱、不发标记）。
	if c.moneyNow != 100000 {
		t.Fatalf("「不需要」不该扣钱，金钱变成 %d", c.moneyNow)
	}
	if n := len(framesByCmd(sock, 0x77)); n != 0 {
		t.Fatalf("「不需要」不该发 0x77，实际 %d 帧", n)
	}
	if n := len(framesByCmd(sock, 0x14)); n != 0 {
		t.Fatalf("「不需要」不该发 0x14 文本，实际 %d 帧", n)
	}
}

// 有选项的页必须如实回显选项——防止为修空选项而把正常页也清空。
// 官服 18:30:43 点蒋从良顶菜单 → 0x7D 04 00 06 00。
func TestNonEmptyOptionsStillEchoed(t *testing.T) {
	savedSetup := setup
	defer func() { setup = savedSetup }()
	setup.events = paidBranchEvents(t)

	sock := &captureSock{}
	c := &Conn{log: &Logger{}, sock: sock, moneyNow: 100000, moneyInit: true}
	c.evState = jyevents.NewState()

	raw, err := parseHex("11 04 00 00 08 0B 04 00 47 00 00 00 7C 00 0B 85 FD FF 01 04 00 06 00 A6 05")
	if err != nil {
		t.Fatal(err)
	}
	handleClick6B(c, raw)

	frames := framesByCmd(sock, 0x7D)
	if len(frames) != 1 {
		t.Fatalf("应回 1 帧 0x7D，实际 %d", len(frames))
	}
	want := []byte{0x04, 0x00, 0x06, 0x00}
	if !bytes.Equal(frames[0], want) {
		t.Fatalf("0x7D = % X，want（官服顶菜单）% X", frames[0], want)
	}
}
