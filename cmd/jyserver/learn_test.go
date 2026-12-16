package main

import (
	"testing"

	"jyserver/internal/jyevents"
	"jyserver/internal/jyproto"
)

// 本文件的样本钉死文档 46 的原始立方公式，不随 config.ini 的曲线缩放漂移。
func withLegacyLearnCurve(t *testing.T) {
	t.Helper()
	oldOn, oldPct := cfg.NeedTableOn, cfg.LearnNeedPct
	cfg.NeedTableOn, cfg.LearnNeedPct = false, 100
	t.Cleanup(func() { cfg.NeedTableOn, cfg.LearnNeedPct = oldOn, oldPct })
}

// 消点模型单测：三条真机样本必须逐项对上，否则说明公式又被改坏了。

// 官服 learn6：基本内功 8006（系数 5）投 1 点，悟性 18 → 熟练度 9，等级 2 不变。
func TestApplyLearnExpOfficialSample(t *testing.T) {
	withLegacyLearnCurve(t)
	gain := learnGain(1, 18)
	if gain != 9 {
		t.Fatalf("投 1 点、悟性 18 应得 9 点熟练度，实际 %d", gain)
	}
	lv, left := applyLearnExp(2, 0, gain, 100, 5)
	if lv != 2 || left != 9 {
		t.Fatalf("等级/熟练度 = %d/%d，应为 2/9（need(2)=%d 远大于 9）", lv, left, skillNeedExp(2, 5))
	}
	if need := skillNeedExp(2, 5); need != 135 {
		t.Fatalf("need(2, 系数5) = %d，应为 3³×5 = 135", need)
	}
}

// D0 私服：少林长拳 1006（系数 1.5）悟性 26，投 4 次各 1 点 → 熟练度 52、等级 3 不变。
func TestApplyLearnExpD0LongFist(t *testing.T) {
	withLegacyLearnCurve(t)
	exp, lv := 0, 3
	for i := 0; i < 4; i++ {
		lv, exp = applyLearnExp(lv, exp, learnGain(1, 26), 200, 1.5)
	}
	if lv != 3 || exp != 52 {
		t.Fatalf("等级/熟练度 = %d/%d，应为 3/52（need(3)=%d）", lv, exp, skillNeedExp(3, 1.5))
	}
	if need := skillNeedExp(3, 1.5); need != 96 {
		t.Fatalf("need(3, 系数1.5) = %d，应为 4³×1.5 = 96", need)
	}
}

// D0 私服：少林身法 1003（系数 1）39 级 34332 熟练度，仍不够 40³=64000。
// 这条同时排除「need 线性增长」：线性的话 34332 早就连升几十级了。
func TestApplyLearnExpD0Dodge(t *testing.T) {
	withLegacyLearnCurve(t)
	need := skillNeedExp(39, 1)
	if need != 64000 {
		t.Fatalf("need(39, 系数1) = %d，应为 40³ = 64000", need)
	}
	lv, left := applyLearnExp(39, 34332, learnGain(1, 26), 200, 1)
	if lv != 39 {
		t.Fatalf("34332+13 不该升到 40 级，实际 %d 级", lv)
	}
	if left != 34345 {
		t.Fatalf("剩余熟练度 = %d，应为 34345", left)
	}
	if linear := (39 + 1) * 3 * 1; linear >= 34332 {
		t.Fatalf("线性阈值 %d 与实测 34332 矛盾，公式应为立方", linear)
	}
}

// 逐级扣减：1 级带 1000 熟练度，按系数 1 应该连升到 7 级、剩 217。
func TestApplyLearnExpMultiLevel(t *testing.T) {
	withLegacyLearnCurve(t)
	lv, left := applyLearnExp(1, 0, 1000, 0, 1)
	if lv != 7 || left != 217 {
		t.Fatalf("等级/剩余 = %d/%d，应为 7/217", lv, left)
	}
}

// 到达师傅上限就停，多余熟练度留在本级。
func TestApplyLearnExpStopsAtLimit(t *testing.T) {
	withLegacyLearnCurve(t)
	lv, left := applyLearnExp(1, 0, 1000, 3, 1)
	if lv != 3 || left != 965 {
		t.Fatalf("等级/剩余 = %d/%d，应为 3/965（上限 3 级）", lv, left)
	}
}

// 新学的武功（0 级）不能白送一级：0→1 与 1→2 同价。
func TestApplyLearnExpFromZero(t *testing.T) {
	withLegacyLearnCurve(t)
	if skillNeedExp(0, 1) != skillNeedExp(1, 1) {
		t.Fatalf("need(0) = %d 应等于 need(1) = %d", skillNeedExp(0, 1), skillNeedExp(1, 1))
	}
	lv, left := applyLearnExp(0, 0, 7, 100, 1)
	if lv != 0 || left != 7 {
		t.Fatalf("7 点熟练度不够 8，应停在 0 级存 7，实际 %d/%d", lv, left)
	}
	lv, left = applyLearnExp(0, 0, 8, 100, 1)
	if lv != 1 || left != 0 {
		t.Fatalf("8 点熟练度刚好升 1 级，实际 %d/%d", lv, left)
	}
}

// 系数缺失/为 0 时按 1 处理，不能变成「永远不升级」。
func TestSkillNeedExpFallbackCoef(t *testing.T) {
	withLegacyLearnCurve(t)
	if got := skillNeedExp(5, 0); got != 216 {
		t.Fatalf("系数 0 应回落到 1，need(5) = %d，应为 216", got)
	}
}

func TestLearnGain(t *testing.T) {
	cases := []struct{ pts, wis, want int }{
		{1, 18, 9}, {1, 26, 13}, {2, 26, 26}, {0, 26, 0}, {3, 25, 37},
		// 2026-12-09：悟性低于 2 一律按 2 算（2/2 = 每点 1 熟练度），
		// 既不能倒扣，也不能因为 /2 取整变成「投点白投」。
		{1, 2, 1}, {1, 1, 1}, {1, 0, 1}, {1, -1, 1}, {1, -15, 1}, {10, -24, 10},
	}
	for _, c := range cases {
		if got := learnGain(c.pts, c.wis); got != c.want {
			t.Fatalf("learnGain(%d,%d) = %d，应为 %d", c.pts, c.wis, got, c.want)
		}
	}
}

// TestWisdomKeepsNonPositiveStoredValue 回归：账本里的 0 / 负悟性是真值，
// 不能被当成「字段缺失」回退到 0x1E 模板 26。
// 多件减悟性装备可以把账本打到 -15（面板夹到 0，账本保留真值以便脱下还原），
// 若这里回退成 26，投点会照常 +13 熟练度 —— 比倒扣还离谱。
func TestWisdomKeepsNonPositiveStoredValue(t *testing.T) {
	c := &Conn{evState: jyevents.NewState()}
	c.evState.Attrs["悟性"] = -15
	if got := c.wisdom(); got != -15 {
		t.Fatalf("账本悟性 -15，wisdom() = %d（不能被模板 26 覆盖）", got)
	}
	if got := learnGain(1, c.wisdom()); got != 1 {
		t.Fatalf("悟性 -15 按 2 兜底投 1 点熟练度 = %d，期望 1", got)
	}

	c.evState.Attrs["悟性"] = 0
	if got := c.wisdom(); got != 0 {
		t.Fatalf("账本悟性 0，wisdom() = %d，期望 0（不应回退模板）", got)
	}

	// 键不存在才走模板兜底，保持老号/测试 Conn 的行为不变。
	delete(c.evState.Attrs, "悟性")
	if got := c.wisdom(); got != 26 {
		t.Fatalf("悟性键缺失应回退 0x1E 模板 26，实际 %d", got)
	}
}

// 悟性从 0x1E 模板属性区读：新布局 0x240 起 7 个 u8（臂力 胆识 悟性 富源 定力 机敏 根骨）。
// 模板换版时这条会先炸，避免悄悄变成「悟性 20」导致熟练度算错。
func TestWisdomFromTemplate(t *testing.T) {
	raw := jyproto.CharTemplateNew()
	if len(raw) <= 0x242 {
		t.Fatalf("0x1E 模板只有 %d 字节，读不到属性区", len(raw))
	}
	got := raw[0x240:0x247]
	want := []byte{17, 24, 26, 19, 19, 20, 20}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("属性区 = %v，应为 %v", got, want)
		}
	}
	if w := int(raw[0x242]); w != 26 {
		t.Fatalf("模板悟性 = %d，应为 26", w)
	}
}
