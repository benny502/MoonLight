package main

// 配置解析单测：私服 config.ini 是 GBK，键名是中文，必须两种都能认。

import (
	"testing"
)

// TestApplyConfigDefaults 空配置不应改动任何默认值。
func TestApplyConfigDefaults(t *testing.T) {
	old := cfg
	defer func() { cfg = old }()

	cfg = defaultServerConfig()
	applyConfig([]byte("; 空文件\n# 注释\n"))
	if cfg.HitMultiplier != 10 || cfg.AutoPickup || cfg.GateRatio != 0.05 {
		t.Fatalf("默认值被改动：%+v", cfg)
	}
}

// TestApplyConfigGBKKey 私服原始写法（GBK 键名 + [ServerSet] 段）。
func TestApplyConfigGBKKey(t *testing.T) {
	old := cfg
	defer func() { cfg = old }()
	cfg = defaultServerConfig()

	// "打点倍数" 的 GBK 字节
	gbk := []byte{0xB4, 0xF2, 0xB5, 0xE3, 0xB1, 0xB6, 0xCA, 0xFD}
	line := append([]byte("[ServerSet]\n"), gbk...)
	line = append(line, "=25\n"...)
	applyConfig(line)

	if cfg.HitMultiplier != 25 {
		t.Fatalf("打点倍数 = %d，want 25", cfg.HitMultiplier)
	}
}

// TestApplyConfigASCIISections 本工程自己的写法。
func TestApplyConfigASCIISections(t *testing.T) {
	old := cfg
	defer func() { cfg = old }()
	cfg = defaultServerConfig()

	applyConfig([]byte(`
[serverset]
hit_multiplier=3
gate_ratio=0.25

[autopickup]
enabled=1
silent=yes
filter_mode=black
filter_items=44263, 44308;44500
`))
	if cfg.HitMultiplier != 3 {
		t.Errorf("hit_multiplier = %d，want 3", cfg.HitMultiplier)
	}
	if cfg.GateRatio != 0.25 {
		t.Errorf("gate_ratio = %v，want 0.25", cfg.GateRatio)
	}
	if !cfg.AutoPickup || !cfg.PickupSilent {
		t.Errorf("autopickup 开关未生效：%+v", cfg)
	}
	if cfg.PickupMode != pickupBlack {
		t.Errorf("filter_mode = %v，want 黑名单", cfg.PickupMode)
	}
	if len(cfg.PickupItems) != 3 || !cfg.PickupItems[44263] || !cfg.PickupItems[44500] {
		t.Errorf("filter_items 解析错误：%v", cfg.PickupItems)
	}
}

// TestApplyConfigBadValues 非法值应被忽略，不能把默认值改坏。
func TestApplyConfigBadValues(t *testing.T) {
	old := cfg
	defer func() { cfg = old }()
	cfg = defaultServerConfig()

	applyConfig([]byte(`
hit_multiplier=abc
hit_multiplier=0
gate_ratio=-1
filter_items=abc,def
`))
	if cfg.HitMultiplier != 10 {
		t.Errorf("非法倍数不该覆盖默认值，got %d", cfg.HitMultiplier)
	}
	if cfg.GateRatio != 0.05 {
		t.Errorf("负门槛不该覆盖默认值，got %v", cfg.GateRatio)
	}
	if len(cfg.PickupItems) != 0 {
		t.Errorf("非数字物品应被丢弃，got %v", cfg.PickupItems)
	}
}

// TestParseItemSet 分隔符兼容。
func TestParseItemSet(t *testing.T) {
	got := parseItemSet("1,2 3|4;5,,6")
	for _, id := range []uint32{1, 2, 3, 4, 5, 6} {
		if !got[id] {
			t.Errorf("缺少 %d：%v", id, got)
		}
	}
	if len(got) != 6 {
		t.Errorf("元素数 = %d，want 6", len(got))
	}
}

// TestTruthy 布尔写法。
func TestTruthy(t *testing.T) {
	for _, s := range []string{"1", "true", "YES", "on", "启用"} {
		if !truthy(s) {
			t.Errorf("%q 应判为真", s)
		}
	}
	for _, s := range []string{"0", "false", "no", "", "关"} {
		if truthy(s) {
			t.Errorf("%q 应判为假", s)
		}
	}
}
