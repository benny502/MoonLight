package jyproto

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
)

// TestMoneyLandsAt0x27B 钉住金钱的落点：1413 模板 → 0x27B。
func TestMoneyLandsAt0x27B(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("testdata", "char_1e_1413.bin"))
	if err != nil {
		t.Skipf("模板读不到: %v", err)
	}
	v := uint32(123456)
	out, err := PatchCharData(raw, CharPatch{Money: &v})
	if err != nil {
		t.Fatalf("打补丁失败: %v", err)
	}
	if len(out) != len(raw) {
		t.Fatalf("长度变了: %d → %d", len(raw), len(out))
	}
	got := binary.LittleEndian.Uint32(out[0x27B:])
	if got != 123456 {
		t.Fatalf("0x27B 处应为 123456，实际 %d", got)
	}
	// 模板原本 0x27B 是 0（面板显示 0 两）
	if binary.LittleEndian.Uint32(raw[0x27B:]) != 0 {
		t.Errorf("模板 0x27B 原本应为 0")
	}
	// 1428 长度也要落在 0x28A
	big := make([]byte, 1428)
	copy(big[15:], raw)
	out2, err := PatchCharData(big, CharPatch{Money: &v})
	if err == nil {
		if binary.LittleEndian.Uint32(out2[0x28A:]) != 123456 {
			t.Errorf("1428 长度下 0x28A 处应为 123456")
		}
	}
}
