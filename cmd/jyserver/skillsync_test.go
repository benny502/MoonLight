package main

import (
	"bytes"
	"encoding/binary"
	"testing"

	"jyserver/internal/jyevents"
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
		8017:  22, // 读书识字：走 0x1E 专属组，不进 0xAA
		40071: 1,  // 师傅 ItemID 被误当武学写进来
		1009:  0,  // 只登记没修炼 → 也要下发（0 级）
	}
	exp := map[int]int{8006: 13, 8007: 35, 1006: 52, 1001: 22, 1003: 34227, 8017: 2521, 40071: 0, 1009: 0}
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
	for _, r := range advanced {
		if r.ID == 8017 {
			t.Fatalf("读书识字 8017 不应进入 0xAA 进阶表：%+v", advanced)
		}
	}
}

// TestSplitSkillRowsNilState 空状态不能 panic，且什么都不发。
func TestSplitSkillRowsNilState(t *testing.T) {
	basics, advanced, skipped := splitSkillRows(nil, nil, nil)
	if len(basics) != 0 || len(advanced) != 0 || len(skipped) != 0 {
		t.Fatalf("空状态应全空，实际 %v / %v / %v", basics, advanced, skipped)
	}
}

// TestSendSkillList70CarriesStudyAndJing 登录/学武整表里的 0x70 必须把 @0 填当前学点、
// @2 填当前精：客户端 FUN_0067a600 会覆盖写入 +0x52（学点）与 +0x4a（当前精），
// 以前填技能 id 和 0，会把客户端学点改成技能号、把精清零。
func TestSendSkillList70CarriesStudyAndJing(t *testing.T) {
	oldCfg, oldTables := cfg, setup.tables
	cfg = defaultServerConfig()
	setup.tables = nil // 不查表即所有键都视为有效武学
	defer func() { cfg, setup.tables = oldCfg, oldTables }()

	sock := &captureSock{}
	c := &Conn{log: &Logger{}, sock: sock, evState: jyevents.NewState()}
	c.evState.Skills[8006] = 3
	c.evState.Attrs[skillExpKey(8006)] = 12
	c.evState.Attrs[attrStudyPoints] = 45678
	c.evState.Attrs[kVitJingMax] = 500
	c.evState.Attrs[kVitJing] = 234

	c.sendSkillList()

	frames := framesByCmd(sock, 0x70)
	if len(frames) != 1 {
		t.Fatalf("应发 1 帧 0x70，实际 %d", len(frames))
	}
	f := frames[0]
	want := buildSkill70(8006, 45678, 234, 3, 12)
	if string(f) != string(want) {
		t.Fatalf("0x70 载荷应为 % X，实际 % X", want, f)
	}
	if got := int(binary.LittleEndian.Uint16(f[0:2])); got != 45678 {
		t.Fatalf("0x70 @0 应为当前学点 45678，实际 %d", got)
	}
	if got := int(binary.LittleEndian.Uint16(f[2:4])); got != 234 {
		t.Fatalf("0x70 @2 应为当前精 234，实际 %d", got)
	}
}
