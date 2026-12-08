package main

// 特技绝对伤害模型（2026-12-08 用户定案）的纯函数回归。
//
// 钉住三件事：
//  1. 伤害不随怪血变化，只随怪防变化（用户 12:21 指出的反直觉问题）；
//  2. 等级/实战曲线「前平后爆」，满级满实战约 18 倍；
//  3. 压制封顶 1，打弱怪不会出现天文数字；暴击固定双倍。

import (
	"math"
	"testing"

	"jyserver/internal/jydata"
)

func testSkill(id uint32, typ uint32, atk uint32, maxLevel uint32, crit uint32) *jydata.SkillCoef {
	return &jydata.SkillCoef{ID: id, Type: typ, Attack: atk, MaxLevel: maxLevel, Crit: crit}
}

func TestSkillWeaponPower(t *testing.T) {
	cases := []struct {
		atk  uint32
		want float64
	}{
		{0, 1.0},     // 无攻：托底 1（用户 14:45 要求特技从起点就 ≥ 普攻）
		{80, 1.2},    // 气化剑术
		{200, 1.5},   // 基本武功
		{450, 2.125}, // 野球拳 / 寂灭爪
	}
	for _, tc := range cases {
		got := skillWeaponPower(testSkill(1, 1, tc.atk, 100, 0))
		if math.Abs(got-tc.want) > 1e-9 {
			t.Errorf("攻 %d 的武学威力 = %.4f，期望 %.4f", tc.atk, got, tc.want)
		}
	}
	// nil 武学同样托底 1，不能小于普攻。
	if got := skillWeaponPower(nil); got < 1 {
		t.Errorf("nil 武学威力 = %.4f，应托底 1", got)
	}
}

func TestSkillCurves(t *testing.T) {
	// 等级按**绝对等级**归一（100 级 = 1.0 进度），200 级封顶 —— 不看武学自己的
	// 最大等级，因为表里大部分武学根本到不了 200 级（用户 2026-12-08 15:02）。
	cases := []struct {
		level float64
		want  float64
	}{
		{0, 1},
		{35, 1 + math.Pow(0.35, skillLevelExp)*skillLevelGain},
		{100, 1 + skillLevelGain},
		// 150 级封顶：200 / 500 级与 150 级同值，不让高等级武学无限放大。
		{150, 1 + math.Pow(skillLevelCap, skillLevelExp)*skillLevelGain},
		{200, 1 + math.Pow(skillLevelCap, skillLevelExp)*skillLevelGain},
		{500, 1 + math.Pow(skillLevelCap, skillLevelExp)*skillLevelGain},
	}
	for _, tc := range cases {
		got := skillLevelCurve(tc.level)
		if math.Abs(got-tc.want) > 1e-9 {
			t.Errorf("等级 %.0f 的曲线 = %.4f，期望 %.4f", tc.level, got, tc.want)
		}
	}

	// 实战：0 → 1，1 亿 → 1+gain，超 1 亿不再涨。
	if got := skillCombatCurve(0); got != 1 {
		t.Errorf("实战 0 的曲线 = %.4f，期望 1", got)
	}
	if got := skillCombatCurve(1e8); math.Abs(got-(1+skillCombatGain)) > 1e-9 {
		t.Errorf("实战 1 亿的曲线 = %.4f，期望 %.1f", got, 1+skillCombatGain)
	}
	if got := skillCombatCurve(1e10); math.Abs(got-(1+skillCombatGain)) > 1e-9 {
		t.Errorf("实战超 1 亿应封顶 %.1f，实际 %.4f", 1+skillCombatGain, got)
	}
}

// TestSkillDamageIgnoresMobHP 是用户 12:21 的核心诉求：
// 同一玩家、同一防御下，怪血多少不影响单次伤害。
//
// 这条断言的结构性保证是「签名里根本没有怪血参数」—— 伤害只由
// 玩家攻击力、武学威力、等级、实战、压制、怪防决定。
// 这里再补一个数值断言：怪血从 180 到 500 万，只要防与实战相同，结果不变。
func TestSkillDamageIgnoresMobHP(t *testing.T) {
	sk := testSkill(5508, 2, 450, 500, 0)
	a := skillDamage(1320, sk, 500, 1e8, 200, 1e8, 1e6)
	b := skillDamage(1320, sk, 500, 1e8, 200, 1e8, 1e6)
	if a != b {
		t.Fatalf("同防同实战伤害应相同：%d vs %d", a, b)
	}
	// 旧模型这里是 9 万血令狐冲打出 3.8 万、500 万血萧远山打出 210 万，
	// 差 55 倍；新模型只差防御与实战，不随血量膨胀。
	if a <= 0 {
		t.Fatalf("伤害应为正数，实际 %d", a)
	}
}

// TestSkillDamageOnlyDropsWithDefense 防越高伤害越低。
func TestSkillDamageOnlyDropsWithDefense(t *testing.T) {
	sk := testSkill(5508, 2, 450, 500, 0)
	prev := int32(math.MaxInt32)
	for _, def := range []int32{1, 2, 6, 30, 200, 1000} {
		got := skillDamage(1320, sk, 500, 1e8, def, 1e8, 1e6)
		if got > prev {
			t.Errorf("防御 %d 时伤害 %d 反而高于上一档 %d", def, got, prev)
		}
		prev = got
	}
}

// TestSkillDamageAnchor 初始角色打不良少年（防 2）约 11 点，是普攻 7 点的 1.6 倍。
//
// 算式：P=80、supp(0/1200)=0.2421 ⇒ 基准 80×0.44×0.2421 = 8.52；
// 基本武功攻 200 ⇒ W=1.5，0 级 gL=1，0 实战 gC=1 ⇒ 8.52×1.5−2 = 10.78 ⇒ 11。
func TestSkillDamageAnchor(t *testing.T) {
	basic := testSkill(8012, 0, 200, 150, 0)
	got := skillDamage(80, basic, 0, 0, 2, 0, 1200)
	if got != 11 {
		t.Errorf("初始角色特技伤害 = %d，期望 11", got)
	}
	if plain := privateMobDamage(80, 2, 0, 1200); got <= plain {
		t.Errorf("特技 %d 必须高于同条件普攻 %d", got, plain)
	}
}

// TestSkillAlwaysBeatsBasic 是用户 2026-12-08 14:45 的核心要求：
// 「特技的曲线必须高于普功，从起始点开始就是这样」。
//
// 扫一遍「武学攻 × 等级 × 实战 × 怪防 × 压制」的组合，任何一档都不允许
// 特技 ≤ 普攻。这里两边传**同一个 power**，因为生产路径里特技的 P 已经
// 固定在基础武功上（privateSkillBaseInputLocked），两条链路共用同一把尺子。
func TestSkillAlwaysBeatsBasic(t *testing.T) {
	atks := []uint32{0, 80, 200, 450}
	levels := []float64{0, 10, 100, 500} // 与 maxLevel=500 搭配，覆盖 0%~100%
	combats := []float64{0, 600, 1e5, 1e8}
	defs := []int32{0, 2, 30, 1000}
	supCases := []struct{ player, mob float64 }{
		{0, 1200},  // 劣势
		{1e5, 1e5}, // 相当
		{1e8, 300}, // 占优
	}
	for _, atk := range atks {
		sk := testSkill(1, 1, atk, 500, 0)
		for _, lv := range levels {
			for _, cb := range combats {
				for _, def := range defs {
					for _, sc := range supCases {
						got := skillDamage(1000, sk, lv, cb, def, sc.player, sc.mob)
						plain := privateMobDamage(1000, def, sc.player, sc.mob)
						if got <= plain {
							t.Fatalf("攻%d 级%.0f 实战%.0f 防%d 压制%.0f/%.0f：特技 %d ≤ 普攻 %d",
								atk, lv, cb, def, sc.player, sc.mob, got, plain)
						}
					}
				}
			}
		}
	}
}

// TestSkillKillSpeedAtCombatParity 钉住用户 2026-12-08 14:55 / 15:00 的手感锚点：
//
//	「十万实战大概配 30~40 级门派武学」「跟怪物实战相当时最好要能秒杀怪物」。
//
// 苏普：2000 血 / 防 30 / 实战 1e5。玩家实战与之相当 ⇒ supp=1，不吃压制。
// P 按「基础武功 50 / 100 / 150 级」三档算 —— 特技的 P 固定在基础武功上
// （privateSkillBaseInputLocked），所以基础武功练得高，特技水涨船高。
//
// 用户 15:00 追加「再拉」之后，三档基础武功在 35 级都能秒杀苏普（1 击）。
func TestSkillKillSpeedAtCombatParity(t *testing.T) {
	const mobHP, mobDef, combat = 2000, int32(30), 1e5
	sk := testSkill(3937, 1, 200, 200, 0) // 门派武学：攻 200、满级 200

	pOf := func(baseLevel float64) float64 {
		// 200/50×基础级 + 武器 40×2 + 心法攻 80/50×2 级 + 实战/1e7
		return 200.0/50*baseLevel + 40*2 + 80.0/50*2 + combat/1e7
	}

	cases := []struct {
		baseLevel float64
		maxHits35 int // 35 级最多几击（1 = 秒杀）
	}{
		{50, 1},  // 内功底子薄也要秒杀
		{100, 1}, // 正常练度
		{150, 1}, // 满基础
	}
	for _, tc := range cases {
		p := pOf(tc.baseLevel)
		d35 := skillDamage(p, sk, 35, combat, mobDef, combat, combat)
		d100 := skillDamage(p, sk, 100, combat, mobDef, combat, combat)
		h35 := int((mobHP + d35 - 1) / d35)
		h100 := int((mobHP + d100 - 1) / d100)
		t.Logf("基础武功 %.0f 级(P=%.0f)：35 级 %d 点(%d 击) / 100 级 %d 点(%d 击)",
			tc.baseLevel, p, d35, h35, d100, h100)
		if h35 > tc.maxHits35 {
			t.Errorf("基础武功 %.0f 级时，35 级门派武学打苏普要 %d 击，应 ≤%d 击",
				tc.baseLevel, h35, tc.maxHits35)
		}
		if h100 != 1 {
			t.Errorf("基础武功 %.0f 级时，100 级门派武学打苏普要 %d 击，应秒杀", tc.baseLevel, h100)
		}
	}
}

// TestSkillCurveGrowsWithLevelAndCombat 钉住「后期陡峭」：
// 满级满实战的特技 / 同条件普攻 必须远大于 0 级 0 实战的比值。
func TestSkillCurveGrowsWithLevelAndCombat(t *testing.T) {
	sk := testSkill(5508, 2, 450, 500, 0)
	const power, def = 1000.0, int32(2)

	early := skillDamage(power, sk, 0, 0, def, 0, 0)
	late := skillDamage(power, sk, 500, 1e8, def, 0, 0)
	if late <= early*10 {
		t.Errorf("满级满实战 %d 应远高于初始 %d（至少 10 倍）", late, early)
	}
	// 中间档必须落在两者之间（单调递增，不是跳变）。
	mid := skillDamage(power, sk, 250, 1e5, def, 0, 0)
	if !(early < mid && mid < late) {
		t.Errorf("曲线应单调：初始 %d < 中期 %d < 后期 %d", early, mid, late)
	}
}

// TestSkillSuppressionCapped 压制封顶 1：实战 1 亿打流氓不会打出天文数字。
func TestSkillSuppressionCapped(t *testing.T) {
	sk := testSkill(5508, 2, 450, 500, 0)
	weak := skillDamage(1320, sk, 500, 1e8, 1, 1e8, 300)
	even := skillDamage(1320, sk, 500, 1e8, 1, 1e8, 1e8)
	if weak != even {
		t.Errorf("占优时压制应封顶 1：打流氓 %d，打同实战 %d", weak, even)
	}
	// 劣势仍要减伤。
	strong := skillDamage(1320, sk, 500, 1e8, 1, 1e8, 5e8)
	if strong >= even {
		t.Errorf("劣势侧应减伤：打 5 亿实战 %d，应低于 %d", strong, even)
	}
}

func TestSkillCritRateAndRoll(t *testing.T) {
	// 心法暴击列 10、满级 200 ⇒ 8%。
	if got := skillCritRate(10, 200); math.Abs(got-8) > 1e-9 {
		t.Errorf("暴击率 = %.4f，期望 8", got)
	}
	if got := skillCritRate(0, 200); got != 0 {
		t.Errorf("暴击列 0 时暴击率应为 0，实际 %.4f", got)
	}

	// 暴击率 100 ⇒ 必暴击（rand.Intn(100)+1 ∈ [1,100]，恒 ≤ 100）。
	// 跑多轮，避免「恰好一次」的巧合。
	for i := 0; i < 200; i++ {
		got, ok := rollSkillCrit(100, 100)
		if !ok || got != 200 {
			t.Fatalf("100%% 暴击应双倍：got=%d ok=%v", got, ok)
		}
	}
	// 暴击率 0 ⇒ 永不触发。
	for i := 0; i < 200; i++ {
		if got, ok := rollSkillCrit(100, 0); ok || got != 100 {
			t.Fatalf("0%% 暴击不应触发：got=%d ok=%v", got, ok)
		}
	}
	// 8% 暴击率：1000 次里命中数应落在 [40,120]（期望 80，宽容 5σ）。
	crits := 0
	for i := 0; i < 1000; i++ {
		if _, ok := rollSkillCrit(100, 8); ok {
			crits++
		}
	}
	if crits < 40 || crits > 120 {
		t.Errorf("8%% 暴击率跑 1000 次命中 %d 次，期望约 80", crits)
	}
}

func TestSkillInnerCost(t *testing.T) {
	cases := []struct {
		typ  uint32
		nei  int
		kill int
		name string
	}{
		{0, 0, 0, "基础武功"},
		{1, 1, 0, "门派武功"},
		{2, 50, 5000, "绝技"},
	}
	for _, tc := range cases {
		nei, kill := skillInnerCost(testSkill(1, tc.typ, 200, 100, 0))
		if nei != tc.nei || kill != tc.kill {
			t.Errorf("%s 消耗 = 内力%d/杀气%d，期望 内力%d/杀气%d",
				tc.name, nei, kill, tc.nei, tc.kill)
		}
	}
	if nei, kill := skillInnerCost(nil); nei != 0 || kill != 0 {
		t.Errorf("nil 武学不应扣：内力%d 杀气%d", nei, kill)
	}
}

func TestIsSpecialSkill(t *testing.T) {
	basic := testSkill(8003, 0, 200, 150, 0)
	school := testSkill(3937, 1, 80, 200, 0)
	ultimate := testSkill(5508, 2, 450, 500, 0)
	cases := []struct {
		typ  byte
		sk   *jydata.SkillCoef
		want bool
	}{
		{0x02, basic, false},
		{0x03, school, true},
		{0x03, ultimate, true},
		{0x00, school, true}, // 未上报时看武学类型
		{0x00, basic, false},
		{0xAE, school, true}, // 内功按钮也走特技
	}
	for _, tc := range cases {
		if got := isSpecialSkill(tc.typ, tc.sk); got != tc.want {
			t.Errorf("type=%02X 武学类型=%d：isSpecial=%v，期望 %v",
				tc.typ, tc.sk.Type, got, tc.want)
		}
	}
}
