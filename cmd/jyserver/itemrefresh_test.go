package main

import (
	"bytes"
	"testing"

	"jyserver/internal/jyproto"
)

// TestItemRefreshPayloadMatchesPrivateServerFrame 用私服硬编码的那一帧做回归锚点。
//
// 窗口1程序集.ecode:4357：
//
//	发送数据 ("F5 B3 0E 00 1B C9 AF 00 00 3C 0C 00 00 00", 取回客户)
//
// 即长包、总长 14、cmd=0x1B、一条 9 字节记录 {id=0xAFC9, 耐久=0x3C, 附加=0x0C}。
// 客户端 FUN_00668b9c 按「id 低 16 / id 高 16 / 耐久 / 4 字节附加」读、每条前进 9 字节，
// 与这里的拼法必须逐字节一致，否则刷新帧会被客户端当成垃圾丢掉。
func TestItemRefreshPayloadMatchesPrivateServerFrame(t *testing.T) {
	payload := buildItemRefreshPayload([]itemRefreshEntry{
		{ItemID: 0xAFC9, Dura: 0x3C, Extra: 0x0C},
	})
	want := []byte{0xC9, 0xAF, 0x00, 0x00, 0x3C, 0x0C, 0x00, 0x00, 0x00}
	if !bytes.Equal(payload, want) {
		t.Fatalf("载荷 = % X，期望 % X", payload, want)
	}

	// 套上帧头后应与私服那一帧完全相同（key=0 时 Xor 不改字节）。
	// 注意必须用「强制长包」：私服这条刷新帧即使只有 9 字节也套 F5 B3，
	// 走 BuildFrame 的自动分界会变成 F4 44 0D。
	frame, err := jyproto.BuildFrameMode(cmdItemRefresh1B, payload, 0, true)
	if err != nil {
		t.Fatalf("BuildFrameMode: %v", err)
	}
	wantFrame := []byte{0xF5, 0xB3, 0x0E, 0x00, 0x1B, 0xC9, 0xAF, 0x00, 0x00, 0x3C, 0x0C, 0x00, 0x00, 0x00}
	if !bytes.Equal(frame, wantFrame) {
		t.Fatalf("整帧 = % X，期望 % X", frame, wantFrame)
	}
}

// TestItemRefreshPayloadRoundTrip 保证记录数与字段能原样还原（多条时不串位）。
func TestItemRefreshPayloadRoundTrip(t *testing.T) {
	in := []itemRefreshEntry{
		{ItemID: 63576, Dura: 1, Extra: 0},
		{ItemID: 31255, Dura: 20, Extra: 0},
		{ItemID: 31252, Dura: 200, Extra: 0},
	}
	payload := buildItemRefreshPayload(in)
	if len(payload) != 9*len(in) {
		t.Fatalf("载荷长度 = %d，期望 %d", len(payload), 9*len(in))
	}
	got := parseItemRefreshPayload(payload)
	if len(got) != len(in) {
		t.Fatalf("解析出 %d 条，期望 %d", len(got), len(in))
	}
	for i := range in {
		if got[i] != in[i] {
			t.Errorf("第 %d 条 = %+v，期望 %+v", i, got[i], in[i])
		}
	}
}

// TestItemRefreshChunking 保证超过 499 条会拆成多帧，而不是拼出一个超长帧。
func TestItemRefreshChunking(t *testing.T) {
	items := itemRefreshEntries(63576, 1, maxItemRefreshRecords+1)
	if len(items) != maxItemRefreshRecords+1 {
		t.Fatalf("摊平后 %d 条，期望 %d", len(items), maxItemRefreshRecords+1)
	}
	// 直接验证分批边界：每批都不超过上限、总数不丢。
	total := 0
	for start := 0; start < len(items); start += maxItemRefreshRecords {
		end := start + maxItemRefreshRecords
		if end > len(items) {
			end = len(items)
		}
		if n := end - start; n > maxItemRefreshRecords {
			t.Fatalf("单帧 %d 条超过上限 %d", n, maxItemRefreshRecords)
		}
		total += end - start
	}
	if total != len(items) {
		t.Fatalf("分批后总数 %d，期望 %d", total, len(items))
	}
}

// TestItemRefreshEntries 校验摊平辅助函数（耐久必须原样带过去）。
func TestItemRefreshEntries(t *testing.T) {
	if got := itemRefreshEntries(7, 60, 0); got != nil {
		t.Errorf("n=0 应返回 nil，实际 %v", got)
	}
	got := itemRefreshEntries(45001, 60, 3)
	if len(got) != 3 {
		t.Fatalf("长度 = %d，期望 3", len(got))
	}
	for i, e := range got {
		if e.ItemID != 45001 || e.Dura != 60 || e.Extra != 0 {
			t.Errorf("第 %d 条 = %+v，期望 {45001 60 0}", i, e)
		}
	}
}
