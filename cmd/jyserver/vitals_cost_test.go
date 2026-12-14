package main

import (
	"encoding/binary"
	"testing"

	"jyserver/internal/jydata"
	"jyserver/internal/jyevents"
)

// attr7BValue 从所有 0x7B 帧里找指定 attr id 的最后一个绝对值。
func attr7BValue(frames [][]byte, id byte) (int, bool) {
	got, ok := 0, false
	for _, p := range frames {
		for i := 0; i+6 <= len(p); i += 6 {
			if p[i] == id && p[i+1] == 0x01 {
				got = int(int32(binary.LittleEndian.Uint32(p[i+2 : i+6])))
				ok = true
			}
		}
	}
	return got, ok
}

func newDrugConn() (*Conn, *captureSock) {
	sock := &captureSock{}
	c := &Conn{log: &Logger{}, sock: sock}
	c.evState = jyevents.NewState()
	return c, sock
}

var vitalityDrugArgs = []byte{0x8A, 0x6D, 0x00, 0x00, 0xC8, 0x01, 0x03, 0x00, 0x00, 0x00, 0x13}

func withVitalityDrug(t *testing.T) func() {
	t.Helper()
	oldCfg, oldTables := cfg, setup.tables
	cfg = defaultServerConfig()
	cfg.ItemUseCheck = false
	setup.tables = &jydata.Tables{Medicine: map[uint32]*jydata.Medicine{
		28042: {ID: 28042, Name: "活力颂", Jing: 50, Qi: 50, Shen: 50},
	}}
	return func() { cfg, setup.tables = oldCfg, oldTables }
}

// TestDrugRestoreIsRelative 吃药必须按药品表的回复量做**相对回复**：
// 精 100 → 吃活力颂(+50) → 150，再吃一次 → 200，封顶 260。
func TestDrugRestoreIsRelative(t *testing.T) {
	defer withVitalityDrug(t)()
	cfg.StartJing = 100

	c, sock := newDrugConn()
	if v := c.initVitals(); v.Jing != 100 {
		t.Fatalf("start_jing=100 应让新角色精为 100，得到 %d", v.Jing)
	}

	handleUseItem(c, vitalityDrugArgs)
	if v := c.vSnapshot().Jing; v != 150 {
		t.Fatalf("100 + 50 应得 150，账本得到 %d", v)
	}
	if got, ok := attr7BValue(framesByCmd(sock, cmdAttr7B), AttrIDJing); !ok || got != 150 {
		t.Fatalf("0x7B 精应推 150，得到 %d（ok=%v）", got, ok)
	}

	handleUseItem(c, vitalityDrugArgs)
	if v := c.vSnapshot().Jing; v != 200 {
		t.Fatalf("150 + 50 应得 200，账本得到 %d", v)
	}
	if got, _ := attr7BValue(framesByCmd(sock, cmdAttr7B), AttrIDJing); got != 200 {
		t.Fatalf("0x7B 精应推 200，得到 %d", got)
	}

	// 连吃 5 颗也不会超过上限
	for i := 0; i < 5; i++ {
		handleUseItem(c, vitalityDrugArgs)
	}
	if snap := c.vSnapshot(); snap.Jing != snap.JingMax {
		t.Fatalf("应封顶在 %d，得到 %d", snap.JingMax, snap.Jing)
	}
}

// TestSpendVitalsHook 操作扣精走统一入口：账本扣、0x7B 推新值。
func TestSpendVitalsHook(t *testing.T) {
	defer withVitalityDrug(t)()

	c, sock := newDrugConn()
	c.initVitals()

	v, changed := c.spendVitals(vitalsDelta{Jing: 30})
	if !changed || v.Jing != 230 {
		t.Fatalf("扣 30 应得 230（changed=%v），得到 %d", changed, v.Jing)
	}
	if got, ok := attr7BValue(framesByCmd(sock, cmdAttr7B), AttrIDJing); !ok || got != 230 {
		t.Fatalf("扣精后 0x7B 应推 230，得到 %d（ok=%v）", got, ok)
	}

	// 成本为 0 时不应产生任何包
	before := len(sock.frames)
	if _, ch := c.spendVitals(vitalsDelta{}); ch {
		t.Fatal("零成本不该报变化")
	}
	if len(sock.frames) != before {
		t.Fatal("零成本不该下发 0x7B")
	}

	// 扣到 0 后吃药，回的仍是「当前值 + 回复量」
	c.spendVitals(vitalsDelta{Jing: 230})
	handleUseItem(c, vitalityDrugArgs)
	if v := c.vSnapshot().Jing; v != 50 {
		t.Fatalf("精尽(0) + 50 应得 50，得到 %d", v)
	}
}

// TestStartVitalsOverrideExistingSave start_* 是登录覆盖：
// 已有存档（vit.* 键都在）也必须能压到指定值，否则老账号没法验证回复量。
func TestStartVitalsOverrideExistingSave(t *testing.T) {
	old := cfg
	defer func() { cfg = old }()
	cfg = defaultServerConfig()

	c, _ := newDrugConn()
	c.initVitals()
	c.addVitals(vitalsDelta{Jing: -60}) // 模拟一份精=200 的存档
	if got := c.vSnapshot().Jing; got != 200 {
		t.Fatalf("存档应为 200，得到 %d", got)
	}
	cfg.StartJing = 100
	if got := c.initVitals().Jing; got != 100 {
		t.Fatalf("登录覆盖后应为 100，得到 %d", got)
	}
}

// TestApplyConfigVitalsCost 新配置键能解析，且默认值全 0（不猜数值）。
func TestApplyConfigVitalsCost(t *testing.T) {
	old := cfg
	defer func() { cfg = old }()
	cfg = defaultServerConfig()
	for _, n := range []int{cfg.StartJing, cfg.StartQi, cfg.StartShen,
		cfg.CostMoveJing, cfg.CostLearnJing, cfg.CostAttackJing, cfg.CostAttackQi, cfg.CostAttackShen} {
		if n != 0 {
			t.Fatalf("扣精/初值默认必须全 0，得到 %d", n)
		}
	}
	// 唯一例外：0x6E 小游戏扣精是用户定案的工程选择（暂定 10），不在「全 0」之列。
	if cfg.CostMiniGameJing != 10 {
		t.Fatalf("cost_minigame_jing 默认应为 10，得到 %d", cfg.CostMiniGameJing)
	}

	applyConfig([]byte(`
[vitals]
start_jing=100
start_qi=40
start_shen=200
cost_move_jing=1
cost_minigame_jing=12
cost_learn_jing=7
cost_attack_jing=2
cost_attack_qi=3
cost_attack_shen=4
`))
	want := []struct {
		name string
		got  int
		want int
	}{
		{"start_jing", cfg.StartJing, 100}, {"start_qi", cfg.StartQi, 40},
		{"start_shen", cfg.StartShen, 200}, {"cost_move_jing", cfg.CostMoveJing, 1},
		{"cost_minigame_jing", cfg.CostMiniGameJing, 12},
		{"cost_learn_jing", cfg.CostLearnJing, 7}, {"cost_attack_jing", cfg.CostAttackJing, 2},
		{"cost_attack_qi", cfg.CostAttackQi, 3}, {"cost_attack_shen", cfg.CostAttackShen, 4},
	}
	for _, w := range want {
		if w.got != w.want {
			t.Errorf("%s = %d，want %d", w.name, w.got, w.want)
		}
	}
}
