package main

import (
	"bytes"
	"testing"

	"jyserver/internal/jydata"
	"jyserver/internal/jyevents"
)

func newVitalsConn() *Conn {
	c := &Conn{log: &Logger{}} // 空 Logger：只往 stdout 打，不落文件
	c.evState = jyevents.NewState()
	return c
}

// TestVitalsDefaults 登录初始值必须与 0x1E 模板一致（0x228~0x23C、0x26A/0x26D）。
func TestVitalsDefaults(t *testing.T) {
	c := newVitalsConn()
	v := c.initVitals()
	want := defaultVitals()
	if v != want {
		t.Fatalf("初始状态 %+v，应为 %+v", v, want)
	}
	// 落库后再读一遍，确认键名写对
	if got := c.vSnapshot(); got != want {
		t.Fatalf("回读 %+v，应为 %+v", got, want)
	}
}

// TestVitalsDeltaClamp 增减要夹在 [0, 上限] 内。
func TestVitalsDeltaClamp(t *testing.T) {
	c := newVitalsConn()
	c.initVitals()

	v, ch := c.addVitals(vitalsDelta{Jing: -1000})
	if !ch || v.Jing != 0 {
		t.Fatalf("精扣光后应为 0，得到 %d（changed=%v）", v.Jing, ch)
	}
	v, _ = c.addVitals(vitalsDelta{Jing: 1000})
	if v.Jing != v.JingMax {
		t.Fatalf("精应封顶 %d，得到 %d", v.JingMax, v.Jing)
	}
	// 上限增长后当前值不变，允许再涨
	v, _ = c.addVitals(vitalsDelta{JingMax: 40})
	if v.JingMax != 300 {
		t.Fatalf("精上限应为 300，得到 %d", v.JingMax)
	}
	// 无变化时 changed 必须为 false（避免空发包）
	if _, ch := c.addVitals(vitalsDelta{}); ch {
		t.Fatalf("空变更不该报告 changed")
	}
}

// TestSetVitalsFull 客栈休息把四项补满，不碰饱食/饮水。
func TestSetVitalsFull(t *testing.T) {
	c := newVitalsConn()
	c.initVitals()
	c.addVitals(vitalsDelta{Jing: -200, Qi: -50, Shen: -100, Food: -30})
	v, ch := c.setVitalsFull()
	if !ch {
		t.Fatalf("应当有变化")
	}
	if v.Jing != v.JingMax || v.Qi != v.QiMax || v.Shen != v.ShenMax || v.Nei != v.NeiMax {
		t.Fatalf("未补满：%+v", v)
	}
	if v.Food != 70 {
		t.Fatalf("饱食不该被住店改变，得到 %d", v.Food)
	}
	// 已经满的时候不应再报变化
	if _, ch := c.setVitalsFull(); ch {
		t.Fatalf("满值住店不该报变化")
	}
}

// TestVitals7BIds 0x7B 的 attr id 与真服抓包对齐（2026-11-28 21:48 吃药 + 过夜）。
func TestVitals7BIds(t *testing.T) {
	got := []byte{AttrIDJing, AttrIDQi, AttrIDShen, AttrIDNei, AttrIDFood, AttrIDWater}
	want := []byte{0x16, 0x18, 0x1a, 0x1b, 0x34, 0x36}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("第 %d 个 attr id = 0x%02X，应为 0x%02X", i, got[i], want[i])
		}
	}
	// 组包：8 项 × 6 字节，第 2 字节固定 0x01
	p := buildAttrAck7B(AttrEntry{ID: AttrIDJing, Value: 210})
	if len(p) != 6 || p[0] != 0x16 || p[1] != 0x01 || p[2] != 210 {
		t.Fatalf("组包不对：% x", p)
	}
}

// TestVitalsRegenTick 有饱食时精气回升、饱食递减。
func TestVitalsRegenTick(t *testing.T) {
	old := cfg
	defer func() { cfg = old }()
	cfg = defaultServerConfig()

	c := newVitalsConn()
	c.initVitals()
	c.addVitals(vitalsDelta{Jing: -20, Qi: -10, Shen: -10, Nei: 0})
	before := c.vSnapshot()
	c.vitalsTick()
	after := c.vSnapshot()

	if after.Food != before.Food-cfg.FoodDrain {
		t.Fatalf("饱食应减 %d：%d → %d", cfg.FoodDrain, before.Food, after.Food)
	}
	if after.Jing != before.Jing+cfg.JingRegen {
		t.Fatalf("精应回 %d：%d → %d", cfg.JingRegen, before.Jing, after.Jing)
	}
	if after.Qi != before.Qi+cfg.QiRegen {
		t.Fatalf("气应回 %d：%d → %d", cfg.QiRegen, before.Qi, after.Qi)
	}
	if after.Shen != before.Shen+cfg.ShenRegen {
		t.Fatalf("神应回 %d：%d → %d", cfg.ShenRegen, before.Shen, after.Shen)
	}
}

// TestVitalsStarve 饱食为 0 时停止恢复，但精保持不变。
// 官服没有「饿肚子掉精」规则，Go 服不自造（用户一手事实，2026-12-04）。
func TestVitalsStarve(t *testing.T) {
	old := cfg
	defer func() { cfg = old }()
	cfg = defaultServerConfig()

	c := newVitalsConn()
	c.initVitals()
	c.addVitals(vitalsDelta{Food: -1000, Jing: -100}) // 饿到底
	before := c.vSnapshot()
	c.vitalsTick()
	after := c.vSnapshot()
	if after.Food != 0 {
		t.Fatalf("饱食应停在 0，得到 %d", after.Food)
	}
	if after.Jing != before.Jing {
		t.Fatalf("饱食为 0 时精不应变化（不自造掉精规则）：%d → %d", before.Jing, after.Jing)
	}
	if after.Qi != before.Qi {
		t.Fatalf("饱食为 0 不该回气：%d → %d", before.Qi, after.Qi)
	}
}

// TestRestStage5F 0x5F 的组包：<u8 阶段><u8 0x01><u32 金额>。
func TestRestStage5F(t *testing.T) {
	got := restStage5F(1, 0x0D6C63)
	want := []byte{0x01, 0x01, 0x63, 0x6C, 0x0D, 0x00}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("0x5F 第 %d 字节 = 0x%02X，应为 0x%02X", i, got[i], want[i])
		}
	}
}

// TestRest57Steps 0x57 首字节的三步语义（真服 03/01/02）。
func TestRest57Steps(t *testing.T) {
	if restStepAsk != 0x03 || restStepBegin != 0x01 || restStepEnd != 0x02 {
		t.Fatalf("0x57 步骤常量被改动：%02X/%02X/%02X", restStepAsk, restStepBegin, restStepEnd)
	}
}

// TestFindMedicine 请求载荷里 u16/u32/偏移 1 三种写法都要能认出来。
func TestFindMedicine(t *testing.T) {
	old := setup.tables
	setup.tables = &jydata.Tables{Medicine: map[uint32]*jydata.Medicine{
		31001: {ID: 31001, Name: "熟牛肉", Jing: 20, Food: 20},
		28005: {ID: 28005, Name: "人形何首乌", Qi: 500},
	}}
	defer func() { setup.tables = old }()

	cases := []struct {
		name string
		args []byte
		want int
	}{
		{"u16 开头", []byte{0x19, 0x79}, 31001},
		{"u32 开头", []byte{0x19, 0x79, 0x00, 0x00}, 31001},
		{"偏移1", []byte{0x00, 0x19, 0x79, 0x00}, 31001},
		{"何首乌", []byte{0x65, 0x6d}, 28005},
		{"不是药品", []byte{0x01, 0x02, 0x03}, 0},
	}
	for _, tc := range cases {
		m, id, _ := findMedicine(tc.args)
		if tc.want == 0 {
			if m != nil {
				t.Fatalf("%s：不该命中，得到 %s", tc.name, m.Name)
			}
			continue
		}
		if m == nil || id != tc.want {
			t.Fatalf("%s：应命中 %d，得到 %v/%d", tc.name, tc.want, m, id)
		}
	}
}

// TestDescribeMedicine 效果摘要只列非零项。
func TestDescribeMedicine(t *testing.T) {
	m := &jydata.Medicine{Name: "熟牛肉", Jing: 20, Food: 20}
	if got := describeMedicine(m, 1); got != "（精+20、饱食+20）" {
		t.Fatalf("摘要 = %q", got)
	}
	if got := describeMedicine(m, 2); got != "（精+40、饱食+40）" {
		t.Fatalf("×2 摘要 = %q", got)
	}
	if got := describeMedicine(&jydata.Medicine{Name: "空"}, 1); got != "" {
		t.Fatalf("无效果应为空串，得到 %q", got)
	}
}

// ── 消点提升精/气/神/内力上限（2026-11-29 17:44 真服抓包，文档 48 §1.3）──

func withCapsConn(t *testing.T) (*Conn, *captureSock, func()) {
	t.Helper()
	oldCfg := cfg
	cfg = defaultServerConfig()
	sock := &captureSock{}
	c := &Conn{log: &Logger{}, sock: sock}
	c.evState = jyevents.NewState()
	c.initVitals()
	return c, sock, func() { cfg = oldCfg }
}

// capFrameValues 把 0x7B 帧解成 attr id → 值；每帧必须是单 attr 6 字节。
func capFrameValues(t *testing.T, sock *captureSock) map[byte]int64 {
	t.Helper()
	out := map[byte]int64{}
	for _, f := range framesByCmd(sock, cmdAttr7B) {
		if len(f) != 6 {
			t.Fatalf("上限帧必须是 6 字节单 attr，实际 %d 字节：% X", len(f), f)
		}
		if f[1] != attrFlagSet {
			t.Fatalf("flag 应为 0x%02X，实际 % X", attrFlagSet, f)
		}
		if _, dup := out[f[0]]; dup {
			t.Fatalf("attr 0x%02X 重复下发", f[0])
		}
		v := uint32(f[2]) | uint32(f[3])<<8 | uint32(f[4])<<16 | uint32(f[5])<<24
		out[f[0]] = int64(v)
	}
	return out
}

// TestLearnCapsRelativeFrames 默认 relative：4 帧单 attr，只抬上限不补当前值。
func TestLearnCapsRelativeFrames(t *testing.T) {
	c, sock, done := withCapsConn(t)
	defer done()

	c.applyLearnCaps(8006, 1, 2)

	if got := len(framesByCmd(sock, cmdAttr7B)); got != 4 {
		t.Fatalf("应下发 4 帧单 attr 0x7B，实际 %d 帧", got)
	}
	got := capFrameValues(t, sock)
	want := map[byte]int64{
		AttrIDJingMax: 260 + 400,
		AttrIDQiMax:   108 + 400,
		AttrIDShenMax: 308 + 400,
		AttrIDNeiMax:  1 + 5,
	}
	for id, w := range want {
		if got[id] != w {
			t.Fatalf("attr 0x%02X 应为 %d，得到 %d", id, w, got[id])
		}
	}
	v := c.vSnapshot()
	if v.Jing != 260 || v.Qi != 108 || v.Shen != 308 || v.Nei != 1 {
		t.Fatalf("当前值不应被补满/改动，得到 %+v", v)
	}
}

// TestLearnCapsAbsoluteMatchesRealServer absolute 模式逐字节复现真服等级 1 / 3 的 4 帧。
func TestLearnCapsAbsoluteMatchesRealServer(t *testing.T) {
	c, sock, done := withCapsConn(t)
	defer done()
	cfg.LearnCapSync = "absolute"

	c.applyLearnCaps(8006, 0, 1)
	want1 := [][]byte{
		{0x15, 0x01, 0x62, 0x02, 0, 0}, // 精上限 610
		{0x17, 0x01, 0x60, 0x09, 0, 0}, // 气上限 2400
		{0x19, 0x01, 0x62, 0x02, 0, 0}, // 神上限 610
		{0x1C, 0x01, 0x06, 0x00, 0, 0}, // 内力上限 6
	}
	for i, w := range want1 {
		if got := framesByCmd(sock, cmdAttr7B)[i]; !bytes.Equal(got, w) {
			t.Fatalf("等级 1 第 %d 帧应为 % X，得到 % X", i, w, got)
		}
	}

	sock.frames = nil
	c.applyLearnCaps(8006, 2, 3)
	want3 := [][]byte{
		{0x15, 0x01, 0x82, 0x05, 0, 0}, // 1410
		{0x17, 0x01, 0x80, 0x0C, 0, 0}, // 3200
		{0x19, 0x01, 0x82, 0x05, 0, 0}, // 1410
		{0x1C, 0x01, 0x10, 0x00, 0, 0}, // 16
	}
	for i, w := range want3 {
		if got := framesByCmd(sock, cmdAttr7B)[i]; !bytes.Equal(got, w) {
			t.Fatalf("等级 3 第 %d 帧应为 % X，得到 % X", i, w, got)
		}
	}
}

// TestLearnCapsOnlyForBasicNeigong 真服同场消 3921 蔣家心法一帧上限都没有；off 也不发。
func TestLearnCapsOnlyForBasicNeigong(t *testing.T) {
	c, sock, done := withCapsConn(t)
	defer done()

	c.applyLearnCaps(3921, 0, 1)
	if got := len(framesByCmd(sock, cmdAttr7B)); got != 0 {
		t.Fatalf("非基本内功不该发上限帧，实际 %d 帧", got)
	}
	cfg.LearnCapSync = "off"
	c.applyLearnCaps(8006, 0, 1)
	if got := len(framesByCmd(sock, cmdAttr7B)); got != 0 {
		t.Fatalf("off 模式不该发上限帧，实际 %d 帧", got)
	}
	if v := c.vSnapshot(); v.JingMax != 260 || v.QiMax != 108 || v.NeiMax != 1 {
		t.Fatalf("被跳过时上限不该变，得到 %+v", v)
	}
}

// TestLearnCapsResendWithoutLevelUp 真服每条 0x5E 都重发 4 帧，即使本次没升级。
func TestLearnCapsResendWithoutLevelUp(t *testing.T) {
	c, sock, done := withCapsConn(t)
	defer done()

	c.applyLearnCaps(8006, 2, 2)

	if got := len(framesByCmd(sock, cmdAttr7B)); got != 4 {
		t.Fatalf("未升级也应重发 4 帧，实际 %d 帧", got)
	}
	if v := c.vSnapshot(); v.JingMax != 260 || v.QiMax != 108 || v.ShenMax != 308 || v.NeiMax != 1 {
		t.Fatalf("未升级上限不该变，得到 %+v", v)
	}
}

// ── 睡袋休息（0x57 06）──

func newSleepBagConn(t *testing.T) (*Conn, *captureSock) {
	t.Helper()
	oldCfg, oldTables := cfg, setup.tables
	t.Cleanup(func() { cfg, setup.tables = oldCfg, oldTables })
	cfg = defaultServerConfig()
	setup.tables = &jydata.Tables{Equipment: map[uint32]*jydata.Equipment{
		sleepBagItemID: {ItemID: sleepBagItemID, Name: "睡袋", Durability: 30},
	}}
	sock := &captureSock{}
	c := &Conn{log: &Logger{}, sock: sock}
	c.evState = jyevents.NewState()
	c.evState.Items[sleepBagItemID] = 1
	c.moneyNow = 500
	c.moneyInit = true
	c.initVitals()
	return c, sock
}

// TestRestSleepBagFlow 睡袋与客栈共用 0x5F/0x7B 流程，不扣房钱，每次使用次数 -1。
func TestRestSleepBagFlow(t *testing.T) {
	c, sock := newSleepBagConn(t)
	c.addVitals(vitalsDelta{Jing: -100, Qi: -50, Shen: -100, Food: -40, Water: -30})

	handleRest57(c, []byte{0x06, 0x01, 0x00, 0x00, 0x00, 0x02})

	if c.restKind != restKindSleepBag {
		t.Fatalf("休息类型应为睡袋，得到 %d", c.restKind)
	}
	if got := c.sleepBagRemainingUses(); got != 29 {
		t.Fatalf("使用一次后应剩 29 次，得到 %d", got)
	}
	if got := c.itemDurability(sleepBagItemID); got != 29 {
		t.Fatalf("耐久显示应为 29，得到 %d", got)
	}
	if got := framesByCmd(sock, cmdRestNight5F); len(got) != 1 || !bytes.Equal(got[0], []byte{0x01, 0x01, 0, 0, 0, 0}) {
		t.Fatalf("开始帧应为 0x5F 01 01 0，得到 % X", got)
	}
	wantDel := []byte{0x8E, 0xBB, 0, 0, 30, 1} // 48014 = 0xBB8E，旧耐久 30
	if got := framesByCmd(sock, cmdUseItem0B); len(got) != 1 || !bytes.Equal(got[0], wantDel) {
		t.Fatalf("删旧睡袋帧应为 % X，得到 % X", wantDel, got)
	}
	wantIn := []byte{0x8E, 0xBB, 0, 0, 29, 1}
	if got := framesByCmd(sock, cmdItemIn77); len(got) != 1 || !bytes.Equal(got[0], wantIn) {
		t.Fatalf("新耐久入包帧应为 % X，得到 % X", wantIn, got)
	}

	handleRest57(c, []byte{0x02, 0x0D, 0x00, 0x00, 0x00, 0x0E})

	if got := c.curMoney(); got != 500 {
		t.Fatalf("睡袋不扣房钱，余额应保持 500，得到 %d", got)
	}
	v := c.vSnapshot()
	if v.Jing != v.JingMax || v.Qi != v.QiMax || v.Shen != v.ShenMax || v.Nei != v.NeiMax {
		t.Fatalf("精气神内力应补满：%+v", v)
	}
	if v.Food != v.FoodMax || v.Water != v.WaterMax {
		t.Fatalf("饱食饮水应补满：%+v", v)
	}
	f5f := framesByCmd(sock, cmdRestNight5F)
	if !bytes.Equal(f5f[len(f5f)-1], []byte{0x02, 0x01, 0xF4, 0x01, 0, 0}) {
		t.Fatalf("结算帧应为 0x5F 02 01 500，得到 % X", f5f[len(f5f)-1])
	}
	if c.restKind != restKindNone {
		t.Fatalf("结算后休息类型应清零，得到 %d", c.restKind)
	}
}

// TestRestSleepBagDepletes 次数耗尽时删掉睡袋，之后再用被拒。
func TestRestSleepBagDepletes(t *testing.T) {
	c, sock := newSleepBagConn(t)
	c.evState.Attrs[sleepBagUsesAttr] = 1

	handleRest57(c, []byte{0x06, 0x01, 0x00, 0x00, 0x00, 0x02})

	if c.evState.Items[sleepBagItemID] != 0 {
		t.Fatalf("次数耗尽后睡袋应从背包移除，余 %d", c.evState.Items[sleepBagItemID])
	}
	wantDel := []byte{0x8E, 0xBB, 0, 0, 1, 1}
	if got := framesByCmd(sock, cmdUseItem0B); len(got) != 1 || !bytes.Equal(got[0], wantDel) {
		t.Fatalf("耗尽删包帧应为 % X，得到 % X", wantDel, got)
	}
	if got := framesByCmd(sock, cmdItemIn77); len(got) != 0 {
		t.Fatalf("耗尽后不该再入包，得到 % X", got)
	}

	handleRest57(c, []byte{0x06, 0x01, 0x00, 0x00, 0x00, 0x02})
	if got := len(framesByCmd(sock, cmdRestNight5F)); got != 1 {
		t.Fatalf("没有睡袋时不该开始休息，0x5F 应为 1 帧，实际 %d", got)
	}
	if got := len(framesByCmd(sock, cmdAccount)); got == 0 {
		t.Fatalf("没有睡袋时应下发系统提示")
	}
	if got := c.sleepBagRemainingUses(); got != 30 {
		t.Fatalf("新睡袋应恢复 30 次，得到 %d", got)
	}
}

// TestRestSleepBagRejectedInBattle 战斗中不得用睡袋（官服字符串）。
func TestRestSleepBagRejectedInBattle(t *testing.T) {
	c, sock := newSleepBagConn(t)
	c.battleActive = true

	handleRest57(c, []byte{0x06, 0x01, 0x00, 0x00, 0x00, 0x02})

	if got := len(framesByCmd(sock, cmdRestNight5F)); got != 0 {
		t.Fatalf("战斗中不该回 0x5F，实际 %d 帧", got)
	}
	if got := len(framesByCmd(sock, cmdAccount)); got == 0 {
		t.Fatalf("战斗中应下发系统提示")
	}
	if c.evState.Items[sleepBagItemID] != 1 {
		t.Fatalf("被拒时不该消耗睡袋")
	}
	if got := c.sleepBagRemainingUses(); got != 30 {
		t.Fatalf("被拒时不该扣使用次数，得到 %d", got)
	}
}

// TestRestInnStillChargesFee 确认客栈流程仍收房钱，没有被睡袋分支改坏。
func TestRestInnStillChargesFee(t *testing.T) {
	c, sock := newSleepBagConn(t)

	handleRest57(c, []byte{0x03, 0x01, 0x00, 0x00, 0x00, 0x02})
	if got := len(framesByCmd(sock, cmdRestAsk8B)); got != 1 {
		t.Fatalf("询价应回 0x8B，实际 %d 帧", got)
	}
	handleRest57(c, []byte{0x01, 0x09, 0x00, 0x00, 0x00, 0x82})
	handleRest57(c, []byte{0x02, 0x0D, 0x00, 0x00, 0x00, 0x0E})

	if got := c.curMoney(); got != 500-cfg.RestFee {
		t.Fatalf("客栈应扣房钱 %d，余额应为 %d，得到 %d", cfg.RestFee, 500-cfg.RestFee, got)
	}
	f5f := framesByCmd(sock, cmdRestNight5F)
	if len(f5f) != 2 || !bytes.Equal(f5f[0], []byte{0x01, 0x01, 10, 0, 0, 0}) {
		t.Fatalf("客栈开始帧应为 0x5F 01 01 10，得到 % X", f5f)
	}
	wantEnd := []byte{0x02, 0x01, byte(500 - cfg.RestFee), 0x01, 0, 0}
	if !bytes.Equal(f5f[1], wantEnd) {
		t.Fatalf("客栈结算帧应为 0x5F 02 01 %d，得到 % X", 500-cfg.RestFee, f5f[1])
	}
}
