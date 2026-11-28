package main

import (
	"encoding/binary"
	"testing"

	"jyserver/internal/jyproto"
)

// TestBuildCharPayloadNewLayout 钉住登录 0x1E 的下发格式：
// 必须是 1413 字节新布局，金钱落在 len-778（0x27B）。
// 历史上 sendCharData 退回到旧 1199 模板，导致面板显示「金錢 0」。
func TestBuildCharPayloadNewLayout(t *testing.T) {
	name := []byte{0xA2, 0xB3, 0xB8, 0xCE, 0xBC, 0x45} // "測試者" Big5
	title := []byte{0xA4, 0xB4, 0xBF, 0xC0}            // "大俠" Big5
	payload, err := buildCharPayload(name, title, 2824, 370, 310, 100000)
	if err != nil {
		t.Fatalf("构造失败: %v", err)
	}
	if len(payload) != 1413 {
		t.Fatalf("载荷应为 1413 字节，实际 %d", len(payload))
	}
	if got := binary.LittleEndian.Uint32(payload[len(payload)-778:]); got != 100000 {
		t.Errorf("金钱应写在 0x27B=100000，实际 %d", got)
	}
	gotName, gotTitle, mp, x, y, err := jyproto.ReadCharSlots(payload)
	if err != nil {
		t.Fatalf("读槽失败: %v", err)
	}
	if gotName != string(name) || gotTitle != string(title) {
		t.Errorf("名字/称号错位: name=%x title=%x", gotName, gotTitle)
	}
	if mp != 2824 || x != 370 || y != 310 {
		t.Errorf("坐标错位: map=%d (%d,%d)", mp, x, y)
	}

	// 连续构造不能互相污染（模板必须每次复制）
	other := []byte{0xA4, 0x40, 0xC2, 0xCE} // "甲乙" Big5
	second, err := buildCharPayload(other, nil, 0, 0, 0, 100000)
	if err != nil {
		t.Fatalf("第二次构造失败: %v", err)
	}
	n2, _, _, _, _, _ := jyproto.ReadCharSlots(second)
	if n2 != string(other) {
		t.Errorf("模板被上一次调用污染，名字=%x（应 %x）", n2, other)
	}
	if got := binary.LittleEndian.Uint32(second[len(second)-778:]); got != 100000 {
		t.Errorf("第二次构造金钱错位: %d", got)
	}
}
