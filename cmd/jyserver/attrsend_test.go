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

	"jyserver/internal/jyevents"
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

// 0x7B 的 0x28 只从权威学点账本取值，且只出现一次。
func TestAttrsTo7BUsesCanonicalStudyLedger(t *testing.T) {
	for i := 0; i < 20; i++ {
		entries, unknown := attrsTo7B(map[string]int{attrStudyPoints: 45283})
		if len(unknown) != 0 {
			t.Fatalf("权威学点键不应算未知属性：%v", unknown)
		}
		if len(entries) != 1 || entries[0].ID != AttrIDStudy || entries[0].Value != 45283 {
			t.Fatalf("0x28 应只有权威账本 45283，实际 %+v", entries)
		}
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

// 加入门派事件（灵鹫宫 5101/55）写入的 school/master 必须落进 0x1E 的门派/师承槽，
// 否则重登后角色面板门派/师承栏仍是「无」（123456 存档=36/36001 但旧 0x1E 两槽都是 0）。
//
// 偏移依据：0x1E 字段链「性别(720,1) → 门派(719,1) → 00 → 师承(717,u16) → 历练(709,u32)」，
// 性别 720 / 历练 709 是三份真模板互证锚点；门派按本客户端 u8、师承 u16。
func TestPatchCharAttrsSectAndMaster(t *testing.T) {
	out, err := patchCharAttrs(jyproto.CharTemplateNew(), map[string]int{
		"门派": 36,    // 灵鹫宫
		"师承": 36001, // 师傅编号
	})
	if err != nil {
		t.Fatal(err)
	}
	// 门派 u8 @ len-719
	if got := out[len(out)-719]; got != 36 {
		t.Errorf("0x1E 门派 = %d，期望 36（灵鹫宫）", got)
	}
	// 师承 u16 @ len-717
	if got := int(binary.LittleEndian.Uint16(out[len(out)-717:])); got != 36001 {
		t.Errorf("0x1E 师承 = %d，期望 36001", got)
	}
	// 相邻锚点不能被碰：性别 720 保持 1、门派后一字节 718 保持 0、历练 709 保持 0。
	if got := out[len(out)-720]; got != 1 {
		t.Errorf("性别被污染：%d", got)
	}
	if got := out[len(out)-718]; got != 0 {
		t.Errorf("门派/师承之间的 00 被污染：%d", got)
	}
	if got := binary.LittleEndian.Uint32(out[len(out)-709:]); got != 0 {
		t.Errorf("历练被污染：%d", got)
	}
}

// 加入门派事件必须当场发 0x7B 0x41/0x42，不能只靠重登时的 0x1E。
// 官服 FUN_007fe004 case 278/279 分别写门派 u8 / 师承 u32；
// 私服 事件程序.ecode:563/574 在写 school/master 后就是发这两条。
func TestAttrsTo7BSectAndMaster(t *testing.T) {
	entries, unknown := attrsTo7B(map[string]int{
		"门派": 36,
		"师承": 36001,
	})
	if len(unknown) != 0 {
		t.Fatalf("门派/师承不应被当成未知属性：%v", unknown)
	}
	p := buildAttrAck7B(entries...)
	want := []byte{
		0x41, 0x01, 0x24, 0x00, 0x00, 0x00, // 门派 36
		0x42, 0x01, 0xA1, 0x8C, 0x00, 0x00, // 师承 36001 = 0x8CA1
	}
	if len(p) != len(want) {
		t.Fatalf("0x7B 长度 %d，期望 %d：% X", len(p), len(want), p)
	}
	for i := range want {
		if p[i] != want[i] {
			t.Fatalf("0x7B[%d]=%02X，期望 %02X；整包 % X", i, p[i], want[i], p)
		}
	}
}

// 门技事件（属:门技:200）账本只累加经验；面板要靠 0x7B 0x49/0x4A 下发
// 私服 加门技 算出的等级/熟练度。换算规则见 attrsend.go doorSkillPanelAttrs。
func TestDoorSkillPanelRefresh(t *testing.T) {
	cases := []struct {
		exp  int
		lv   int
		prof int
	}{
		{0, 0, 0},
		{33, 4, 3},       // 33 − Σ1..4²(30) = 3
		{200, 7, 60},     // 5101/38：200 − Σ1..7²(140) = 60，不再跳 100
		{15000, 35, 90},  // 15000 − Σ1..35²(14910) = 90
		{400000, 100, 0}, // 超大经验仍封顶 100
	}
	for _, tc := range cases {
		lv, prof := doorSkillPanelAttrs(tc.exp)
		if lv != tc.lv || prof != tc.prof {
			t.Errorf("门技经验 %d → 等级%d/熟练%d，期望 %d/%d", tc.exp, lv, prof, tc.lv, tc.prof)
		}
	}

	entries, unknown := attrsTo7B(map[string]int{"门技等级": 100, "门技熟练度": 0})
	if len(unknown) != 0 {
		t.Fatalf("门技等级/熟练度不应被当成未知属性：%v", unknown)
	}
	p := buildAttrAck7B(entries...)
	want := []byte{
		0x49, 0x01, 0x64, 0x00, 0x00, 0x00, // 门技等级 100
		0x4A, 0x01, 0x00, 0x00, 0x00, 0x00, // 门技熟练度 0
	}
	if len(p) != len(want) {
		t.Fatalf("门技 0x7B 长度 %d，期望 %d：% X", len(p), len(want), p)
	}
	for i := range want {
		if p[i] != want[i] {
			t.Fatalf("门技 0x7B[%d]=%02X，期望 %02X；整包 % X", i, p[i], want[i], p)
		}
	}
}

// doorSkillPanelOf：累计经验 > 0 时按经验换算（与事件当场下发一致）；
// 否则回落到入门事件显式写入的面板字段；两者都没有则不补发。
func TestDoorSkillPanelOf(t *testing.T) {
	if lv, prof, ok := doorSkillPanelOf(map[string]int{"门技等级": 1, "门技熟练度": 0}); !ok || lv != 1 || prof != 0 {
		t.Fatalf("显式面板字段 1/0，得到 %d/%d ok=%v", lv, prof, ok)
	}
	if lv, prof, ok := doorSkillPanelOf(map[string]int{"门技": 200, "门技等级": 1, "门技熟练度": 0}); !ok || lv != 7 || prof != 60 {
		t.Fatalf("累计经验 200 应换算为 7/60，得到 %d/%d ok=%v", lv, prof, ok)
	}
	if _, _, ok := doorSkillPanelOf(map[string]int{"金钱": 1}); ok {
		t.Fatal("没有门技字段时不应补发")
	}
}

// sendLoginDoorSkill：登录补发 0x7B 0x49/0x4A，重登后门技面板不再被 0x1E 模板冲成 0/0。
func TestSendLoginDoorSkillBurst(t *testing.T) {
	oldCfg := cfg
	defer func() { cfg = oldCfg }()
	cfg = defaultServerConfig()

	sock := &captureSock{}
	c := &Conn{log: &Logger{}, sock: sock, evState: jyevents.NewState()}
	c.evState.Attrs["门技"] = 200
	c.evState.Attrs["门技等级"] = 1
	c.evState.Attrs["门技熟练度"] = 0

	c.sendLoginDoorSkill()

	frames := framesByCmd(sock, cmdAttr7B)
	if len(frames) != 1 {
		t.Fatalf("应发 1 帧 0x7B，实际 %d", len(frames))
	}
	want := []byte{
		0x49, 0x01, 0x07, 0x00, 0x00, 0x00, // 门技等级 7
		0x4A, 0x01, 0x3C, 0x00, 0x00, 0x00, // 门技熟练度 60
	}
	if string(frames[0]) != string(want) {
		t.Fatalf("门技补发 0x7B 应为 % X，实际 % X", want, frames[0])
	}

	// 没接触过门技的新号：一帧都不发。
	emptySock := &captureSock{}
	empty := &Conn{log: &Logger{}, sock: emptySock, evState: jyevents.NewState()}
	empty.sendLoginDoorSkill()
	if n := len(framesByCmd(emptySock, cmdAttr7B)); n != 0 {
		t.Fatalf("无门技字段不该发 0x7B，实际 %d 帧", n)
	}
}

// execClickEvent 的 属:门技:N 必须把换算后的等级/熟练度写回账本（供登录补发），
// 不能只塞进 0x7B 的临时 attrRefresh。
func TestDoorSkillExpPersistsPanelAttrs(t *testing.T) {
	sc, err := jyevents.LoadFile("data/事件.csv")
	if err != nil {
		t.Fatalf("载入事件表失败: %v", err)
	}
	oldEvents, oldMoney := setup.events, setup.money
	setup.events, setup.money = sc, 1000
	defer func() { setup.events, setup.money = oldEvents, oldMoney }()

	sock := &captureSock{}
	c := &Conn{log: &Logger{}, sock: sock, evState: jyevents.NewState()}
	c.moneyNow, c.moneyInit = 1000, true

	c.execClickEvent(5101, 38) // 属:门技:200

	if got := c.evState.Attrs["门技等级"]; got != 7 {
		t.Fatalf("门技等级应写回 7，实际 %d", got)
	}
	if got := c.evState.Attrs["门技熟练度"]; got != 60 {
		t.Fatalf("门技熟练度应写回 60，实际 %d", got)
	}
	frames := framesByCmd(sock, cmdAttr7B)
	if len(frames) == 0 {
		t.Fatal("事件后应下发 0x7B")
	}
	found := false
	for _, f := range frames {
		if len(f) >= 12 && bytesContains(f, []byte{0x49, 0x01, 0x07, 0x00, 0x00, 0x00}) &&
			bytesContains(f, []byte{0x4A, 0x01, 0x3C, 0x00, 0x00, 0x00}) {
			found = true
		}
	}
	if !found {
		t.Fatalf("事件 0x7B 应含门技 7/60，实际 % X", frames)
	}
}

func bytesContains(hay, needle []byte) bool {
	if len(needle) == 0 {
		return true
	}
	for i := 0; i+len(needle) <= len(hay); i++ {
		match := true
		for j := range needle {
			if hay[i+j] != needle[j] {
				match = false
				break
			}
		}
		if match {
			return true
		}
	}
	return false
}
