package main

import (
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

// TestVitalsStarve 饱食为 0 时不再恢复，反而掉精。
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
	if after.Jing != before.Jing-cfg.StarveJingLoss {
		t.Fatalf("饿肚子应掉 %d 精：%d → %d", cfg.StarveJingLoss, before.Jing, after.Jing)
	}
	if after.Qi != before.Qi {
		t.Fatalf("饿肚子不该回气：%d → %d", before.Qi, after.Qi)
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
