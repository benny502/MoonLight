package main

import (
	"encoding/hex"
	"testing"

	"jyserver/internal/jydata"
	"jyserver/internal/jyevents"
)

// === 官服 2026-12-02 21:22:45 修炼内功样本（neigong_snapshot.pcapng，密钥 0x13）===
//
// 这五帧是本轮全部真值，测试逐字节比对，别再靠记忆改实现。

// C→S 0x62：type=1 内功=0x16，6 字节（资料里的 8 字节是误记）。
const (
	neigong62Frame = "01160000005c"
	// S→C 0x7B 气（单 attr）
	neigong7BQiFrame = "180168010000"
	// S→C 0x76 两条 8 字节：熟练度 6 / 第二条 264
	neigong76Frame = "64050101060000006405020108010000"
	// S→C 0x7B 精 303 / 气 360 / 神 367 / 内力 30
	neigong7BFourFrame = "16012f010000" + "180168010000" + "1a016f010000" + "1b011e000000"
	// S→C 0x6F：气 360 / 内力 30 / 内力上限 30 / u16 0
	neigong6FFrame = "680100001e0000001e0000000000"
	// S→C 0x80：内功 3921 等级 2 熟练度 6
	neigong80Frame = "510f020006000000"
)

func TestParseNeigong62Official(t *testing.T) {
	b, err := hex.DecodeString(neigong62Frame)
	if err != nil {
		t.Fatal(err)
	}
	req, ok := parseNeigong62(b)
	if !ok {
		t.Fatal("6 字节官服样本必须能解析")
	}
	if req.Type != 1 {
		t.Fatalf("type = %d，应为 1", req.Type)
	}
	if req.Inner != 0x16 {
		t.Fatalf("内功编号 = %d，应为 22(0x16)", req.Inner)
	}
	if req.Tail != 0x5C {
		t.Fatalf("尾字节 = 0x%02X，应为 0x5C", req.Tail)
	}
	// 旧资料记成 8 字节；少于 6 字节必须判失败，多出来的字节按 padding 忽略。
	if _, ok := parseNeigong62(b[:5]); ok {
		t.Fatal("5 字节不该通过")
	}
	if _, ok := parseNeigong62(append(b, 0, 0)); !ok {
		t.Fatal("多 2 字节 padding 应容忍")
	}
}

func TestBuildNeigong76Official(t *testing.T) {
	want, _ := hex.DecodeString(neigong76Frame)
	got := buildNeigong76(6, 264)
	if hex.EncodeToString(got) != hex.EncodeToString(want) {
		t.Fatalf("0x76 = % x，应为 % x", got, want)
	}
	if len(got) != 16 {
		t.Fatalf("0x76 必须 16 字节（两条 8 字节），实际 %d", len(got))
	}
}

func TestBuildNeigongBox6FOfficial(t *testing.T) {
	want, _ := hex.DecodeString(neigong6FFrame)
	got := buildNeigongBox6F(360, 30, 30)
	if hex.EncodeToString(got) != hex.EncodeToString(want) {
		t.Fatalf("0x6F = % x，应为 % x", got, want)
	}
	if len(got) != 14 {
		t.Fatalf("0x6F 必须 14 字节，实际 %d", len(got))
	}
}

func TestNeigongSkill80Official(t *testing.T) {
	want, _ := hex.DecodeString(neigong80Frame)
	got := buildSkillListAA([]skillRow{{ID: 3921, Level: 2, Exp: 6}})
	if hex.EncodeToString(got) != hex.EncodeToString(want) {
		t.Fatalf("0x80 = % x，应为 % x", got, want)
	}
}

func TestNeigong7BFramesOfficial(t *testing.T) {
	qi, _ := hex.DecodeString(neigong7BQiFrame)
	if got := buildAttrAck7B(AttrEntry{ID: AttrIDQi, Value: 360}); hex.EncodeToString(got) != hex.EncodeToString(qi) {
		t.Fatalf("0x7B(气) = % x，应为 % x", got, qi)
	}
	four, _ := hex.DecodeString(neigong7BFourFrame)
	got := buildAttrAck7B(
		AttrEntry{ID: AttrIDJing, Value: 303},
		AttrEntry{ID: AttrIDQi, Value: 360},
		AttrEntry{ID: AttrIDShen, Value: 367},
		AttrEntry{ID: AttrIDNei, Value: 30},
	)
	if hex.EncodeToString(got) != hex.EncodeToString(four) {
		t.Fatalf("0x7B(四项) = % x，应为 % x", got, four)
	}
}

// TestHeartSkillPicksHeartSlot 钉死「按装备槽反查内功」：0x62 只带编号（0x16），
// 我们没有「编号→武学 id」表，只能取第一个装备位置含「心」的槽。
func TestHeartSkillPicksHeartSlot(t *testing.T) {
	old := setup.tables
	defer func() { setup.tables = old }()
	setup.tables = &jydata.Tables{Skills: map[uint32]*jydata.SkillCoef{
		3921: {ID: 3921, Name: "蔣家心法", EquipPos: "{心;}"},
		3924: {ID: 3924, Name: "中鋒刀法", EquipPos: "{刀;格;}"},
	}}

	c := &Conn{evState: jyevents.NewState()}
	// 槽 0 放刀法、槽 5 放心法（与 2026-11-29 12:00 实测的槽位一致）
	c.evState.Attrs[equipAttrKey(0)] = 3924
	c.evState.Attrs[equipAttrKey(5)] = 3921

	got, ok := c.heartSkill()
	if !ok || got != 3921 {
		t.Fatalf("heartSkill = %d/%v，应为 3921/true", got, ok)
	}

	// 只装刀法时不能误判成内功。
	c2 := &Conn{evState: jyevents.NewState()}
	c2.evState.Attrs[equipAttrKey(0)] = 3924
	if _, ok := c2.heartSkill(); ok {
		t.Fatal("没装心法时不该返回内功")
	}
}

// TestNeigongDefaultGivesNoExp 钉死默认不开收益：样本四项状态一帧未变，
// 所以 neigong_gain 默认 0 时熟练度与等级都必须原样保留。
func TestNeigongDefaultGivesNoExp(t *testing.T) {
	oldGain := cfg.NeigongGain
	defer func() { cfg.NeigongGain = oldGain }()
	cfg.NeigongGain = 0

	lv, exp := applyLearnExp(2, 6, cfg.NeigongGain, 200, 1)
	if lv != 2 || exp != 6 {
		t.Fatalf("默认应保持 2 级/熟练度 6，实际 %d/%d", lv, exp)
	}
}

// TestNeigongConfigParse 钉死 config.ini 的写法：不认识的值一律回 official（默认行为），
// 避免有人写 neigong_reply=1 之类把修炼回包关掉却以为开着。
func TestNeigongConfigParse(t *testing.T) {
	oldR, oldG, oldC := cfg.NeigongReply, cfg.NeigongGain, cfg.NeigongNeiCost
	defer func() { cfg.NeigongReply, cfg.NeigongGain, cfg.NeigongNeiCost = oldR, oldG, oldC }()

	applyConfig([]byte(`
[learn]
neigong_reply=off
neigong_gain=9
neigong_nei_cost=5
`))
	if cfg.NeigongReply != "off" || cfg.NeigongGain != 9 || cfg.NeigongNeiCost != 5 {
		t.Fatalf("解析 = %s/%d/%d，want off/9/5", cfg.NeigongReply, cfg.NeigongGain, cfg.NeigongNeiCost)
	}

	applyConfig([]byte("[learn]\nneigong_reply=official\nneigong_gain=abc\n"))
	if cfg.NeigongReply != "official" {
		t.Errorf("official 应被接受，实际 %s", cfg.NeigongReply)
	}
	if cfg.NeigongGain != 9 {
		t.Errorf("非数字应保持原值 9，实际 %d", cfg.NeigongGain)
	}
}

// === 第二份官服样本（2026-12-02 21:26:12，combo_snapshot.pcapng）===
//
//	0x76 64 05 01 01 08 00 00 00 | 64 05 02 01 86 00 00 00   (8 / 134)
//	0x6F 90 01 00 00 28 00 00 00 28 00 00 00 00 00            (气 400 / 内力 40 / 上限 40)
//	0x80 51 0F 02 00 0A 00 00 00                               (3921 / 2 级 / 熟练度 10)
const (
	neigong76Frame2 = "64050101080000006405020186000000"
	neigong6FFrame2 = "9001000028000000280000000000"
)

// TestNeigong76SecondSample 钉死一个反例：0x76 序号 1 不是熟练度。
// 这一帧的熟练度是 10（见 0x80），序号 1 却是 8；而 8 = 内力上限 40 ÷ 5。
func TestNeigong76SecondSample(t *testing.T) {
	want, _ := hex.DecodeString(neigong76Frame2)
	got := buildNeigong76(8, 134)
	if hex.EncodeToString(got) != hex.EncodeToString(want) {
		t.Fatalf("0x76 第二样本 = % x，应为 % x", got, want)
	}
	if got := neigong76First(40); got != 8 {
		t.Fatalf("内力上限 40 的 0x76 首值应为 8，实际 %d", got)
	}
	if got := neigong76First(30); got != 6 {
		t.Fatalf("内力上限 30 的 0x76 首值应为 6，实际 %d", got)
	}
}

func TestNeigongBox6FSecondSample(t *testing.T) {
	want, _ := hex.DecodeString(neigong6FFrame2)
	got := buildNeigongBox6F(400, 40, 40)
	if hex.EncodeToString(got) != hex.EncodeToString(want) {
		t.Fatalf("0x6F 第二样本 = % x，应为 % x", got, want)
	}
}
