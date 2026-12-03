package main

import "testing"

// === 官服升级阈值与文档 46 立方公式的差异（2026-12-02 21:25，文档 65）===
//
// 官服 8006 基本内功：7 级熟练度 407 → 投 10 点（悟性 28 ⇒ +140）→ 8 级熟练度 132。
// 一次性结算 407+140 = 547，扣掉阈值 **415** 得 132；逐点推也一样
// （第一点 421 → 余 6，再吃 9 点 = 132）—— 两种顺序在这组数据上不可区分，
// 但都能反推出同一个阈值 415。
//
// 关键分歧：文档 46 的立方式给 8³×5 = **2560**（6.17 倍），官服实测 415。
// 单点样本不足以改曲线形状，所以只加缩放 learn_need_pct（默认 100 = 原式不动）。
func TestLearnNeedAnomalyOfficial7to8(t *testing.T) {
	oldPct := cfg.LearnNeedPct
	defer func() { cfg.LearnNeedPct = oldPct }()

	// ① 原式（pct=100）：官服那个 140 点熟练度根本升不了级 —— 这就是当前 Go 服的行为。
	cfg.LearnNeedPct = 100
	if need := skillNeedExp(7, 5); need != 2560 {
		t.Fatalf("pct=100 时 need(7, 系数5) 应为 2560，实际 %d", need)
	}
	lv, exp := applyLearnExp(7, 407, 140, 140, 5)
	if lv != 7 || exp != 547 {
		t.Fatalf("pct=100 应为 7 级/547（与官服 8 级/132 不符），实际 %d/%d", lv, exp)
	}

	// ② pct=16：阈值 409 < 415，能升到 8 级，余 138（官服 132，差 6 —— 整数百分比只能
	//    逼近，官服真实阈值 415 对应 16.21%）。
	cfg.LearnNeedPct = 16
	if need := skillNeedExp(7, 5); need != 409 {
		t.Fatalf("pct=16 时 need(7, 系数5) 应为 409，实际 %d", need)
	}
	lv, exp = applyLearnExp(7, 407, 140, 140, 5)
	if lv != 8 {
		t.Fatalf("pct=16 应升到 8 级（官服 8 级），实际 %d 级", lv)
	}
	if exp != 138 {
		t.Fatalf("pct=16 余熟练度应为 138（官服 132），实际 %d", exp)
	}
}

// TestNeedScaleDefaultsToOriginal 钉死「不改配置 = 老行为」，避免这次加缩放把
// 文档 46 的三个历史样本（8/27/64000 那一组）一起改掉。
func TestNeedScaleDefaultsToOriginal(t *testing.T) {
	oldPct := cfg.LearnNeedPct
	defer func() { cfg.LearnNeedPct = oldPct }()
	cfg.LearnNeedPct = 0 // 缺配置 / 非法值都必须等于原式

	if got := skillNeedExp(2, 1); got != 27 { // 3³×1
		t.Fatalf("need(2, 1) = %d，应为 27（文档 46 样本）", got)
	}
	if got := skillNeedExp(2, 5); got != 135 { // 3³×5，官服 8006 投 1 点样本
		t.Fatalf("need(2, 5) = %d，应为 135", got)
	}
	if got := skillNeedExp(39, 1); got != 64000 { // 40³×1，D0 私服少林身法样本
		t.Fatalf("need(39, 1) = %d，应为 64000", got)
	}
}
