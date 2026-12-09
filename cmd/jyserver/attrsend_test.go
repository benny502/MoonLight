package main

// S3 golden：属性/物品下发的逐字节钉死。
//
// 全部 0 抓包，依据：
//   - 0x1E end-relative 偏移（1413/1428 两样本，文档 00 §三 / chardata_patch.go）
//   - 0x7B 治疗回执（医疗抓包三轮，d0_medical_truth.md §2）
//   - 0x14 系统讯息（已实测可显示，事件反馈在用）

import (
	"encoding/binary"
	"strings"
	"testing"

	"jyserver/internal/jyproto"
)

// 覆盖 4 种属性：金钱(u32) + 名声/历练/杀气(u24)，各写各的槽，互不串位。
func TestPatchCharAttrsFourKinds(t *testing.T) {
	base := jyproto.CharTemplateNew()
	cases := []struct {
		name    string
		fromEnd int
		width   int
		signed  bool
	}{
		{"金钱", 778, 4, false},
		{"名声", 774, 3, true},
		{"历练", 709, 3, true},
		{"杀气", 791, 3, true},
	}
	// 逐一单写，钉死每个属性的绝对字节位置
	for _, tc := range cases {
		value := 12345
		out, err := patchCharAttrs(base, map[string]int{tc.name: value})
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if len(out) != len(base) {
			t.Errorf("%s: 长度被改变 %d→%d", tc.name, len(base), len(out))
		}
		off := len(out) - tc.fromEnd
		if got := readAttrLE(out[off:off+tc.width], tc.width, tc.signed); got != value {
			t.Errorf("%s: 槽位(len-%d=0x%X) 读出 %d，期望 %d",
				tc.name, tc.fromEnd, off, got, value)
		}
		// 其它字段不能被碰：比较除目标槽外的所有字节
		for i := range base {
			if i >= off && i < off+tc.width {
				continue
			}
			if base[i] != out[i] {
				t.Fatalf("%s: 越界改动 @0x%X: %02X→%02X", tc.name, i, base[i], out[i])
			}
		}
	}

	// 四种一起写，确认没有槽位重叠
	all := map[string]int{"金钱": 50000, "名声": 300, "历练": 700, "杀气": -9}
	out, err := patchCharAttrs(base, all)
	if err != nil {
		t.Fatalf("四属性同写: %v", err)
	}
	for _, tc := range cases {
		off := len(out) - tc.fromEnd
		got := readAttrLE(out[off:off+tc.width], tc.width, tc.signed)
		if got != all[tc.name] {
			t.Errorf("%s: 四属性同写读出 %d，期望 %d", tc.name, got, all[tc.name])
		}
	}
}

// 负数必须按补码写入（杀气/名声可为负）。
func TestPatchCharAttrsNegative(t *testing.T) {
	base := jyproto.CharTemplateNew()
	out, err := patchCharAttrs(base, map[string]int{"杀气": -100, "名声": -1})
	if err != nil {
		t.Fatal(err)
	}
	killOff := len(out) - 791
	if got := readAttrLE(out[killOff:killOff+3], 3, true); got != -100 {
		t.Errorf("杀气 -100 读出 %d", got)
	}
	fameOff := len(out) - 774
	if got := readAttrLE(out[fameOff:fameOff+3], 3, true); got != -1 {
		t.Errorf("名声 -1 读出 %d", got)
	}
	// -9 的三字节补码必须是 F7 FF FF（0xFFFFFFF7 的低 24 位）
	out2, _ := patchCharAttrs(base, map[string]int{"杀气": -9})
	if got := out2[killOff : killOff+3]; got[0] != 0xF7 || got[1] != 0xFF || got[2] != 0xFF {
		t.Errorf("杀气 -9 补码应 F7 FF FF，实际 % X", got)
	}
}

// 同长度不同包长（1413 / 1428 官服样本思路）：end-relative 必须仍落在正确位置。
func TestPatchCharAttrsEndRelative(t *testing.T) {
	short := jyproto.CharTemplateNew() // 1413
	longBase := append([]byte(nil), short...)
	longBase = append(longBase, make([]byte, 15)...) // 模拟 1428 官服包

	for _, base := range [][]byte{short, longBase} {
		out, err := patchCharAttrs(base, map[string]int{"金钱": 88888})
		if err != nil {
			t.Fatal(err)
		}
		off := len(out) - 778
		if got := readAttrLE(out[off:off+4], 4, false); got != 88888 {
			t.Errorf("包长 %d：金钱应写 len-778=0x%X，读出 %d", len(out), off, got)
		}
	}
}

// 0x7B 逐字节 golden：C1 战斗抓包真实四条（10:45:49.122，一次击杀结算）。
//
//	 2b 01 98 f6 5b 06 | 28 01 f4 b0 00 00 | 37 01 80 6a 01 00 | 3c 01 8f 01 00 00
//	实战 106690200      学点 45300          杀气 92800           金钱 399
func TestBuildAttrAck7B(t *testing.T) {
	p := buildAttrAck7B(
		AttrEntry{ID: AttrIDCombat, Value: 106690200},
		AttrEntry{ID: AttrIDStudy, Value: 45300},
		AttrEntry{ID: AttrIDKill, Value: 92800},
		AttrEntry{ID: AttrIDMoney, Value: 399},
	)
	want := "2B 01 98 F6 5B 06 28 01 F4 B0 00 00 37 01 80 6A 01 00 3C 01 8F 01 00 00"
	if got := jyproto.Hex(p); got != want {
		t.Errorf("0x7B 四条 golden\n got=%s\nwant=%s", got, want)
	}
	if len(p) != 24 {
		t.Errorf("四条应为 24 字节，实际 %d", len(p))
	}

	// 医疗扣款回执同格式：金钱 0x05DBAEFC，不再是「funcCode 316」。
	p2 := buildAttrAck7B(AttrEntry{ID: AttrIDMoney, Value: 0x05DBAEFC})
	if got := jyproto.Hex(p2); got != "3C 01 FC AE DB 05" {
		t.Errorf("医疗金钱回执 got=%s", got)
	}
}

// attrsTo7B：六项全部映射到已验证的 attr id，且输出顺序固定（实战/学点/杀气/金钱/气血/内力）。
func TestAttrsTo7B(t *testing.T) {
	attrs := map[string]int{
		"金钱": 1199, "杀气": 92880, attrStudyPoints: 47700,
		"实战": 106695000, "气血": 57967, "内力": 409,
	}
	entries, unknown := attrsTo7B(attrs)
	if len(unknown) != 0 {
		t.Fatalf("不应有未知属性，实际 %v", unknown)
	}
	wantIDs := []byte{AttrIDCombat, AttrIDStudy, AttrIDKill, AttrIDMoney, AttrIDHP, AttrIDNei}
	if len(entries) != len(wantIDs) {
		t.Fatalf("条目数 %d != %d", len(entries), len(wantIDs))
	}
	for i, id := range wantIDs {
		if entries[i].ID != id {
			t.Errorf("第 %d 条 id=0x%02X，期望 0x%02X", i, entries[i].ID, id)
		}
	}
	// 未知属性只报出、不构造（防止把未验证的 id 发给客户端）
	if _, unk := attrsTo7B(map[string]int{"名声": 1}); len(unk) != 1 || unk[0] != "名声" {
		t.Errorf("名声应被列为未知，实际 %v", unk)
	}
}

// 学点双账合并后，0x7B 的 0x28 只能有一个值。
// 旧键还在旧存档里时，「学习点数」必须优先，不能让 map 遍历顺序决定面板值。
func TestAttrsTo7BStudyAliasPrecedence(t *testing.T) {
	both := map[string]int{
		attrStudyPoints: 45283,
		attrStudyLegacy: 300,
	}
	for i := 0; i < 20; i++ {
		entries, unknown := attrsTo7B(both)
		if len(unknown) != 0 {
			t.Fatalf("学点别名不应算未知属性：%v", unknown)
		}
		if len(entries) != 1 || entries[0].ID != AttrIDStudy || entries[0].Value != 45283 {
			t.Fatalf("双键并存时应只发正式账本 45283，实际 %+v", entries)
		}
	}

	// 只有旧键时仍可映射，保证读旧档未迁移前不会丢字段。
	entries, unknown := attrsTo7B(map[string]int{attrStudyLegacy: 300})
	if len(unknown) != 0 || len(entries) != 1 || entries[0].Value != 300 {
		t.Fatalf("旧键单独存在应映射 0x28=300，实际 %+v / %v", entries, unknown)
	}
}

// 未知属性名必须报错，不能静默漏改（否则事件写了钱但客户端不变）。
func TestPatchCharAttrsUnknown(t *testing.T) {
	_, err := patchCharAttrs(jyproto.CharTemplateNew(), map[string]int{"不存在的属性": 1})
	if err == nil || !strings.Contains(err.Error(), "没有 0x1E 槽位") {
		t.Errorf("未知属性应报错，实际 %v", err)
	}
}

// 装备的负数减益可能把七维打到 0 以下；0x1E 里七维是 u8 无符号，
// 不夹取会写成补码让客户端显示成 247。有符号槽（杀气/名声）仍允许负数。
func TestPatchCharAttrsUnsignedByteClamp(t *testing.T) {
	base := jyproto.CharTemplateNew()
	out, err := patchCharAttrs(base, map[string]int{"悟性": -9, "臂力": 300})
	if err != nil {
		t.Fatal(err)
	}
	if got := out[len(out)-835]; got != 0 {
		t.Errorf("悟性 -9 应夹到 0，实际字节 %d", got)
	}
	if got := out[len(out)-837]; got != 255 {
		t.Errorf("臂力 300 应夹到 255，实际字节 %d", got)
	}
}

// 装备界面的功/防读 0x1E 的武器强度/防具强度两个 u16。
// 模板里都是 0，不写就一直显示 0（2026-12-09 用户实测）。
func TestPatchCharAttrsEquipStrength(t *testing.T) {
	out, err := patchCharAttrs(jyproto.CharTemplateNew(), map[string]int{
		"武器强度": 110,
		"防具强度": 85,
	})
	if err != nil {
		t.Fatal(err)
	}
	if w := int(binary.LittleEndian.Uint16(out[len(out)-803:])); w != 110 {
		t.Errorf("0x1E 武器强度 = %d，期望 110", w)
	}
	if a := int(binary.LittleEndian.Uint16(out[len(out)-801:])); a != 85 {
		t.Errorf("0x1E 防具强度 = %d，期望 85", a)
	}
	// 写强度不能碰相邻的实战/杀气锚点。
	if st := binary.LittleEndian.Uint32(out[len(out)-819:]); st != 0 {
		t.Errorf("实战被强度写入污染：%d", st)
	}
	if q := binary.LittleEndian.Uint32(out[len(out)-791:]); q != 1 {
		t.Errorf("杀气被强度写入污染：%d", q)
	}
}

// 0x14 反馈文本走 Big5，再验证大5文转换不丢字（繁体化由 SanitizeForBig5 负责）。
func TestItemChangeFeedbackBig5(t *testing.T) {
	p, err := jyproto.BuildDialog14(jyproto.DialogSubSystem, jyproto.SanitizeForBig5("获得 金創藥 ×3"))
	if err != nil {
		t.Fatal(err)
	}
	if len(p) < 2 || p[0] != jyproto.DialogSubSystem {
		t.Fatalf("0x14 载荷应为 sub + Big5 文本，实际 % X", p)
	}
	sub, text, err := jyproto.ParseDialog14(p)
	if err != nil {
		t.Fatal(err)
	}
	if sub != jyproto.DialogSubSystem || len(text) == 0 {
		t.Errorf("解析 0x14 失败: sub=%02X text=%d", sub, len(text))
	}
}
