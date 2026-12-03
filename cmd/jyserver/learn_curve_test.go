package main

import (
	"os"
	"path/filepath"
	"testing"
)

// === 官服消点阈值的实测覆盖表（逆向分析 66）===
//
// 两个官服样本给出两组互不相容的阈值：
//   3921 蒋家心法（系数 1）need(3/4/5) = 35/64/107  ← 二次曲线，二阶差分恒 14
//   8006 基本內功（系数 5）need(7)      = 415       ← 立方式给 2560、曲线×5 给 1175，都对不上
// 所以阈值改成「实测点走表、未测点走公式」，这里把两条样本都钉成回归测试。

func withNeedTable(t *testing.T, on bool) {
	t.Helper()
	oldOn, oldPct := cfg.NeedTableOn, cfg.LearnNeedPct
	cfg.NeedTableOn, cfg.LearnNeedPct = on, 100
	t.Cleanup(func() {
		cfg.NeedTableOn, cfg.LearnNeedPct = oldOn, oldPct
		setNeeds(nil) // 别把表泄漏给别的测试
	})
}

// TestNeedTableLoadsRealCSV 读真实的 data/升级阈值.csv，确认四个实测点都在、值没写错。
func TestNeedTableLoadsRealCSV(t *testing.T) {
	rows, err := loadNeedTable(filepath.Join("data", needCSVName))
	if err != nil {
		t.Fatalf("读 %s 失败: %v", needCSVName, err)
	}
	setNeeds(rows)
	withNeedTable(t, true)

	want := map[needKey]int{
		{3921, 3}: 35, {3921, 4}: 64, {3921, 5}: 107, {8006, 7}: 415,
	}
	for k, v := range want {
		got, ok := needOverride(k.skill, k.level)
		if !ok {
			t.Fatalf("表里应有 武功 %d 等级 %d 的实测阈值", k.skill, k.level)
		}
		if got != v {
			t.Fatalf("武功 %d 等级 %d 阈值 = %d，应为 %d", k.skill, k.level, got, v)
		}
	}
	// 未测到的等级必须回落公式，不能被表污染。
	if got := skillNeedExpFor(3921, 6, 1); got != 343 { // 7³×1
		t.Fatalf("3921 等级 6 未实测，应回落公式 343，实际 %d", got)
	}
}

// TestLearnReplay3921Official 把 2026-12-02 21:39:54–21:40:05 那 16 次投 1 点逐点回放，
// 必须逐行复现官服回执（等级/熟练度）。起点取窗口内第一帧：3 级 / 熟练度 6。
func TestLearnReplay3921Official(t *testing.T) {
	rows, err := loadNeedTable(filepath.Join("data", needCSVName))
	if err != nil {
		t.Fatalf("读 %s 失败: %v", needCSVName, err)
	}
	setNeeds(rows)
	withNeedTable(t, true)

	// #1 之后还有 15 次投点，官服回执逐帧如下（文档 66 §1）。
	want := []struct{ level, prof int }{
		{3, 20}, {3, 34}, // #2 #3
		{4, 13}, {4, 27}, {4, 41}, {4, 55}, // #4–#7  ★3→4 阈值 35
		{5, 5}, {5, 19}, {5, 33}, {5, 47}, {5, 61}, {5, 75}, {5, 89}, {5, 103}, // #8–#15 ★4→5 阈值 64
		{6, 10}, // #16 ★5→6 阈值 107
	}

	level, prof := 3, 6
	for i, w := range want {
		level, prof = applyLearnExpFor(level, prof, learnGain(1, 28), 200, 1, 3921)
		if level != w.level || prof != w.prof {
			t.Fatalf("第 %d 步回放得 %d 级/%d 熟练度，官服是 %d 级/%d（差 %d 熟练度）",
				i+2, level, prof, w.level, w.prof, prof-w.prof)
		}
	}
}

// TestLearnNeed8006WithTable 文档 65 的样本：7 级 407 → 投 10 点（悟性 28，+140）→ 8 级 132。
func TestLearnNeed8006WithTable(t *testing.T) {
	rows, err := loadNeedTable(filepath.Join("data", needCSVName))
	if err != nil {
		t.Fatalf("读 %s 失败: %v", needCSVName, err)
	}
	setNeeds(rows)
	withNeedTable(t, true)

	if got := skillNeedExpFor(8006, 7, 5); got != 415 {
		t.Fatalf("8006 等级 7 阈值应为实测 415，实际 %d", got)
	}
	level, prof := applyLearnExpFor(7, 407, learnGain(10, 28), 140, 5, 8006)
	if level != 8 || prof != 132 {
		t.Fatalf("应为 8 级/132（官服），实际 %d 级/%d", level, prof)
	}
}

// TestNeedTableOffUsesFormula 关掉开关必须完全回到文档 46 的公式（A/B 对照的基线）。
func TestNeedTableOffUsesFormula(t *testing.T) {
	rows, err := loadNeedTable(filepath.Join("data", needCSVName))
	if err != nil {
		t.Fatalf("读 %s 失败: %v", needCSVName, err)
	}
	setNeeds(rows)
	withNeedTable(t, false)

	if got := skillNeedExpFor(3921, 3, 1); got != 64 { // 4³×1
		t.Fatalf("need_table=off 时 3921 等级 3 应是公式值 64，实际 %d", got)
	}
	if got := skillNeedExpFor(8006, 7, 5); got != 2560 { // 8³×5
		t.Fatalf("need_table=off 时 8006 等级 7 应是公式值 2560，实际 %d", got)
	}
}

// TestNeedTableBadLinesSkipped 表里写坏的行要跳过，不能整表失效。
func TestNeedTableBadLinesSkipped(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, needCSVName)
	body := "//武功ID,等级,熟练度,来源\n" +
		"3921,3,35,ok\n" +
		"3921,,,\n" + // 缺列
		"abc,3,10,x\n" + // 武功不是数字
		"3921,4,,y\n" + // 缺熟练度
		"8006,7,415,ok\n"
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatalf("写临时表失败: %v", err)
	}
	rows, err := loadNeedTable(path)
	if err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	if len(rows) != 2 {
		t.Fatalf("应只剩 2 行有效，实际 %d 行: %+v", len(rows), rows)
	}

	// 文件不存在不算错（没抓样本时就是这种情况）。
	rows, err = loadNeedTable(filepath.Join(dir, "不存在.csv"))
	if err != nil || rows != nil {
		t.Fatalf("文件缺失应返回 (nil, nil)，实际 (%v, %v)", rows, err)
	}
}
