package main

import (
	"os"
	"testing"
)

// 2026-12-04 用户明确要求：按私服魔改方案，消点不扣精/神。
// 这是对官服实测（文档 63：投 1 点扣 7 精）的**有意偏离**，
// 所以钉死仓库自带的 config.ini，防止以后误改回收费把练功卡住。
func TestShippedConfigLearnCostIsZero(t *testing.T) {
	data, err := os.ReadFile("config/config.ini")
	if err != nil {
		t.Fatalf("读取 config/config.ini 失败: %v", err)
	}

	oldJ, oldS, oldM, oldK := cfg.CostLearnJing, cfg.CostLearnShen, cfg.LearnJingModel, cfg.LearnJingK
	defer func() {
		cfg.CostLearnJing, cfg.CostLearnShen = oldJ, oldS
		cfg.LearnJingModel, cfg.LearnJingK = oldM, oldK
	}()

	applyConfig(data)
	if cfg.CostLearnJing != 0 || cfg.CostLearnShen != 0 {
		t.Errorf("随仓库 config.ini 的消点扣精/神 = %d/%d，want 0/0（私服魔改）",
			cfg.CostLearnJing, cfg.CostLearnShen)
	}
	if cfg.LearnJingK != 0 {
		t.Errorf("learn_jing_k = %d，want 0（formula 模型也要免费）", cfg.LearnJingK)
	}
	for _, model := range []string{"fixed", "formula"} {
		cfg.LearnJingModel = model
		j, s, _ := learnCost(10, 26, 5)
		if j != 0 || s != 0 {
			t.Errorf("%s 模型投 10 点扣精/神 = %d/%d，want 0/0", model, j, s)
		}
	}
}
