package main

import (
	"encoding/hex"
	"testing"
)

// 官服 learn6.pcapng 63.06s 那一帧 C→S 0x5E 的 11 字节载荷。
// 解出来的三元组必须与 师傅.csv 对得上：23002=马钰、8006=基本内功（马钰确实教它）。
const learn5eFrame = "da59461f01005101000000"

// 官服 63.16s 回的 0x68（12 字节）：武功 8006、等级 2、熟练度 9、剩余点数 98、未定 253。
const learn68Frame = "461f0200090000006200fd00"

func TestLearn5EParseMatchesMasterCSV(t *testing.T) {
	b, err := hex.DecodeString(learn5eFrame)
	if err != nil {
		t.Fatal(err)
	}
	master := uint32(b[0]) | uint32(b[1])<<8
	skill := uint32(b[2]) | uint32(b[3])<<8
	pts := int(uint16(b[4]) | uint16(b[5])<<8)

	if master != 23002 {
		t.Fatalf("师傅 = %d，应为 23002（马钰）", master)
	}
	if skill != 8006 {
		t.Fatalf("武功 = %d，应为 8006（基本内功）", skill)
	}
	if pts != 1 {
		t.Fatalf("投入点数 = %d，应为 1", pts)
	}
	// 私服 FUN_006ef0f0 用 0x1F41~0x1F51 判定「基本武学」，8006 必须落在区间内。
	if skill < 0x1F41 || skill > 0x1F51 {
		t.Fatalf("武功 %d 不在私服判定的基本武学区间 0x1F41~0x1F51", skill)
	}
}

func TestBuildSkill68MatchesOfficialCapture(t *testing.T) {
	want, _ := hex.DecodeString(learn68Frame)
	got := buildSkill68(8006, 2, 9, 98, 253)
	if hex.EncodeToString(got) != hex.EncodeToString(want) {
		t.Fatalf("0x68 = % x，应为 % x", got, want)
	}
}

// === D0 私服实测真值（2026-11-26，账号 332211，少林点慧真 10029）===
// 这组比官服样本更可信：同一私服客户端、两次不同武功、跨会话密钥，
// 且推翻了官服样本带出的 learnX88=253 猜测（私服实测恒为 0xDB92）。

// 第一组：少林身法 1003 消 1 点。
const d0Learn5EFrame1 = "2d27eb0301002c0000006e"
const d0Learn68Frame1 = "eb0327001c860000c7af92db"

// 第二组：少林长拳 1006 消 1 点。
const d0Learn5EFrame2 = "2d27ee0301003100000020"
const d0Learn68Frame2 = "ee03030034000000c6af92db"

// TestD0Learn5EParse 验证私服 0x5E 的师傅/武功/投点三元组与 D0 抓包一致。
func TestD0Learn5EParse(t *testing.T) {
	cases := []struct {
		name          string
		frame         string
		master, skill uint32
		pts           int
	}{
		{"少林身法", d0Learn5EFrame1, 10029, 1003, 1},
		{"少林长拳", d0Learn5EFrame2, 10029, 1006, 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			b, err := hex.DecodeString(tc.frame)
			if err != nil {
				t.Fatal(err)
			}
			master := uint32(b[0]) | uint32(b[1])<<8
			skill := uint32(b[2]) | uint32(b[3])<<8
			pts := int(uint16(b[4]) | uint16(b[5])<<8)
			if master != tc.master || skill != tc.skill || pts != tc.pts {
				t.Fatalf("解析 = 师傅%d/武功%d/投点%d，应为 %d/%d/%d",
					master, skill, pts, tc.master, tc.skill, tc.pts)
			}
		})
	}
}

// TestResolveLearnTargetNotTaught 钉死「师傅没列这门课也能投点」。
//
// 2026-11-28 真机：地图 2824 的蒋从良（39023）在 师傅.csv 里只教
// 8004/8006/8008/8015，玩家却拿 8014 基本暗器来消点，旧代码判「无此组合」直接拒绝。
// 消点是对**已学武学**投学点，组合校验本来就不该存在；师傅没列的课按
// 武学系数.csv 的 MaxLevel 封顶。
func TestResolveLearnTargetNotTaught(t *testing.T) {
	masters := []masterSkill{
		{MasterID: 39023, MasterName: "蒋从良", SkillCode: 8004, SkillName: "基本鞭法", Level: 100, Map: 2824},
		{MasterID: 39023, MasterName: "蒋从良", SkillCode: 8006, SkillName: "基本内功", Level: 100, Map: 2824},
	}

	// ① 师傅不教的基本武功：允许，上限取 武学系数.MaxLevel。
	got, err := resolveLearnTarget(masters, 2824, 8014, "基本暗器", 150)
	if err != nil {
		t.Fatalf("8014 被拒：%v（应允许投点）", err)
	}
	if got.Taught {
		t.Fatalf("8014 被判成蒋从良的课，实际 师傅.csv 没有这一行")
	}
	if got.Limit != 150 {
		t.Fatalf("8014 上限 = %d，应取 武学系数.MaxLevel 150", got.Limit)
	}
	if got.SkillName != "基本暗器" || got.MasterName != "蒋从良" {
		t.Fatalf("名称解析错：师傅 %q 武功 %q", got.MasterName, got.SkillName)
	}

	// ② 师傅列了这门课：仍按 师傅.csv 的级数封顶（100），并标记 Taught。
	got2, err := resolveLearnTarget(masters, 2824, 8006, "基本内功", 150)
	if err != nil || !got2.Taught || got2.Limit != 100 {
		t.Fatalf("8006 = %+v / %v，应为 Taught 且上限 100", got2, err)
	}

	// ③ 换到别的地图：消点地图不对。
	if _, err := resolveLearnTarget(masters, 2501, 8014, "基本暗器", 150); err != errLearnWrongMap {
		t.Fatalf("跨地图消点返回 %v，应为 errLearnWrongMap", err)
	}

	// ④ 师傅代码不存在：无此师傅代码。
	if _, err := resolveLearnTarget(nil, 2824, 8014, "基本暗器", 150); err != errNoSuchMaster {
		t.Fatalf("未知师傅返回 %v，应为 errNoSuchMaster", err)
	}

	// ⑤ 连上限都查不到：拒绝，避免无上限刷级。
	if _, err := resolveLearnTarget(masters, 2824, 9999, "武功9999", 0); err != errUnknownSkill {
		t.Fatalf("未知武功返回 %v，应为 errUnknownSkill", err)
	}
}

// TestLearn5E39023With8014RealData 用真实数据表复现 2026-11-28 那次报错：
// 地图 2824 的蒋从良（39023）+ 8014 基本暗器 必须放行，上限取 武学系数.MaxLevel。
func TestLearn5E39023With8014RealData(t *testing.T) {
	byMaster, _, err := loadMasterSkills("data/师傅.csv")
	if err != nil {
		t.Fatalf("读 师傅.csv 失败: %v", err)
	}
	tbl, err := loadTables("data")
	if err != nil {
		t.Fatalf("读静态表失败: %v", err)
	}
	sc, ok := tbl.Skill(8014)
	if !ok || sc == nil {
		t.Fatal("武学系数.csv 里没有 8014 基本暗器")
	}
	got, err := resolveLearnTarget(byMaster[39023], 2824, 8014, sc.Name, int(sc.MaxLevel))
	if err != nil {
		t.Fatalf("39023+8014 仍被拒：%v", err)
	}
	if got.Taught {
		t.Fatalf("39023 的课表里不该有 8014（师傅.csv 只有 8004/8006/8008/8015）")
	}
	if got.Limit != int(sc.MaxLevel) || got.Limit <= 0 {
		t.Fatalf("上限 = %d，应取 武学系数.MaxLevel %d", got.Limit, sc.MaxLevel)
	}
}

// TestLearn5E39032MultiplePrivateSchools 四城私塾的落第书生共用师傅 39032：
// 在京城 2802（以及西夏 1302 / 大理 3302 / 扬州 8106）都应放行，无关地图仍拒绝。
func TestLearn5E39032MultiplePrivateSchools(t *testing.T) {
	byMaster, _, err := loadMasterSkills("data/师傅.csv")
	if err != nil {
		t.Fatalf("读 师傅.csv 失败: %v", err)
	}
	masters := byMaster[39032]
	if len(masters) == 0 {
		t.Fatal("师傅.csv 里找不到 39032 落第书生")
	}
	for _, mp := range []uint16{2802, 1302, 3302, 8106} {
		got, err := resolveLearnTarget(masters, mp, 8017, "读书识字", 100)
		if err != nil {
			t.Fatalf("地图 %d 的 39032 被拒：%v", mp, err)
		}
		if !got.Taught || got.Limit != 100 {
			t.Fatalf("地图 %d：Taught=%v Limit=%d，应为 true/100", mp, got.Taught, got.Limit)
		}
	}
	if _, err := resolveLearnTarget(masters, 2501, 8017, "读书识字", 100); err != errLearnWrongMap {
		t.Fatalf("无关地图 2501 应返回 errLearnWrongMap，实际 %v", err)
	}
}

// TestNormalizeLearnSkillReadLegacyCode 客户端点读书识字上报 0xD903（55555），
// 必须归一成 8017（0x1F51）；真机帧 78 98 03 D9 E8 03 2A 00 00 00 1A。
func TestNormalizeLearnSkillReadLegacyCode(t *testing.T) {
	if got := normalizeLearnSkillID(0xD903); got != 8017 {
		t.Fatalf("0xD903 应归一成 8017，实际 %d", got)
	}
	if got := normalizeLearnSkillID(8008); got != 8008 {
		t.Fatalf("普通技能不应被改写，实际 %d", got)
	}
	// 回执必须换回客户端专属代码 0xD903：客户端 0x68 处理器只对 0xD903 写
	// 角色 +0x5E/+0x160（属性栏/消点列表的读书识字固定行读这两个字段）。
	if got := clientLearnSkillID(8017); got != 0xD903 {
		t.Fatalf("8017 回执应换成 0xD903，实际 %d", got)
	}
	if got := clientLearnSkillID(8008); got != 8008 {
		t.Fatalf("普通技能回执不应被改写，实际 %d", got)
	}
}

func TestD0BuildSkill68(t *testing.T) {
	// 0x68 末 2 字节 = 当前精：D0 那两次消点时角色精是 56210 = 0xDB92，
	// 官服样本是 253 = 0xFD —— 都是「当时的精」，不是协议常量。
	cases := []struct {
		name                    string
		frame                   string
		skill, level, exp, left uint32
		jing                    uint16
	}{
		{"少林身法", d0Learn68Frame1, 1003, 39, 34332, 44999, 56210}, // 0xAFC7
		{"少林长拳", d0Learn68Frame2, 1006, 3, 52, 44998, 56210},     // 0xAFC6
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			want, _ := hex.DecodeString(tc.frame)
			got := buildSkill68(uint16(tc.skill), uint16(tc.level), tc.exp, uint16(tc.left), tc.jing)
			if hex.EncodeToString(got) != hex.EncodeToString(want) {
				t.Fatalf("0x68 = % x，应为 % x", got, want)
			}
			// D0 样本的尾字段 0xDB92 就是 56210，换成别的精值尾字段必须跟着变。
			other := buildSkill68(uint16(tc.skill), uint16(tc.level), tc.exp, uint16(tc.left), 260)
			if tail := uint16(other[10]) | uint16(other[11])<<8; tail != 260 {
				t.Fatalf("尾字段没跟随当前精：%d", tail)
			}
		})
	}
}
