package jyproto

import (
	"os"
	"path/filepath"
	"testing"
)

func loadTemplate(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatalf("读模板 %s 失败: %v", name, err)
	}
	return b
}

// 官服真包里的既有值，先确认我们定位的槽是对的。
func TestReadCharSlotsOfficial(t *testing.T) {
	raw := loadTemplate(t, "char_1e_1413.bin")
	name, title, mp, x, y, err := ReadCharSlots(raw)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("原包：名字=%q 外号=%q 地图=%d 坐标=(%d,%d)", name, title, mp, x, y)
	if mp != 2801 || x != 3306 || y != 976 {
		t.Fatalf("地图/坐标应为 (2801,3306,976)，实际 (%d,%d,%d)", mp, x, y)
	}
	if name == "" || title == "" {
		t.Fatal("名字/外号不应为空")
	}
}

// 打补丁：名字/外号/坐标都要变，且**总长度不变**、空余字节是 0。
func TestPatchCharData(t *testing.T) {
	raw := loadTemplate(t, "char_1e_1413.bin")
	name := []byte{0xB4, 0xFA, 0xB8, 0xD5, 0xAA, 0xCC} // 「測試者」之类的 Big5
	title := []byte{0xA4, 0x6A, 0xAB, 0x4C}            // 「大俠」
	mp, x, y := uint32(4000), uint32(1234), uint32(5678)

	out, err := PatchCharData(raw, CharPatch{Name: name, Title: title, Map: &mp, X: &x, Y: &y})
	if err != nil {
		t.Fatalf("打补丁失败: %v", err)
	}
	if len(out) != len(raw) {
		t.Fatalf("总长度必须不变：%d → %d", len(raw), len(out))
	}
	gotName, gotTitle, gotMap, gotX, gotY, err := ReadCharSlots(out)
	if err != nil {
		t.Fatal(err)
	}
	if []byte(gotName) == nil || len(gotName) != len(name) {
		t.Fatalf("名字长度不对: %q", gotName)
	}
	for i := range name {
		if gotName[i] != name[i] {
			t.Fatalf("名字字节不符: %x vs %x", gotName, name)
		}
	}
	if len(gotTitle) != len(title) {
		t.Fatalf("外号长度不对: %q", gotTitle)
	}
	if gotMap != 4000 || gotX != 1234 || gotY != 5678 {
		t.Fatalf("坐标未改: (%d,%d,%d)", gotMap, gotX, gotY)
	}

	// 约束 2：槽内空余必须补 0
	slotEnd := CharNameSlotOff + 1 + CharNameDataLen
	used := CharNameSlotOff + 1 + len(name)
	for i := used; i < slotEnd; i++ {
		if out[i] != 0x00 {
			t.Fatalf("名称槽空余字节应是 0，偏移 0x%X 实际 0x%02X", i, out[i])
		}
	}

	// 原模板不能被改
	if raw[CharNameSlotOff] == byte(len(name)) {
		t.Fatal("不应修改传入的模板")
	}
}

// 太长必须报错（不能悄悄截断，否则客户端卡死）。
func TestPatchCharDataTooLong(t *testing.T) {
	raw := loadTemplate(t, "char_1e_1413.bin")
	if _, err := PatchCharData(raw, CharPatch{Name: make([]byte, CharNameDataLen+1)}); err == nil {
		t.Fatal("名字超长应报错")
	}
	if _, err := PatchCharData(raw, CharPatch{Title: make([]byte, CharTitleDataLen+1)}); err == nil {
		t.Fatal("外号超长应报错")
	}
	// 旧布局（1199 字节）走补丁要明确拒绝
	old := loadTemplate(t, "char_1e.bin")
	if _, err := PatchCharData(old, CharPatch{Name: []byte{0xA4, 0x6A}}); err == nil {
		t.Fatal("旧布局应拒绝打补丁")
	}
}
