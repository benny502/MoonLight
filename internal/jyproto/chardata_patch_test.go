package jyproto

import (
	"encoding/binary"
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

// 官服样本里的消点前置条件字段：门派 23（全真）、师承 23005（丘处机）、
// 学点 98、门技 1/0。这是 17 服 0x46 排查时定下来的距包尾偏移。
func TestReadCharStatusOfficial(t *testing.T) {
	raw := loadTemplate(t, "char_1e_official_1428.bin")
	st, err := ReadCharStatus(raw)
	if err != nil {
		t.Fatal(err)
	}
	if st.Sect != 23 || st.Master != 23005 || st.StudyPts != 98 || st.DoorSkill != 1 {
		t.Fatalf("解析 = 门派 %d 师承 %d 学点 %d 门技 %d/%d，应为 23/23005/98/1/0",
			st.Sect, st.Master, st.StudyPts, st.DoorSkill, st.DoorExp)
	}
}

// 无门派/无师承/零学点的官服样本：三个字段都应是 0，能复现 17 服被拒的状态。
func TestReadCharStatusEmptySect(t *testing.T) {
	raw := loadTemplate(t, "char_1e_1413.bin")
	st, err := ReadCharStatus(raw)
	if err != nil {
		t.Fatal(err)
	}
	if st.Sect != 0 || st.Master != 0 || st.StudyPts != 100 {
		t.Fatalf("解析 = 门派 %d 师承 %d 学点 %d，应为 0/0/100", st.Sect, st.Master, st.StudyPts)
	}
}

// 旧布局不能被误当成新布局读，否则会拿到无意义的「门派 0」。
func TestReadCharStatusRejectsOldLayout(t *testing.T) {
	if _, err := ReadCharStatus(loadTemplate(t, "char_1e.bin")); err == nil {
		t.Fatal("1199 字节旧布局应报错")
	}
}

// 中段变长列表插入 75 字节后，距包尾字段不应变化。
func TestReadCharStatusVarLen(t *testing.T) {
	raw := loadTemplate(t, "char_1e_official_1428.bin")
	want, err := ReadCharStatus(raw)
	if err != nil {
		t.Fatal(err)
	}
	out := make([]byte, 0, len(raw)+75)
	out = append(out, raw[:0x100]...)
	out = append(out, make([]byte, 75)...)
	out = append(out, raw[0x100:]...)
	got, err := ReadCharStatus(out)
	if err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Fatalf("插入 75 字节后 = %+v，应为 %+v", got, want)
	}
}

// 1488 字节官服 0x1E（2026-12-18 实测长度）：中段变长列表多出 75 字节，
// 名称/外号/坐标的绝对偏移随之后移，但距包尾仍恒为 907/890/873。
func TestReadCharSlots1488(t *testing.T) {
	raw := loadTemplate(t, "char_1e_1413.bin")
	pad := make([]byte, 1488-len(raw))
	// 插在名称槽之前（变长列表区），模拟官服角色数据多出的 75 字节。
	out := make([]byte, 0, 1488)
	out = append(out, raw[:0x100]...)
	out = append(out, pad...)
	out = append(out, raw[0x100:]...)
	if len(out) != 1488 {
		t.Fatalf("构造长度 = %d", len(out))
	}
	name, title, mp, x, y, err := ReadCharSlots(out)
	if err != nil {
		t.Fatal(err)
	}
	wantName, wantTitle, wantMap, wantX, wantY, err := ReadCharSlots(raw)
	if err != nil {
		t.Fatal(err)
	}
	if name != wantName || title != wantTitle || mp != wantMap || x != wantX || y != wantY {
		t.Fatalf("1488 解析 = %q/%q %d(%d,%d)，应为 %q/%q %d(%d,%d)",
			name, title, mp, x, y, wantName, wantTitle, wantMap, wantX, wantY)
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

// 游戏时间计数器钉在载荷偏移 1 的 u32 LE。客户端 handler FUN_00661734
// 从此处读 4 字节设置全局时钟；真模板值 3403575 = 6月24日 戌时7刻。
func TestPatchCharDataGameTime(t *testing.T) {
	raw := loadTemplate(t, "char_1e_1413.bin")
	const wantBase uint32 = 3403575
	if got := binary.LittleEndian.Uint32(raw[CharGameTimeOff:]); got != wantBase {
		t.Fatalf("模板游戏时间应为 %d，实际 %d", wantBase, got)
	}

	ct := uint32(0x01020304)
	out, err := PatchCharData(raw, CharPatch{GameTime: &ct})
	if err != nil {
		t.Fatal(err)
	}
	if len(out) != len(raw) {
		t.Fatalf("总长度必须不变：%d → %d", len(raw), len(out))
	}
	if got := binary.LittleEndian.Uint32(out[CharGameTimeOff:]); got != ct {
		t.Fatalf("游戏时间未写入：读到 %d，期望 %d", got, ct)
	}
	// 逐字节核对小端序：04 03 02 01
	for i, want := range []byte{0x04, 0x03, 0x02, 0x01} {
		if got := out[CharGameTimeOff+i]; got != want {
			t.Fatalf("偏移 %d 应为 0x%02X，实际 0x%02X", CharGameTimeOff+i, want, got)
		}
	}
	// 只允许这 4 字节变化，其余必须与模板逐字节一致。
	for i := range raw {
		if i >= CharGameTimeOff && i < CharGameTimeOff+4 {
			continue
		}
		if raw[i] != out[i] {
			t.Fatalf("偏移 0x%X 被意外改动：0x%02X → 0x%02X", i, raw[i], out[i])
		}
	}
	// nil = 不改；只设 GameTime 的补丁不能被 Empty 吞掉。
	untouched, err := PatchCharData(raw, CharPatch{Name: []byte{0xA4, 0x40}})
	if err != nil {
		t.Fatal(err)
	}
	if got := binary.LittleEndian.Uint32(untouched[CharGameTimeOff:]); got != wantBase {
		t.Fatalf("未指定 GameTime 时应保留模板值，实际 %d", got)
	}
	if (CharPatch{GameTime: &ct}).Empty() {
		t.Fatal("只设置 GameTime 的补丁不应报告为空")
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
