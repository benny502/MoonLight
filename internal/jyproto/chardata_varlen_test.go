package jyproto

import (
	"os"
	"path/filepath"
	"testing"
)

// 长度可变的 0x1E：1413 与 1428 两种包，坐标都应落在「距末尾 873」处
func TestPatchCharDataVariableLength(t *testing.T) {
	cases := []struct {
		file         string
		wantMap      uint32
		wantX, wantY uint32
	}{
		{"char_1e_1413.bin", 2801, 3306, 976},
		{"char_1e_official_1428.bin", 4803, 434, 590},
	}
	for _, c := range cases {
		raw, err := os.ReadFile(filepath.Join("testdata", c.file))
		if err != nil {
			t.Skipf("缺样本 %s: %v", c.file, err)
		}
		_, _, m, x, y, err := ReadCharSlots(raw)
		if err != nil {
			t.Fatalf("%s 读坐标失败: %v", c.file, err)
		}
		if m != c.wantMap || x != c.wantX || y != c.wantY {
			t.Errorf("%s 坐标应为 (%d,%d,%d)，实际 (%d,%d,%d)", c.file, c.wantMap, c.wantX, c.wantY, m, x, y)
		}
		nm, nx, ny := uint32(2824), uint32(510), uint32(350)
		out, err := PatchCharData(raw, CharPatch{Map: &nm, X: &nx, Y: &ny})
		if err != nil {
			t.Fatalf("%s 打补丁失败: %v", c.file, err)
		}
		if len(out) != len(raw) {
			t.Fatalf("%s 长度变了: %d → %d", c.file, len(raw), len(out))
		}
		_, _, m2, x2, y2, err := ReadCharSlots(out)
		if err != nil || m2 != nm || x2 != nx || y2 != ny {
			t.Errorf("%s 补丁回读不符: (%d,%d,%d) err=%v", c.file, m2, x2, y2, err)
		}
	}
}
