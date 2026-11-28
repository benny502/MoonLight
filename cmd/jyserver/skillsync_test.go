package main

import (
	"bytes"
	"testing"
)

// TestBuildSkillListAA 对齐客户端 FUN_0066226c 的读法：
// 每条 8 字节 = u16 id / u16 等级 / u32 熟练度，小端。
func TestBuildSkillListAA(t *testing.T) {
	rows := []skillRow{
		{ID: 1000, Level: 63, Exp: 49195},
		{ID: 1305, Level: 147, Exp: 9028656},
	}
	got := buildSkillListAA(rows)
	want := testHex(t, "e8 03 3f 00 2b c0 00 00"+" 19 05 93 00 30 c4 89 00")
	if !bytes.Equal(got, want) {
		t.Fatalf("0xAA 载荷\n got=% x\nwant=% x", got, want)
	}
	if len(got)%8 != 0 {
		t.Fatalf("载荷长度 %d 不是 8 的整数倍，客户端条数会算错", len(got))
	}
}

// TestBuildSkillListAAEmpty 空表要返回 0 字节（客户端会清空整张进阶表）。
func TestBuildSkillListAAEmpty(t *testing.T) {
	if got := buildSkillListAA(nil); len(got) != 0 {
		t.Fatalf("空表应返回 0 字节，实际 %d", len(got))
	}
}

// TestIsBasicSkill 边界必须与客户端 0x70 的 `>0x1F40 && <0x1F50` 一致。
func TestIsBasicSkill(t *testing.T) {
	cases := []struct {
		id   uint16
		want bool
	}{
		{8000, false}, {8001, true}, {8006, true}, {8015, true}, {8016, false}, {1006, false},
	}
	for _, c := range cases {
		if got := isBasicSkill(c.id); got != c.want {
			t.Fatalf("isBasicSkill(%d) = %v，应为 %v", c.id, got, c.want)
		}
	}
}

// TestSplitSkillRows 覆盖：基本/进阶分表、按等级降序同级按 id 升序、
// 0 级未投点也要下发（否则下线再上线就消失）、非武学键被跳过。
func TestSplitSkillRows(t *testing.T) {
	skills := map[int]int{
		8006:  5, // 基本内功
		8007:  3, // 基本身法
		1006:  3, // 少林长拳
		1001:  3, // 蒋家心法
		1003:  39,
		40071: 1, // 师傅 ItemID 被误当武学写进来
		1009:  0, // 只登记没修炼 → 也要下发（0 级）
	}
	exp := map[int]int{8006: 13, 8007: 35, 1006: 52, 1001: 22, 1003: 34227, 40071: 0, 1009: 0}
	expOf := func(id int) int { return exp[id] }
	valid := func(id int) bool { return id < 10000 }

	basics, advanced, skipped := splitSkillRows(skills, expOf, valid)

	if len(basics) != 2 || basics[0].ID != 8006 || basics[1].ID != 8007 {
		t.Fatalf("基本槽 = %+v，应为 [8006, 8007]", basics)
	}
	if basics[0].Exp != 13 || basics[1].Exp != 35 {
		t.Fatalf("基本槽熟练度 = %d/%d，应为 13/35", basics[0].Exp, basics[1].Exp)
	}
	wantAdv := []uint16{1003, 1001, 1006, 1009}
	if len(advanced) != len(wantAdv) {
		t.Fatalf("进阶槽 = %+v，应为 %v", advanced, wantAdv)
	}
	for i, id := range wantAdv {
		if advanced[i].ID != id {
			t.Fatalf("进阶槽第 %d 条 = %d，应为 %d（等级降序、同级 id 升序、0 级排最后）", i, advanced[i].ID, id)
		}
	}
	if advanced[3].Level != 0 || advanced[3].Exp != 0 {
		t.Fatalf("0 级武功没原样下发：%+v", advanced[3])
	}
	if len(skipped) != 1 || skipped[0] != 40071 {
		t.Fatalf("跳过列表 = %v，应为 [40071]", skipped)
	}
}

// TestSplitSkillRowsNilState 空状态不能 panic，且什么都不发。
func TestSplitSkillRowsNilState(t *testing.T) {
	basics, advanced, skipped := splitSkillRows(nil, nil, nil)
	if len(basics) != 0 || len(advanced) != 0 || len(skipped) != 0 {
		t.Fatalf("空状态应全空，实际 %v / %v / %v", basics, advanced, skipped)
	}
}
