package main

// 自研「实战压制」伤害模型（2026-12-07 晚定案）的纯函数回归。
//
// 本文件验证四件事：
//  1. 输入装配层（privateAttackPower / privateDefensePower）仍忠实保留私服原式四项；
//  2. 压制曲线 supp(R)：占优 √R、劣势 R² 并托到 suppFloor，攻防只做有限修正；
//  3. 官服标定锚点：初始账号打不良少年（300 血 / 防 2）≈ 7 点；
//  4. 基准档（实战相当、怪防 0）正好 10 击，越级被秒/越级秒怪都成立。
//
// 证据级别 L0（工程自研），不是官服真帧确证，故不写进 docs/战斗机制.md。
// 唯一的 L2 依据是「初始账号打不良少年 ≈ 7 点」这条官服实测。

import (
	"math"
	"math/rand"
	"testing"
)

func TestPrivateAttackPower(t *testing.T) {
	// 输入装配层未改：武功攻/50×级数 + 武器强度×2 + 心法攻/50×级数 + 实战/1e7
	in := privateAtkInput{
		SkillAtk: 200, SkillLevel: 10,
		WeaponStr: 40, HeartAtk: 176, HeartLevel: 5, Combat: 600,
	}
	got := privateAttackPower(in)
	want := 200.0/50*10 + 40*2 + 176.0/50*5 + 600.0/1e7
	if diff := got - want; diff > 1e-9 || diff < -1e-9 {
		t.Errorf("人物攻击力 = %.6f，原式 %.6f", got, want)
	}
	in.Rage, in.InnerElixir = true, 100
	got = privateAttackPower(in)
	want = want * 1.2 * (1 + 100.0/1000)
	if diff := got - want; diff > 1e-9 || diff < -1e-9 {
		t.Errorf("狂+内丹后攻击力 = %.6f，原式 %.6f", got, want)
	}
}

// TestOfficialDamageAnchor 钉住官服实测标定：初始账号打不良少年 ≈ 7 点伤害。
//
// 官服实测（用户 2026-12-07 23:42 提供）：初始账号对不良少年（HP 300 / 防 2）约 7 点。
// 本服当前角色攻击力 83.2（武器 40×2 + 心法 80/50×2 + 武功 200/50×0），
// eff = 83.2/(83.2+2) = 0.9765，supp = suppFloor = 0.25（实战 0 vs 1200 落在劣势托底区）
// ⇒ 300/10 × 0.25 × 0.9765 = 7.32 ⇒ 7 点 / 43 击。
// 攻击力在小范围内浮动不该改变这个数（初始装备差别），所以三个 P 都要求 7。
func TestOfficialDamageAnchor(t *testing.T) {
	const mobHP, mobDef = 300, 2
	for _, power := range []float64{80, 83.2, 87.2} {
		if got := privateMobDamage(power, mobDef, mobHP, 0, 1200); got != 7 {
			t.Errorf("P=%.1f 打不良少年每击 = %d，官服实测应为 7", power, got)
		}
	}
}

func TestCombatSuppression(t *testing.T) {
	// 占优 √R；劣势 R^suppExpDown（2026-12-07 23:55 用户定案，替换原 R²）。
	// 注意 R 带 +1 平滑：R=(own+1)/(foe+1)，期望值按此解析式算。
	down := func(r float64) float64 { return math.Pow(r, suppExpDown) }
	cases := []struct{ own, foe, want float64 }{
		{100, 100, 1},
		{200, 100, math.Sqrt(201.0 / 101)},   // 2 倍实战 → ×1.41
		{1000, 100, math.Sqrt(1001.0 / 101)}, // 10 倍实战 → ×3.15
		{100, 200, down(101.0 / 201)},        // 一半实战 → ×0.87
		{100, 1000, down(101.0 / 1001)},      // 差 10 倍 → ×0.63
		{0, 1200, down(1.0 / 1201)},          // 实战 0 打不良少年 → ×0.242
	}
	for _, tc := range cases {
		got := combatSuppression(tc.own, tc.foe)
		if math.Abs(got-tc.want) > 1e-9 {
			t.Errorf("supp(%.0f/%.0f) = %.6f，期望 %.6f", tc.own, tc.foe, got, tc.want)
		}
	}

	// 劣势侧永不归零（幂律 R^0.2 只在 R→0 时趋近 0，实战比再悬殊也不会恒为 0），
	// 且不超过 1（R=1 才是 1）。
	for _, tc := range []struct{ own, foe float64 }{
		{0, 1200}, {0, 1e8}, {300, 1200}, {1, 4e9},
	} {
		got := combatSuppression(tc.own, tc.foe)
		if got <= 0 || got > 1 {
			t.Errorf("supp(%.0f/%.0f) = %.6f，应落在 (0, 1]", tc.own, tc.foe, got)
		}
	}

	// 己方实战固定时，怪实战越高 supp 单调不增（R 连续变化时不出现反跳）。
	prev := math.Inf(1)
	for _, foe := range []float64{0, 100, 1000, 1e4, 1e5, 1e6} {
		got := combatSuppression(1000, foe)
		if got > prev+1e-12 {
			t.Errorf("对怪实战 %.0f 时 supp 反跳：%.6f > %.6f", foe, got, prev)
		}
		prev = got
	}

	// 指数不对称 ⇒ 强者吃到的加成大于弱者吃的惩罚：supp(a,b)×supp(b,a) = (强/弱)^0.3 > 1。
	a, b := combatSuppression(1e6, 100), combatSuppression(100, 1e6)
	if a*b <= 1 {
		t.Errorf("压制应偏向实战高的一方：%.4f × %.4f = %.4f，期望 > 1", a, b, a*b)
	}
}

func TestPrivateMobDamageSuppression(t *testing.T) {
	const mobHP = 2000
	const mobDef = 30
	const power = 200.0 // eff = 200/(200+30) = 0.8696

	// 基准档：实战相当、怪防 0 ⇒ eff=1、supp=1 ⇒ 10 击。
	if dmg := privateMobDamage(power, 0, mobHP, 100000, 100000); dmg != mobHP/10 {
		t.Errorf("基准档每击 = %d，期望 %d（10 击）", dmg, mobHP/10)
	}

	// 劣势：实战只有怪的 1/100，R^0.2 缓坡衰减 —— 伤害明显变小但**不为 1**。
	// 旧纯 R² 在这里得到 1（89 击打 1 血），是 2026-12-07 23:55 换幂律的直接原因。
	weak := privateMobDamage(power, mobDef, mobHP, 1000, 100000)
	if weak <= 1 {
		t.Errorf("实战 1/100 时每击 = %d，应大于下限 1（能磨）", weak)
	}
	if weak >= mobHP/10 {
		t.Errorf("实战 1/100 时每击 = %d，应明显低于基准 %d", weak, mobHP/10)
	}

	// 占优：实战是怪的 1000 倍，√1000 ≈ 31.6 ⇒ 一击秒（用户允许碾压秒杀）。
	strong := privateMobDamage(power, mobDef, mobHP, 100000*1000, 100000)
	if strong < mobHP {
		t.Errorf("实战 1000 倍时每击 = %d，期望 ≥ 怪血 %d（自然秒杀）", strong, mobHP)
	}

	// 攻击力翻倍只做有限修正（eff 有界 1，不会跟着翻倍）。
	normal := privateMobDamage(power, mobDef, mobHP, 100000, 100000)
	raged := privateMobDamage(power*2, mobDef, mobHP, 100000, 100000)
	if raged <= normal || raged > normal*3 {
		t.Errorf("攻击力翻倍伤害 %d→%d，应落在 (1,3] 倍", normal, raged)
	}
	if got := privateMobDamage(0, mobDef, mobHP, 100000, 100000); got != 1 {
		t.Errorf("攻击力 0 应走下限 1，实际 %d", got)
	}
}

// TestDamageMonotonicInCombat 是 2026-12-07 23:50 修正的核心回归：
// 攻击力固定时，实战越高伤害只能越高，绝不能出现「实战涨了反而更打不动」。
//
// 旧实现把 eff 的分母设成 expectedAttackPower(玩家实战)，实战升高分母变大、
// eff 变小，正好把 supp 的增长抵消掉，实测 实战 300→1200 时苏普从 33 击变 54 击。
func TestDamageMonotonicInCombat(t *testing.T) {
	const power = 83.2
	mobs := []struct {
		name         string
		combat       float64
		hp, atk, def int32
	}{
		{"流氓", 300, 180, 1, 1},
		{"不良少年", 1200, 300, 2, 2},
		{"采花贼", 8000, 400, 6, 6},
		{"苏普", 100000, 2000, 30, 30},
		{"阿曼", 450000, 1500, 20, 20},
		{"浣熊", 2000000, 1000, 50, 50},
	}
	ladder := []float64{0, 100, 300, 600, 1200, 2400, 8000, 50000, 200000, 2000000}
	for _, mob := range mobs {
		prev := 0
		for _, pc := range ladder {
			dmg := int(privateMobDamage(power, mob.def, mob.hp, pc, mob.combat))
			if dmg < prev {
				t.Errorf("%s：实战 %.0f 每击 %d < 实战前一档 %d（非单调）",
					mob.name, pc, dmg, prev)
			}
			prev = dmg
		}
	}

	// 另一个方向：玩家实战固定时，怪实战越高，我方伤害只能越低。
	// 这是用户 2026-12-07 23:51 发现的缺陷 —— 托底版里 实战0 打流氓 45 击、
	// 打不良少年反而 43 击（越强的怪死得越快），换幂律后必须严格单调。
	prevDmg := math.MaxInt32
	for _, mc := range []float64{100, 300, 1200, 8000, 100000, 2000000} {
		dmg := int(privateMobDamage(power, 2, 300, 0, mc))
		if dmg > prevDmg {
			t.Errorf("玩家实战 0 时，怪实战 %.0f 每击 %d > 更弱怪的 %d（越强的怪掉血越多）",
				mc, dmg, prevDmg)
		}
		prevDmg = dmg
	}
}

func TestPrivateMobHitDamageSuppression(t *testing.T) {
	const maxHP = 1308
	const playerCombat = 600.0

	// 基准档：怪实战 = 玩家实战，怪物攻 30 / 玩家防 15（效率恰好 1）⇒ 10 击。
	base := privateMobHitDamage(30, 15, maxHP, playerCombat, playerCombat)
	hits := (maxHP + base - 1) / base
	if base <= 0 || hits != 10 {
		t.Errorf("基准档怪每击 = %d ⇒ %d 击，期望 10 击打死 %d 血", base, hits, maxHP)
	}

	// 怪实战压倒性优势 ⇒ 秒杀。
	overwhelm := privateMobHitDamage(30, 0, maxHP, playerCombat, 100000)
	if overwhelm < maxHP {
		t.Errorf("怪实战 10万 vs 玩家 600 时应秒杀，实际每击 %d < 血上限 %d", overwhelm, maxHP)
	}

	// 玩家实战占优 ⇒ 几乎无伤（下限 1 或小数值）。
	under := privateMobHitDamage(30, 0, maxHP, 100000, playerCombat)
	if under >= maxHP/10 {
		t.Errorf("玩家实战 10万 vs 怪 600 时应几乎无伤，实际每击 %d", under)
	}

	// 参数为 0 不该 panic / 除零。
	if got := privateMobHitDamage(0, 0, maxHP, 0, 0); got < 1 {
		t.Errorf("全零输入每击 = %d，期望 ≥1", got)
	}
}

// TestBaselineHitsAcrossMobTable 钉住「基准档 = 10 击」：实战相当 + 练度远高于怪防。
// 攻击力取 1e6，保证 eff = P/(P+怪防) 对所有怪都 ≈ 1，只剩基准击数在起作用。
func TestBaselineHitsAcrossMobTable(t *testing.T) {
	cases := []struct {
		name         string
		combat       float64
		hp, atk, def int32
	}{
		{"流氓", 300, 180, 1, 1},
		{"采花贼", 8000, 400, 6, 6},
		{"苏普", 100000, 2000, 30, 30},
		{"阿曼", 450000, 1500, 20, 20},
		{"浣熊", 2000000, 1000, 50, 50},
		{"简管家", 10000000, 100, 100, 100},
		{"星宿派门人", 375000000, 80, 30, 5},
		{"城车", 100000000, 1000, 500, 0},
	}
	const power = 1e6
	for _, tc := range cases {
		dmg := privateMobDamage(power, tc.def, tc.hp, tc.combat, tc.combat)
		hits := int((tc.hp + dmg - 1) / dmg)
		if hits != 10 {
			t.Errorf("%s：实战相当、攻击 %.0f 打防 %d/HP %d，每击 %d ⇒ %d 击，期望 10 击",
				tc.name, power, tc.def, tc.hp, dmg, hits)
		}
	}
}

// TestMobDefenseSlowsKill 钉住攻防效率：怪防越高击数越多，且不会把伤害压到 0。
func TestMobDefenseSlowsKill(t *testing.T) {
	const combat = 100000.0
	const mobHP = 2000
	const power = 100.0 // 与怪防同量级，eff 才会明显小于 1
	prevHits := 0
	for _, def := range []int32{0, 50, 100, 200, 400} {
		dmg := privateMobDamage(power, def, mobHP, combat, combat)
		if dmg < 1 {
			t.Fatalf("怪防 %d 时每击 = %d，应 ≥1", def, dmg)
		}
		hits := int((mobHP + dmg - 1) / dmg)
		if hits < prevHits {
			t.Errorf("怪防 %d 时 %d 击 < 防更低时的 %d 击（防越高应越慢）", def, hits, prevHits)
		}
		prevHits = hits
	}
}

// TestRealSaveSuppression 用当前测试存档（101750）验压制手感。
// 实战 600 ⇒ 打流氓占优、打采花贼起劣势；反过来被苏普/青牛一击秒。
func TestRealSaveSuppression(t *testing.T) {
	const playerCombat = 600.0
	const playerHP = 1308
	// 攻击力 87.2 = 8012搏击格斗/1级×攻200 + 武器40×2 + 心法3921/2级×攻80 + 实战600。
	// 注意：基础武功列表不含 8006 基本内功，所以存档里 8006/3级被忽略，
	// 实际选用 8012/1级（见 privateUseSkillLocked）；测试必须与真实装配一致。
	power := privateAttackPower(privateAtkInput{
		SkillAtk: 200, SkillLevel: 1,
		WeaponStr: 40, HeartAtk: 80, HeartLevel: 2,
		Combat: playerCombat,
	})
	defPower := privateDefensePower(privateDefInput{
		BlockDef: 0, BlockLevel: 0, ArmorStr: 0,
		HeartDef: 80, HeartLevel: 2, Combat: playerCombat,
	})

	// 用击数区间而非精确数字，避免平滑常数微调让测试脆弱。
	// 2026-12-07 23:55 换幂律 R^0.2 后的实测值：8 / 19 / 38 / 85 击。
	mobs := []struct {
		name             string
		combat           float64
		hp, atk, def     int32
		minHits, maxHits int // 我方击数
		minGot, maxGot   int // 对方击数
	}{
		{"流氓", 300, 180, 1, 1, 4, 15, 100, 100000}, // 碾压：几击秒，几乎无伤
		{"采花贼", 8000, 400, 6, 6, 12, 30, 1, 5},     // 初步被压制：磨得慢，数击致死
		{"苏普", 100000, 2000, 30, 30, 28, 55, 1, 1}, // 压制：打不动，被秒
		{"青牛帮帮众", 440000, 10000, 129, 109, 60, 130, 1, 1},
	}
	for _, tc := range mobs {
		dmg := privateMobDamage(power, tc.def, tc.hp, playerCombat, tc.combat)
		hits := int((tc.hp + dmg - 1) / dmg)
		got := privateMobHitDamage(tc.atk, defPower, playerHP, playerCombat, tc.combat)
		gotHits := int((playerHP + got - 1) / got)
		t.Logf("%s(实战%.0f)：我方每击 %d → %d 击；对方每击 %d → %d 击",
			tc.name, tc.combat, dmg, hits, got, gotHits)
		if hits < tc.minHits || hits > tc.maxHits {
			t.Errorf("%s 我方击数 = %d，期望 [%d,%d]", tc.name, hits, tc.minHits, tc.maxHits)
		}
		if gotHits < tc.minGot || gotHits > tc.maxGot {
			t.Errorf("%s 对方击数 = %d，期望 [%d,%d]", tc.name, gotHits, tc.minGot, tc.maxGot)
		}
	}
}

// privateAttackWithCrit 已从普攻主链路移除；这里只钉住历史函数本身不再被误用。
func TestPrivateAttackWithCritHistorical(t *testing.T) {
	in := privateAtkInput{}
	got, crit := privateAttackWithCrit(in, 100, rand.New(rand.NewSource(1)))
	if got != 100 || crit {
		t.Errorf("暴击 0 应保持 100/false，实际 %.2f/%v", got, crit)
	}
	// 基本武功暴击值 10、3 级 ⇒ 10/250*3 = 0.12，int 后为 0，恒不触发。
	real := privateAtkInput{Crit: 10.0 / 250 * 3}
	for i := 0; i < 100; i++ {
		got, crit = privateAttackWithCrit(real, 100, rand.New(rand.NewSource(int64(i))))
		if got != 100 || crit {
			t.Fatalf("基本武功不该暴击：got %.2f crit=%v (seed=%d)", got, crit, i)
		}
	}
}

func TestPrivateDefensePower(t *testing.T) {
	in := privateDefInput{
		BlockDef: 300, BlockLevel: 10, ArmorStr: 20,
		HeartDef: 264, HeartLevel: 5, Combat: 600,
	}
	got := privateDefensePower(in)
	want := 300.0/50*10 + 20*2 + 264.0/50*5 + 600.0/1e7
	if diff := got - want; diff > 1e-9 || diff < -1e-9 {
		t.Errorf("人物防御力 = %.6f，原式 %.6f", got, want)
	}
	in.Rage = true
	raged := privateDefensePower(in)
	if diff := raged - want*0.8; diff > 1e-9 || diff < -1e-9 {
		t.Errorf("狂状态防御 = %.6f，应为 %.6f", raged, want*0.8)
	}
}
