package main

import "testing"

// 官服 2026-12-02 21:03 clearpoint_snapshot.pcapng 消点样本（文档 63）：
//
//	21:02:32 S→C 0x7B  16 01 34 00 00 00                       → 精 52
//	21:03:10 C→S 0x5E  6F 98 51 0F 01 00 50 00 00 00 7E        → 师傅 39023 / 武功 3921 / 投 1 点
//	21:03:10 S→C 0x68  51 0F 02 00 00 00 00 00 38 00 2D 00     → 2 级 / 熟练度 0 / 剩学点 56 / 精 45
//	21:03:14 S→C 0x7B  16 01 2D 00 00 00                       → 精 45（0x61 灯笼确认触发，非消点帧）
//
// 神 0x1A=0x016F=367 前后不变 → 官服消点不扣神。
func TestLearnCostOfficialSample(t *testing.T) {
	oldJing, oldShen, oldModel, oldK := cfg.CostLearnJing, cfg.CostLearnShen, cfg.LearnJingModel, cfg.LearnJingK
	defer func() {
		cfg.CostLearnJing, cfg.CostLearnShen = oldJing, oldShen
		cfg.LearnJingModel, cfg.LearnJingK = oldModel, oldK
	}()

	cfg.CostLearnJing, cfg.CostLearnShen = 7, 0
	cfg.LearnJingModel, cfg.LearnJingK = "fixed", 7

	// 蒋家心法 3921 系数 1；悟性由回执反推为 16（gain 8 = need(1) 8 → 正好升到 2 级、熟练度 0）。
	j, s, src := learnCost(1, 16, 1)
	if j != 7 || s != 0 || src != "fixed" {
		t.Errorf("官服样本应扣精 7 / 神 0（fixed），实际 精=%d 神=%d src=%s", j, s, src)
	}

	// 逐点线性：投 100 点 = 700 精（尚无官服批量样本，这是选择的默认口径）。
	if j, _, _ := learnCost(100, 16, 1); j != 700 {
		t.Errorf("fixed 模型应逐点线性，100 点应是 700，实际 %d", j)
	}

	// formula 模型：⌊1/16⌋ + 7 = 7，与 fixed 在低系数武功上完全等价。
	cfg.LearnJingModel = "formula"
	if j, s, src := learnCost(1, 16, 1); j != 7 || s != 0 || src != "formula" {
		t.Errorf("formula 模型官服样本应为 7，实际 精=%d 神=%d src=%s", j, s, src)
	}
}

// 回执字段与熟练度模型必须同时对上：悟性 16 投 1 点 → 2 级、熟练度 0、剩学点 56、精 45。
func TestLearnOfficialSampleEcho(t *testing.T) {
	if g := learnGain(1, 16); g != 8 {
		t.Fatalf("悟性 16 投 1 点应换 8 点熟练度，实际 %d", g)
	}
	lvl, left := applyLearnExp(1, 0, 8, 200, 1)
	if lvl != 2 || left != 0 {
		t.Errorf("1 级 0 熟练度 + 8 → 应为 2 级 0 熟练度，实际 %d 级 %d", lvl, left)
	}

	got := buildSkill68(3921, uint16(lvl), uint32(left), 56, 45)
	want := testHex(t, "51 0F 02 00 00 00 00 00 38 00 2D 00")
	if string(got) != string(want) {
		t.Errorf("0x68 回执与官服不一致\n got % X\nwant % X", got, want)
	}
}

// 悟性异常 / 投点 0 时不能算出负数或除零。
func TestLearnCostGuards(t *testing.T) {
	oldModel, oldK := cfg.LearnJingModel, cfg.LearnJingK
	defer func() { cfg.LearnJingModel, cfg.LearnJingK = oldModel, oldK }()

	cfg.LearnJingModel, cfg.LearnJingK = "formula", 7
	if j, s, _ := learnCost(0, 0, 0); j < 0 || s < 0 {
		t.Errorf("投点 0 / 悟性 0 不应算出负数，实际 精=%d 神=%d", j, s)
	}
	if j, _, _ := learnCost(1, 0, 5); j != 12 {
		// 悟性 0 兜底成 1 → ⌊5/1⌋ + 7 = 12
		t.Errorf("悟性 0 应按 1 兜底（⌊5/1⌋+7=12），实际 %d", j)
	}
}

// 配置解析：learn_jing_model / cost_learn_shen / learn_jing_k 必须真的生效。
func TestLearnCostConfigParse(t *testing.T) {
	oldJ, oldS, oldM, oldK := cfg.CostLearnJing, cfg.CostLearnShen, cfg.LearnJingModel, cfg.LearnJingK
	defer func() {
		cfg.CostLearnJing, cfg.CostLearnShen = oldJ, oldS
		cfg.LearnJingModel, cfg.LearnJingK = oldM, oldK
	}()

	applyConfig([]byte(`
[learn]
cost_learn_jing=7
cost_learn_shen=0
learn_jing_model=formula
learn_jing_k=9
`))
	if cfg.CostLearnJing != 7 || cfg.CostLearnShen != 0 {
		t.Errorf("cost_learn_jing/shen = %d/%d，want 7/0", cfg.CostLearnJing, cfg.CostLearnShen)
	}
	if learnCostModel() != "formula" || cfg.LearnJingK != 9 {
		t.Errorf("model/K = %s/%d，want formula/9", learnCostModel(), cfg.LearnJingK)
	}

	// 未知取值要回落到 fixed，不能把服务器卡在奇怪状态。
	applyConfig([]byte("[learn]\nlearn_jing_model=随便写\n"))
	if learnCostModel() != "fixed" {
		t.Errorf("未知模型应回落 fixed，实际 %s", learnCostModel())
	}
}

// === 官服 2026-12-02 21:25 combo_snapshot.pcapng：投 10 点 ×3（文档 65）===
//
//	21:25:49 0x68 46 1F 07 00 0B 01 00 00 24 00 E9 00 → 7 级 / 熟练度 267 / 剩 36 / 精 233
//	21:25:53 0x68 46 1F 07 00 97 01 00 00 1A 00 A3 00 → 7 级 / 熟练度 407 / 剩 26 / 精 163
//	21:25:57 0x68 46 1F 08 00 84 00 00 00 10 00 5D 00 → 8 级 / 熟练度 132 / 剩 16 / 精 93
//
// 两个被这组数据钉死的事实：
//  1. 投 10 点扣 70 精（233→163→93）⇒ 精耗**按点逐点计**，不是「一次请求只收 7」，
//     也不是「一次收 100×7」；fixed 模型 7/点 在批量投点上同样成立。
//  2. 267→407 是 +140 ⇒ 每点 14 ⇒ 悟性 28，等于 learnGain(10, 28) = 10×28/2，
//     官服侧第一次给出了「批量投点也按 悟性/2 累计」的独立验证。
func TestLearnBatch10OfficialSample(t *testing.T) {
	oldJing, oldShen, oldModel, oldK := cfg.CostLearnJing, cfg.CostLearnShen, cfg.LearnJingModel, cfg.LearnJingK
	defer func() {
		cfg.CostLearnJing, cfg.CostLearnShen = oldJing, oldShen
		cfg.LearnJingModel, cfg.LearnJingK = oldModel, oldK
	}()
	cfg.CostLearnJing, cfg.CostLearnShen, cfg.LearnJingModel = 7, 0, "fixed"

	jing, shen, _ := learnCost(10, 28, 5)
	if jing != 70 {
		t.Fatalf("投 10 点应扣 70 精（官服 233→163→93），实际 %d", jing)
	}
	if shen != 0 {
		t.Fatalf("官服三次回执期间神不变，扣神应为 0，实际 %d", shen)
	}
	if g := learnGain(10, 28); g != 140 {
		t.Fatalf("悟性 28 投 10 点应得 140 熟练度（官服 267→407），实际 %d", g)
	}
}
