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

	"jyserver/internal/jydata"
	"jyserver/internal/jyevents"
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
// 2026-12-08 换成绝对伤害模型后，7 点由 basicAtkScale=0.44 反解出来：
// P=83.2、supp(实战 0 vs 1200)=(1/1201)^0.2≈0.2421 ⇒ 83.2×0.44×0.2421−2 = 6.86 ⇒ 7 点。
// 300 血 ÷ 7 = 43 击，与官服实测击数一致。
// 攻击力在小范围内浮动不该改变这个数（初始装备差别），所以三个 P 都要求 7。
func TestOfficialDamageAnchor(t *testing.T) {
	const mobHP, mobDef = 300, 2
	for _, power := range []float64{80, 83.2, 87.2} {
		got := privateMobDamage(power, mobDef, 0, 1200)
		if got != 7 {
			t.Errorf("P=%.1f 打不良少年每击 = %d，官服实测应为 7", power, got)
		}
		hits := int((mobHP + got - 1) / got)
		if hits != 43 {
			t.Errorf("P=%.1f 打不良少年 %d 击，官服实测应为 43 击", power, hits)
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

// TestPrivateMobDamageSuppression 钉住 2026-12-08 的绝对伤害模型：
//
//	damage = max(1, round(P × 0.44 × min(1,supp) − 怪防))
//
// 与旧模型的关键差别：不再乘怪血、压制封顶 1、攻击力线性、防御直接相减。
// 普攻是**加算**链路（用户 14:45 定案），不吃 gC，所以这里与实战档无关，
// 只看压制与防御两项。
func TestPrivateMobDamageSuppression(t *testing.T) {
	const power = 200.0
	const pc = 100000.0
	base := privateMobDamage(power, 0, pc, pc) // supp=1 ⇒ 200×0.44 = 88
	if base != 88 {
		t.Fatalf("基准档每击 = %d，期望 88（P×0.44）", base)
	}

	// 劣势：实战只有怪的 1/100，R^0.2 缓坡衰减 —— 伤害明显变小但**不为 1**。
	// 旧纯 R² 在这里得到 1（89 击打 1 血），是 2026-12-07 23:55 换幂律的直接原因。
	weak := privateMobDamage(power, 0, 1000, 100000)
	if weak <= 1 {
		t.Errorf("实战 1/100 时每击 = %d，应大于下限 1（能磨）", weak)
	}
	if weak >= base {
		t.Errorf("实战 1/100 时每击 = %d，应明显低于基准 %d", weak, base)
	}

	// 占优封顶：怪实战只有玩家的 1/1000，supp 仍按 1 算 ⇒ 与实战相当完全相同。
	// 旧模型这里是 √1000≈31.6 倍、一击秒杀；封顶后碾压只体现在「怪血少、击数少」。
	strong := privateMobDamage(power, 0, pc, 100)
	if strong != base {
		t.Errorf("占优时每击 = %d，压制封顶后应仍为 %d", strong, base)
	}

	// 攻击力线性：翻倍就是翻倍（旧模型的 eff 有界，只做有限修正）。
	if raged := privateMobDamage(power*2, 0, pc, pc); raged != base*2 {
		t.Errorf("攻击力翻倍每击 = %d，期望 %d", raged, base*2)
	}
	if got := privateMobDamage(0, 0, pc, pc); got != 1 {
		t.Errorf("攻击力 0 应走下限 1，实际 %d", got)
	}

	// 防御是直接相减：防 30 就是少 30 点，不是按比例打折。
	if got := privateMobDamage(power, 30, pc, pc); got != base-30 {
		t.Errorf("怪防 30 时每击 = %d，期望 %d", got, base-30)
	}
	// 防高过攻击力时落到下限 1，不能为 0 或负数（否则怪永远打不死）。
	if got := privateMobDamage(power, 500, pc, pc); got != 1 {
		t.Errorf("怪防超过攻击力时每击 = %d，期望下限 1", got)
	}
}

// TestBasicAttackIsAdditive 钉住「普攻是加算链路」—— 用户 2026-12-08 14:45 定案：
// 普攻只作前期过渡，不吃 gL / gC，所以实战涨到 1 亿也不会让普攻翻倍。
//
// 这跟上一版（普攻也乘 gC）是相反的结论，是刻意改的：普攻如果后期也能打，
// 特技就没有存在意义。现在普攻随装备/实战**线性**成长，高级怪自然打不动。
func TestBasicAttackIsAdditive(t *testing.T) {
	const power = 87.2 // 当前测试存档的 P
	// 实战 0 与实战 1 亿、打同一只 0 实战怪：supp 都封顶 1 ⇒ 伤害完全相同。
	low := privateMobDamage(power, 0, 0, 0)
	high := privateMobDamage(power, 0, 1e8, 0)
	if low != high {
		t.Errorf("普攻不该吃 gC：实战 0 → %d，实战 1 亿 → %d，应相同", low, high)
	}
	if low != 38 {
		t.Errorf("实战相当且怪防 0 时每击 = %d，期望 38（87.2×0.44）", low)
	}

	// 普攻只随攻击力线性变：翻倍就是翻倍。
	if got := privateMobDamage(power*2, 0, 0, 0); got != 77 {
		t.Errorf("攻击力翻倍每击 = %d，期望 77（纯线性，87.2×2×0.44）", got)
	}

	// 实战仍通过 supp 影响劣势侧（这是压制轴，不是成长曲线）。
	weak := privateMobDamage(power, 0, 0, 1e8)
	if weak >= low {
		t.Errorf("劣势侧应减伤：实战 0 打 1 亿 → %d，应低于 %d", weak, low)
	}
}

// TestDamageIgnoresMobHP 是 2026-12-08 12:21 用户否掉旧模型的核心原因：
// 同一个玩家打越强的怪，单次伤害数字不该越大。
//
// 旧式 `怪HP/10 × supp × eff` 下，180 血流氓只掉 4 点、9 万血令狐冲掉 3.8 万；
// 新模型签名里根本没有怪血参数，越强的怪只表现为「血更厚、防更高 ⇒ 击数更多」。
func TestDamageIgnoresMobHP(t *testing.T) {
	const power = 1320.0
	// 同一防、同一实战：不管怪有多少血，伤害都一样。
	// 1320×0.44 = 580.8，减防 200 ⇒ 380.8 ⇒ 381。
	for _, hp := range []int32{180, 300, 2000, 90000, 5000000} {
		if got := privateMobDamage(power, 200, 1e8, 1e6); got != 381 {
			t.Errorf("怪血 %d 时每击 = %d，应恒为 381（与血量无关）", hp, got)
		}
	}
	// 反方向：血一样、防更高 ⇒ 伤害更低。
	low := privateMobDamage(power, 100, 1e8, 1e6)
	high := privateMobDamage(power, 900, 1e8, 1e6)
	if high >= low {
		t.Errorf("防 900 伤害 %d 应低于防 100 的 %d", high, low)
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
			dmg := int(privateMobDamage(power, mob.def, pc, mob.combat))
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
		dmg := int(privateMobDamage(power, 2, 0, mc))
		if dmg > prevDmg {
			t.Errorf("玩家实战 0 时，怪实战 %.0f 每击 %d > 更弱怪的 %d（越强的怪掉血越多）",
				mc, dmg, prevDmg)
		}
		prevDmg = dmg
	}
}

// TestMobHitIsSubtraction 钉住 2026-12-08 15:10 的「怪打人 = 减法」（私服结构）：
//
//	伤害 = max(1, 怪攻 − 人物防) × supp(怪实战/玩家实战) × mobHitScale
//
// 与旧式「玩家血上限/10 × supp × eff」的关键差别：**与玩家血量无关**。
// 血厚的玩家不会因为血厚而挨打更疼，只会死得更慢。
func TestMobHitIsSubtraction(t *testing.T) {
	const pc = 600.0

	// 实战相当 ⇒ supp=1，伤害 = 差值 × 10。
	if got := privateMobHitDamage(30, 15, pc, pc); got != 150 {
		t.Errorf("怪攻 30 防 15 实战相当 ⇒ %d，期望 150（差值 15 × 10）", got)
	}
	// 防御吃满 ⇒ 下限 1 血（私服 辅助.ecode:2104 的行为）。
	for _, def := range []float64{30, 40, 1000} {
		if got := privateMobHitDamage(30, def, pc, pc); got != 1 {
			t.Errorf("怪攻 30 防 %.0f ⇒ %d，期望下限 1", def, got)
		}
	}
	// 每点防御减 10 点伤害：防越高伤害越低，且严格单调。
	prev := int32(math.MaxInt32)
	for _, def := range []float64{0, 5, 10, 15, 20, 25} {
		got := privateMobHitDamage(30, def, pc, pc)
		if got >= prev {
			t.Errorf("防 %.0f 伤害 %d 应低于上一档 %d", def, got, prev)
		}
		prev = got
	}

	// 怪实战碾压 ⇒ supp 放大差值（本服保留实战压制，私服没有）。
	overwhelm := privateMobHitDamage(30, 0, pc, 100000)
	if overwhelm <= 300 {
		t.Errorf("怪实战 10 万 vs 玩家 600 应放大伤害，实际 %d ≤ 差值×10=300", overwhelm)
	}
	// 玩家实战占优 ⇒ 差值被压小。
	under := privateMobHitDamage(30, 0, 100000, pc)
	if under >= 300 {
		t.Errorf("玩家实战 10 万 vs 怪 600 应减小伤害，实际 %d ≥ 300", under)
	}

	// 全零输入不 panic，且落在下限 1。
	if got := privateMobHitDamage(0, 0, 0, 0); got != 1 {
		t.Errorf("全零输入每击 = %d，期望 1", got)
	}
}

// TestHitsAcrossMobTable 用真实 MOB 表的量级验「绝对伤害」下的击数分布。
//
// 旧模型（怪HP/10 基准）在实战相当时对所有怪都是 10 击，这条性质已经不存在了 ——
// 那正是用户 2026-12-08 要改掉的东西。新模型下伤害与怪血无关，所以
// **怪越强（血更厚、防更高）击数越多**，后期靠 P 与 gL/gC 把伤害抬上去。
//
// 攻击力取 1e6 是**探针**（远高于真实装备量级），只为让「怪血 ÷ 伤害」这一项主导，
// 看清 MOB 表从 180 血到 500 万血的血量跨度。真实手感看 TestRealSaveSuppression
// 与 TestSkillLadderOpensWithCombat。
func TestHitsAcrossMobTable(t *testing.T) {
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
		{"城车", 100000000, 1000, 500, 0},
		{"狂暴萧远山", 5e8, 5000000, 10000, 10000},
	}
	const power = 1e6
	prevHits := 0
	for _, tc := range cases {
		dmg := privateMobDamage(power, tc.def, tc.combat, tc.combat)
		hits := int((tc.hp + dmg - 1) / dmg)
		t.Logf("%s：血 %d 防 %d 实战 %.0f ⇒ 每击 %d ⇒ %d 击",
			tc.name, tc.hp, tc.def, tc.combat, dmg, hits)
		if dmg < 1 {
			t.Errorf("%s 每击 = %d，应 ≥1", tc.name, dmg)
		}
		// 同攻击力下，怪越强击数不能变少（血厚防高的怪必须更耐打）。
		if hits < prevHits {
			t.Errorf("%s 需要 %d 击，比更弱的怪 %d 击还少", tc.name, hits, prevHits)
		}
		prevHits = hits
	}
}

// TestMobDefenseSlowsKill 钉住「防御直接相减」：怪防越高击数越多，且伤害不会归零。
func TestMobDefenseSlowsKill(t *testing.T) {
	const combat = 100000.0
	const mobHP = 2000
	const power = 100.0 // 44 点攻击力，与 0~40 的怪防同量级，差异才看得清
	prevHits := 0
	for _, def := range []int32{0, 10, 20, 30, 40} {
		dmg := privateMobDamage(power, def, combat, combat)
		if dmg < 1 {
			t.Fatalf("怪防 %d 时每击 = %d，应 ≥1", def, dmg)
		}
		hits := int((mobHP + dmg - 1) / dmg)
		if hits <= prevHits && prevHits > 0 {
			t.Errorf("怪防 %d 时 %d 击 ≤ 防更低时的 %d 击（防越高应越慢）", def, hits, prevHits)
		}
		prevHits = hits
	}
	// 防御高过攻击力时落到下限 1，保证「再硬的怪也能磨死」。
	if got := privateMobDamage(power, 1000, combat, combat); got != 1 {
		t.Errorf("怪防 1000 时每击 = %d，期望下限 1", got)
	}
}

// TestRealSaveSuppression 用当前测试存档（101750）验普攻的压制手感。
//
// 2026-12-08 普攻改成纯加算后（P=87.2、实战 600、不吃 gC）：
//
//	流氓(实战300)     每击 37 ⇒ 5 击
//	采花贼(实战8000)  每击 17 ⇒ 24 击
//	苏普(实战10万)    每击 1  ⇒ 打不动
//	青牛(实战44万)    每击 1  ⇒ 打不动
//
// 后两档「1 点」是**设计意图**（用户 14:45：普攻只管前期过渡）：苏普实战是本角色
// 166 倍、青牛 733 倍，supp 把攻击力压到 0.36/0.27，再减 30/109 点防御就归零。
// 想打得动这两档要用特技 —— 见 TestSkillLadderOpensWithCombat。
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
		SkillDef: 80.0 / 50 * 2, // 心法 3921 防 80、2 级
		ArmorStr: 0, Combat: playerCombat,
	})

	mobs := []struct {
		name             string
		combat           float64
		hp, atk, def     int32
		minHits, maxHits int // 我方击数
		minGot, maxGot   int // 对方击数
	}{
		{"流氓", 300, 180, 1, 1, 3, 8, 100, 100000},     // 碾压：几击秒，几乎无伤
		{"采花贼", 8000, 400, 6, 6, 15, 32, 8, 25},       // 初步被压制：磨得慢，十余击致死
		{"苏普", 100000, 2000, 30, 30, 500, 3000, 1, 1}, // 压制：每击 1 点，打不动
		{"青牛帮帮众", 440000, 10000, 129, 109, 2000, 20000, 1, 1},
	}
	for _, tc := range mobs {
		dmg := privateMobDamage(power, tc.def, playerCombat, tc.combat)
		hits := int((tc.hp + dmg - 1) / dmg)
		got := privateMobHitDamage(tc.atk, defPower, playerCombat, tc.combat)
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

// TestSkillLadderOpensWithCombat 证明「练实战能解锁高防怪」—— 苏普那一档的门是开着的，
// 但开锁的是**特技**，不是普攻（用户 2026-12-08 14:45：普攻只作前期过渡）。
//
// 苏普：2000 血 / 防 30 / 实战 10 万。P 固定 87.2（装备不变，只涨实战），
// 门派武学攻 200 / 200 级 / 0 级（只看实战曲线）：
//
//	实战 600    特技 2   （被压制，连防都破不了 → 地板 普攻+1）
//	实战 1e5    特技 94  （22 击）
//	实战 1e8    特技 373 （6 击）
//
// 同条件下普攻恒为 1 / 8 / 8 —— 实战涨到 1 亿也只是 8 点，250 击。
// 这正是「普攻加算、后期交给特技」的设计意图。
func TestSkillLadderOpensWithCombat(t *testing.T) {
	const power = 87.2
	const mobDef, mobCombat = int32(30), 1e5
	sk := testSkill(3937, 1, 200, 200, 0)

	cases := []struct {
		combat    float64
		wantSkill int32
		wantBasic int32
	}{
		{600, 2, 1},
		{1e5, 94, 8},
		{1e8, 373, 8},
	}
	for _, tc := range cases {
		got := skillDamage(power, sk, 0, tc.combat, mobDef, tc.combat, mobCombat)
		if got != tc.wantSkill {
			t.Errorf("实战 %.0f 特技打苏普每击 = %d，期望 %d", tc.combat, got, tc.wantSkill)
		}
		if plain := privateMobDamage(power, mobDef, tc.combat, mobCombat); plain != tc.wantBasic {
			t.Errorf("实战 %.0f 普攻打苏普每击 = %d，期望 %d（后期乏力是设计）",
				tc.combat, plain, tc.wantBasic)
		}
	}

	// 特技的门必须单调打开；普攻在实战过线后平掉（不再涨）。
	if a, b, c := skillDamage(power, sk, 0, 600, mobDef, 600, mobCombat),
		skillDamage(power, sk, 0, 1e5, mobDef, 1e5, mobCombat),
		skillDamage(power, sk, 0, 1e8, mobDef, 1e8, mobCombat); !(a < b && b < c) {
		t.Errorf("特技实战增长应单调开锁：%d / %d / %d", a, b, c)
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
	// SkillDef 是灯笼所有勾选武学的 Σ(防/50×级数)，由装配层算好（见
	// TestDefenseSumsLanternSkills）。这里只验公式本身：武学 + 防具×2 + 实战/1e7。
	in := privateDefInput{
		SkillDef: 300.0/50*10 + 264.0/50*5,
		ArmorStr: 20, Combat: 600,
	}
	got := privateDefensePower(in)
	want := 300.0/50*10 + 264.0/50*5 + 20*2 + 600.0/1e7
	if diff := got - want; diff > 1e-9 || diff < -1e-9 {
		t.Errorf("人物防御力 = %.6f，原式 %.6f", got, want)
	}
	in.Rage = true
	raged := privateDefensePower(in)
	if diff := raged - want*0.8; diff > 1e-9 || diff < -1e-9 {
		t.Errorf("狂状态防御 = %.6f，应为 %.6f", raged, want*0.8)
	}
}

// TestDefenseUsesBlockAndHeartSlots 钉住用户 2026-12-08 16:47 / 16:49 的定案：
// 「灯笼里专门有个位置是格挡武学，防御只针对这个槽位」+「但是内功还是要计算的」。
//
// 验四件事：
//  1. 「格」页（槽 13）与「内」页（槽 5）的武学按 防/50×级数 计入；
//  2. 其它分页（刀 0 / 剑 2 / 拳 11 …）勾了也不计；
//  3. 一门 {剑;格;} 的武功同时勾在槽 2 与槽 13 时，只取槽 13 那一份（不按装备位置反查）；
//  4. 两槽都空 ⇒ 武学项为 0。
func TestDefenseUsesBlockAndHeartSlots(t *testing.T) {
	oldTables := setup.tables
	setup.tables = &jydata.Tables{
		Skills: map[uint32]*jydata.SkillCoef{
			// 氣化劍術：{剑;格;}，可以同时勾在「剑」页和「格」页
			3937: {ID: 3937, Type: 1, Attack: 80, Defense: 300, MaxLevel: 200, EquipPos: "{剑;格;}"},
			// 蔣家心法：{心;}，只能勾在「内」页
			3921: {ID: 3921, Type: 1, Attack: 80, Defense: 100, MaxLevel: 200, EquipPos: "{心;}"},
			// 刀法：{刀;}，与防御无关
			3924: {ID: 3924, Type: 1, Attack: 80, Defense: 500, MaxLevel: 200, EquipPos: "{刀;}"},
		},
	}
	t.Cleanup(func() { setup.tables = oldTables })

	st := jyevents.NewState()
	st.Attrs = map[string]int{"实战经验": 0, attrTotalArmorStrength: 0}
	st.Skills = map[int]int{3937: 100, 3921: 50, 3924: 100}
	st.Attrs[equipAttrKey(equipSlotGe)] = 3937   // 格页
	st.Attrs[equipAttrKey(equipSlotXin)] = 3921  // 内页
	st.Attrs[equipAttrKey(equipSlotJian)] = 3937 // 剑页：同一门武功，不该被重复计
	st.Attrs[equipAttrKey(equipSlotDao)] = 3924  // 刀页：不该计

	c := &Conn{evState: st}
	got := privateDefensePower(privateDefInputLocked(c, setup.tables))
	want := 300.0/50*100 + 100.0/50*50 // 格 600 + 心 100
	if math.Abs(got-want) > 1e-9 {
		t.Errorf("总防御 = %.2f，期望 %.2f（只算格页+内页，刀页 500 防与剑页重复勾选都不计）", got, want)
	}

	// 只清「格」页 ⇒ 只剩心法那 100。
	st.Attrs[equipAttrKey(equipSlotGe)] = 0
	if got, want := privateDefensePower(privateDefInputLocked(c, setup.tables)), 100.0; math.Abs(got-want) > 1e-9 {
		t.Errorf("格页清空后防御 = %.2f，期望 %.2f（心法仍计入）", got, want)
	}

	// 只清「内」页 ⇒ 只剩格挡 600。
	st.Attrs[equipAttrKey(equipSlotGe)] = 3937
	st.Attrs[equipAttrKey(equipSlotXin)] = 0
	if got, want := privateDefensePower(privateDefInputLocked(c, setup.tables)), 600.0; math.Abs(got-want) > 1e-9 {
		t.Errorf("内页清空后防御 = %.2f，期望 %.2f（格挡仍计入）", got, want)
	}

	// 两槽都空 ⇒ 武学项为 0。
	st.Attrs[equipAttrKey(equipSlotGe)] = 0
	if got := privateDefensePower(privateDefInputLocked(c, setup.tables)); got != 0 {
		t.Errorf("格/内都空时防御 = %.2f，期望 0", got)
	}
}

// TestBlockDefenseMultiplier 钉住拆招卸力/基本内功的倍率系数（官服原文 0.002 / 0.001）。
//
// 官服 2003-02-24《攻防计算公式》：100 的拆招卸力 + 90 的基本内功 = 1.29。
// 用户 2026-12-08 16:26 复核：「100 级拆招大约提供 20% 防御加成」。
func TestBlockDefenseMultiplier(t *testing.T) {
	cases := []struct {
		name       string
		block, bin float64
		want       float64
	}{
		{"都没学", 0, 0, 1.0},
		{"官服原文例子", 100, 90, 1.29},
		{"只有拆招 100", 100, 0, 1.2},
		{"满级 150+140", 150, 140, 1.44},
		{"负数按 0 处理", -5, -5, 1.0},
	}
	for _, tc := range cases {
		if got := blockDefMultiplier(tc.block, tc.bin); math.Abs(got-tc.want) > 1e-9 {
			t.Errorf("%s：倍率 = %.6f，期望 %.6f", tc.name, got, tc.want)
		}
	}
}

// TestBlockDefenseOnlyScalesSkillDef 钉住官服的结构：拆招倍率**只乘武学防御那一项**。
//
// 原文 `防御总值 = 特殊武功防御值 × 基本武功加成 × 装备实战防御加成` —— 防具/实战
// 是**另一个独立倍率**，不与拆招加成相乘。所以拆招再高也不放大防具。
func TestBlockDefenseOnlyScalesSkillDef(t *testing.T) {
	const skillDef, armor = 600.0, 50.0

	base := privateDefensePower(privateDefInput{SkillDef: skillDef, ArmorStr: armor})
	if want := skillDef + armor*2; math.Abs(base-want) > 1e-9 {
		t.Fatalf("无拆招时防御 = %.2f，期望 %.2f", base, want)
	}

	withBlock := privateDefensePower(privateDefInput{
		SkillDef: skillDef, ArmorStr: armor, BlockLevel: 150, BasicInner: 140,
	})
	// 只有武学项被 ×1.44，防具仍是 ×2 的加法项。
	want := skillDef*1.44 + armor*2
	if math.Abs(withBlock-want) > 1e-9 {
		t.Errorf("满级拆招防御 = %.2f，期望 %.2f（防具不该被倍率放大）", withBlock, want)
	}

	// 反例：若错写成「整条式子 × 倍率」，防具会被放大到 100 —— 必须不是这个值。
	if wrong := (skillDef + armor*2) * 1.44; math.Abs(withBlock-wrong) < 1e-6 {
		t.Errorf("满级拆招防御 = %.2f，落到了「整条 × 倍率」的错误值 %.2f", withBlock, wrong)
	}
}

// TestDefenseReadsBlockAndBasicInner 钉住装配层：拆招卸力/基本内功走**独立字段**读取，
// 不依赖灯笼槽（它们的装备位置是空 `{}`，进不了灯笼）。
func TestDefenseReadsBlockAndBasicInner(t *testing.T) {
	st := jyevents.NewState()
	st.Attrs = map[string]int{"实战经验": 0, attrTotalArmorStrength: 0}
	// 只有基本武功等级，灯笼全空。
	st.Skills = map[int]int{skillIDBlockDefense: 100, skillIDBasicInner: 90}
	c := &Conn{evState: st}

	// 灯笼空 ⇒ SkillDef = 0，倍率乘上去仍然是 0 —— 拆招不能凭空造防御。
	if got := privateDefensePower(privateDefInputLocked(c, setup.tables)); got != 0 {
		t.Errorf("灯笼空 + 拆招 100 时防御 = %.2f，期望 0（倍率只作用于武学项）", got)
	}

	// 给一门武学再看倍率是否生效。
	in := privateDefInputLocked(c, setup.tables)
	in.SkillDef = 1000
	if got, want := privateDefensePower(in), 1000*1.29; math.Abs(got-want) > 1e-9 {
		t.Errorf("拆招 100/基内 90 时防御 = %.2f，期望 %.2f", got, want)
	}
}
