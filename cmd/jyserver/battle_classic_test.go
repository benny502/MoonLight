package main

import (
	"encoding/binary"
	"math"
	"testing"

	"jyserver/internal/jydata"
	"jyserver/internal/jyevents"
)

// 17173 原文的数字例子（文档 74 §3）：
//
//	寂灭爪 威力 0.383，81 级 → 81³×0.383 = 203542
//	太极拳 防御系数 0.0345，70 级 → 70²×0.0345 = 169
//	100 基本棍法 + 90 基本内功 → 1 + 0.2 + 0.09 = 1.29
//	150 武器 + 4300 万实战 → 1 + 1.5 + 0.4 = 2.9
func TestClassicFormulaAgainst17173Examples(t *testing.T) {
	// 81³×0.383 = 531441×0.383 = 203541.903 → 原文取整 203542
	got := classicBasePower(81, 0.383)
	if math.Abs(got-203541.903) > 0.001 {
		t.Errorf("攻击威力 81³×0.383 = %.3f，应为 203541.903", got)
	}

	// 70²×0.0345 = 169.05，原文取整 169
	got = classicPower2(70, 0.0345)
	if math.Abs(got-169.05) > 0.001 {
		t.Errorf("防御威力 70²×0.0345 = %.3f，应为 169.05", got)
	}

	got = classicBasicMul(100, 90)
	if math.Abs(got-1.29) > 1e-9 {
		t.Errorf("基本加成 = %.6f，应为 1.29", got)
	}

	// 原文「150 武器 + 4300 万实战 → 1 + 1.5 + 0.4 = 2.9」，
	// 其中 0.4 是原文的约数（4300万/1000万×10 = 43 攻 ⇒ 精确值 0.43）。
	// 这里钉 1.5 + 0.43 = 2.93，并在下面的 scaling 测试里逐档验证。
	got = classicEquipMul(150, 43_000_000)
	if math.Abs(got-2.93) > 1e-9 {
		t.Errorf("装备实战加成 = %.6f，应为 2.93（原文约数 2.9）", got)
	}
}

// 装备+实战倍率里，实战虚拟装备攻 = combat/1e7*10：
// 每 1000 万 = +10 → 倍率 +0.01×10 = +0.1，与原文例子一致。
func TestClassicEquipMulCombatScaling(t *testing.T) {
	for _, tc := range []struct {
		combat float64
		want   float64
	}{
		{0, 1},
		{10_000_000, 1.1},
		{43_000_000, 1.43},
		{100_000_000, 2.0},
	} {
		if got := classicEquipMul(0, tc.combat); math.Abs(got-tc.want) > 1e-9 {
			t.Errorf("classicEquipMul(0, %.0f) = %.4f，期望 %.4f", tc.combat, got, tc.want)
		}
	}
}

// 攻击/防御总值 = 威力 × 基础加成 × 装备实战加成 × 状态倍率。
func TestClassicTotalAtkDef(t *testing.T) {
	// T=81, W=0.383, BaseSkill=100, Inner=90, Weapon=150, Combat=4300万, State=1
	atk := classicTotalAtk(classicAtkInput{
		SkillLevel: 81, Coef: 0.383,
		BaseSkill: 100, BasicInner: 90,
		WeaponAtk: 150, Combat: 43_000_000, StateMul: 1,
	})
	// 203541.903 × 1.29 × 2.93
	want := 203541.903 * 1.29 * 2.93
	if math.Abs(atk-want) > 0.01 {
		t.Errorf("攻击总值 %.3f，期望 %.3f", atk, want)
	}

	// 防：T=70, F=0.0345, 拆招100, 内功90, 防具0, 实战0
	def := classicTotalDef(classicDefInput{
		SkillLevel: 70, Coef: 0.0345,
		BlockSkill: 100, BasicInner: 90,
		ArmorDef: 0, Combat: 0, StateMul: 1,
	})
	wantDef := 169.05 * 1.29
	if math.Abs(def-wantDef) > 0.01 {
		t.Errorf("防御总值 %.3f，期望 %.3f", def, wantDef)
	}
}

// 状态倍率 ≤0 时按 1 处理（防止配置写错导致攻击/防御归零）。
func TestClassicStateMulInvalidFallsBackToOne(t *testing.T) {
	in := classicAtkInput{SkillLevel: 10, Coef: 0.2, BaseSkill: 10, StateMul: 0}
	got := classicTotalAtk(in)
	if math.Abs(got-classicTotalAtk(classicAtkInput{SkillLevel: 10, Coef: 0.2, BaseSkill: 10, StateMul: 1})) > 1e-9 {
		t.Error("StateMul=0 应等价于 1")
	}
}

// 比值型（版本 A）：TotalAtk/TotalDef × ratioScale，下限钳位。
func TestClassicDamageRatio(t *testing.T) {
	old := cfg
	defer func() { cfg = old }()
	cfg = defaultServerConfig()

	// 680000/1000 = 680，ratioScale=1 → 680
	got := classicDamage(680000, 1000, classicRatio, 1, 1, 0, 1, 0)
	if got != 680 {
		t.Errorf("比值型 680000/1000 = 680，实际 %d", got)
	}

	// 防御远大于攻击 → 钳到下限 1
	got = classicDamage(1, 1000, classicRatio, 1, 1, 0, 1, 0)
	if got != 1 {
		t.Errorf("比值 <1 应钳到下限 1，实际 %d", got)
	}

	// 防御为 0 → 用 atk×ratioScale，不能除零
	got = classicDamage(100, 0, classicRatio, 2, 1, 0, 1, 0)
	if got != 200 {
		t.Errorf("def=0 应走 atk×ratioScale=200，实际 %d", got)
	}
}

// 差值型（版本 B）：(TotalAtk-TotalDef) × diffScale，下限钳位。
func TestClassicDamageDiff(t *testing.T) {
	got := classicDamage(100, 40, classicDiff, 1, 1, 0, 1, 0)
	if got != 60 {
		t.Errorf("差值型 100-40 = 60，实际 %d", got)
	}

	// 攻小于防 → 下限 1
	got = classicDamage(30, 100, classicDiff, 1, 1, 0, 1, 0)
	if got != 1 {
		t.Errorf("差值 <1 应钳到下限 1，实际 %d", got)
	}

	// diffScale 生效
	got = classicDamage(100, 40, classicDiff, 1, 0.5, 0, 1, 0)
	if got != 30 {
		t.Errorf("diffScale=0.5 应为 30，实际 %d", got)
	}
}

// 正向浮动：基准 1 时不浮动（与 diff 模型一致），基准大时 0~+jitter%。
func TestClassicDamageJitter(t *testing.T) {
	// 基准 1，jitter=25 → span=0，恒 1
	for i := 0; i < 20; i++ {
		if got := classicDamage(1000, 999, classicDiff, 1, 1, 25, 1, 0); got != 1 {
			t.Fatalf("基准 1 的浮动应为 0，实际 %d", got)
		}
	}
	// 基准 100，jitter=25 → 100..125
	for i := 0; i < 50; i++ {
		got := classicDamage(140, 40, classicDiff, 1, 1, 25, 1, 0)
		if got < 100 || got > 125 {
			t.Fatalf("基准 100 +25%% 应在 100..125，实际 %d", got)
		}
	}
}

// 上限钳位。
func TestClassicDamageMax(t *testing.T) {
	got := classicDamage(100000, 1, classicDiff, 1, 1, 0, 1, 50)
	if got != 50 {
		t.Errorf("maxDamage=50 应钳到 50，实际 %d", got)
	}
}

// config.ini 解析新键：damage_model=classic + 各 classic_* 参数。
func TestClassicConfigParsing(t *testing.T) {
	old := cfg
	defer func() { cfg = old }()
	cfg = defaultServerConfig()

	ini := []byte("[battle]\ndamage_model=classic\n" +
		"classic_variant=diff\n" +
		"classic_coef_scale=0.002\n" +
		"classic_ratio_scale=50\n" +
		"classic_atk_skill_level=30\n" +
		"classic_state_mul=1.5\n" +
		"classic_min_damage=2\n" +
		"classic_max_damage=999\n")
	applyConfig(ini)

	if cfg.DamageModel != classicModel {
		t.Errorf("DamageModel = %q，应为 classic", cfg.DamageModel)
	}
	if cfg.ClassicVariant != classicDiff {
		t.Errorf("ClassicVariant = %q，应为 diff", cfg.ClassicVariant)
	}
	if cfg.ClassicCoefScale != 0.002 {
		t.Errorf("ClassicCoefScale = %v，应为 0.002", cfg.ClassicCoefScale)
	}
	if cfg.ClassicRatioScale != 50 {
		t.Errorf("ClassicRatioScale = %v，应为 50", cfg.ClassicRatioScale)
	}
	if cfg.ClassicAtkSkillLevel != 30 {
		t.Errorf("ClassicAtkSkillLevel = %v，应为 30", cfg.ClassicAtkSkillLevel)
	}
	if cfg.ClassicStateMul != 1.5 {
		t.Errorf("ClassicStateMul = %v，应为 1.5", cfg.ClassicStateMul)
	}
	if cfg.ClassicMinDamage != 2 || cfg.ClassicMaxDamage != 999 {
		t.Errorf("伤害上下限 = %d/%d，应为 2/999", cfg.ClassicMinDamage, cfg.ClassicMaxDamage)
	}
}

// 默认模型不能被新模型污染：老存档/老配置跑起来行为不变。
func TestDefaultModelStillDiff(t *testing.T) {
	old := cfg
	defer func() { cfg = old }()
	cfg = defaultServerConfig()
	if cfg.DamageModel != damageModelDiff {
		t.Errorf("默认伤害模型应为 diff，实际 %q", cfg.DamageModel)
	}
	if cfg.ClassicVariant != classicRatio || cfg.ClassicCoefScale != 0.001 {
		t.Error("classic 默认值不对")
	}
}

// 端到端接入测试：applyBattleHit 必须走实战压制模型。
// 用「玩家实战远低于怪 ⇒ 下限 1」这条与配置无关的行为做钉子，
// 确保主链路不再被已废弃的 damage_model 开关影响。
func TestApplyBattleHitSuppressionFormula(t *testing.T) {
	oldCfg := cfg
	defer func() { cfg = oldCfg }()
	cfg = defaultServerConfig()

	const eid = 0x05F675EF
	c := &Conn{
		battleRoster: []battleUnit{{EID: eid, Tag: battleTagEnemy, MobID: 38127}},
		battleMob:    map[uint32]uint32{eid: 38127},
		log:          &Logger{},
	}

	// 空存档：实战 0、无招式、无等级、无武器强度 ⇒ 攻击力 0，
	// 怪 38127 实战 1200 ⇒ 压制 R² 极小 ⇒ 下限 1。
	hp1, max1, _, hit1 := c.applyBattleHit(eid)
	if !hit1 {
		t.Fatal("线性模型 PVE 无闪避，必须命中")
	}
	if max1 <= 0 || hp1 >= max1 {
		t.Fatalf("应扣血，实际 hp=%d/%d", hp1, max1)
	}
	if got := max1 - hp1; got != 1 {
		t.Errorf("线性伤害 = %d，期望 1（差值<0 下限）", got)
	}
}

// 默认参数 + 真实表数据的量级回归：比值型伤害必须落在官服实测的 12~15 区间，
// 否则说明 coef_scale / ratio_scale / 兜底值被改坏了（曾经 ratio_scale=100 打出 6679）。
func TestClassicDefaultScaleMatchesObservedDamage(t *testing.T) {
	defCfg := defaultServerConfig()
	if defCfg.ClassicCoefScale != 0.001 || defCfg.ClassicRatioScale != 0.2 {
		t.Fatalf("默认缩放系数被改动：coef=%v ratio=%v", defCfg.ClassicCoefScale, defCfg.ClassicRatioScale)
	}

	// 复刻 classicAttackInput + classicDefenseInput 在真实数据下的取值：
	// 玩家 T=10（兜底）、W=200×0.001=0.2、BaseSkill=10、Inner=2、实战=600
	atk := classicTotalAtk(classicAtkInput{
		SkillLevel: 10, Coef: 0.2, BaseSkill: 10, BasicInner: 2,
		WeaponAtk: 0, Combat: 600, StateMul: 1,
	})
	// 怪 40011：Level=200、武功ID=0 ⇒ F = MOB.防3 / 200²，防总值≈3.06
	f := 3.0 / (200 * 200)
	def := classicTotalDef(classicDefInput{
		SkillLevel: 200, Coef: f, BlockSkill: 10, BasicInner: 0,
		ArmorDef: 0, Combat: 0, StateMul: 1,
	})

	got := classicDamage(atk, def, classicRatio,
		defCfg.ClassicRatioScale, defCfg.ClassicDiffScale, 0,
		defCfg.ClassicMinDamage, defCfg.ClassicMaxDamage)
	if got < 12 || got > 15 {
		t.Errorf("默认参数伤害 = %d，应落在官服实测 12~15（攻=%.2f 防=%.2f）", got, atk, def)
	}
}

// 基础武功等级只看玩家「学会的等级」，与装备/灯笼无关（用户定案）。
// 取所有已学基础武功里的最高等级；心法等带装备槽的武功不参与。
func TestClassicBaseSkillFromLearnedSkills(t *testing.T) {
	tables := loadTestTables(t)
	old := cfg
	defer func() { cfg = old }()
	cfg = defaultServerConfig()
	cfg.ClassicDefaultBaseSkill = 10

	// 场景 1：只学了基本刀法 37 级，即使灯笼里插的是剑法也不影响。
	c := &Conn{evState: jyevents.NewState()}
	c.evState.Skills[8001] = 37
	c.evState.Attrs[equipAttrKey(5)] = 2113 // 剑法 2113（与基础武功无关）
	if got := classicBaseSkillOf(c, tables); got != 37 {
		t.Errorf("只学刀法 37 级 → 应得 37，实际 %v", got)
	}

	// 场景 2：学了多门，取最高。
	c.evState.Skills[8003] = 55
	c.evState.Skills[8012] = 42
	if got := classicBaseSkillOf(c, tables); got != 55 {
		t.Errorf("学了 37/55/42 → 应取最高 55，实际 %v", got)
	}

	// 场景 3：全没学 → 兜底 10。
	c2 := &Conn{evState: jyevents.NewState()}
	c2.evState.Attrs[equipAttrKey(5)] = 3924 // 有装备也不算
	if got := classicBaseSkillOf(c2, tables); got != 10 {
		t.Errorf("没学基础武功 → 兜底 10，实际 %v", got)
	}
}

// 基础武功的 W（攻系数）来自玩家练得最高的那门基础武功；与装备无关。
func TestClassicAtkCoefIgnoresEquipment(t *testing.T) {
	tables := loadTestTables(t)
	c := &Conn{evState: jyevents.NewState()}
	c.evState.Skills[8005] = 60             // 基本棍法 60 级（表里攻列 200）
	c.evState.Attrs[equipAttrKey(5)] = 2113 // 灯笼插剑法，不应影响

	got := classicAtkCoefOf(c, tables)
	want := 200.0 * defaultServerConfig().ClassicCoefScale
	if got != want {
		t.Errorf("W 应为基础武功攻系数 %v，实际 %v", want, got)
	}
}

// d7Args 造一条 C→S 0xD7（28B），只填 classic 用到的 eid/type/招式编号字段。
// 真帧证据见「逆向分析-74 §8.6」：[4]=type，[6:10]=武学ID×100+式序。
func d7Args(eid uint32, skillType byte, skillNo uint32) []byte {
	args := make([]byte, 28)
	binary.LittleEndian.PutUint32(args[0:4], eid)
	args[4] = skillType
	args[5] = 0x02
	binary.LittleEndian.PutUint32(args[6:10], skillNo)
	return args
}

// 客户端每击会把「谁用什么招打谁」写进 0xD7，玩家和怪各发一路。
// T/W 只认玩家自己那一路；门派/内功招式会记下来，但不能当基础武功基底。
func TestHandleUnitStateD7RecordsOnlyOwnSkill(t *testing.T) {
	c, _, done := withEquipConn(t)
	defer done()
	c.account = 101750

	handleUnitStateD7(c, d7Args(c.account, 0x02, 801201))
	if c.battleSkillNo != 801201 || c.battleSkillType != 0x02 {
		t.Fatalf("玩家 0xD7 未记录：no=%d type=%02X", c.battleSkillNo, c.battleSkillType)
	}
	if id, ok := classicReportedBaseSkill(c); !ok || id != 8012 {
		t.Fatalf("801201/type=02 应解析为武学 8012，得到 id=%d ok=%v", id, ok)
	}

	// 怪那一路即使带 390801，也不能盖掉玩家当前招式。
	handleUnitStateD7(c, d7Args(uint32(100000000+40011), 0x03, 390801))
	if c.battleSkillNo != 801201 || c.battleSkillType != 0x02 {
		t.Fatalf("怪的 0xD7 覆盖了玩家招式：no=%d type=%02X", c.battleSkillNo, c.battleSkillType)
	}

	// 玩家自己改用门派招式：原始字段更新，但 classic 基础武功路径不采。
	handleUnitStateD7(c, d7Args(c.account, 0x03, 390801))
	if c.battleSkillNo != 390801 || c.battleSkillType != 0x03 {
		t.Fatalf("玩家门派招式原始字段不对：no=%d type=%02X", c.battleSkillNo, c.battleSkillType)
	}
	if _, ok := classicReportedBaseSkill(c); ok {
		t.Fatal("type=03 门派招式不能当基础武功 T/W")
	}
}

// 0xD7 上报基础武功时，T/W/BaseSkill 必须同源同门：
// 不能取已学基础武功里的最高等级，也不能取另一门武功的攻系数。
func TestClassicAttackInputPrefersReportedBaseSkill(t *testing.T) {
	old := cfg
	defer func() { cfg = old }()
	cfg = defaultServerConfig()

	tables := jydata.NewTables()
	tables.Skills[8001] = &jydata.SkillCoef{ID: 8001, Attack: 500}
	tables.Skills[8012] = &jydata.SkillCoef{ID: 8012, Attack: 300}

	c := &Conn{
		evState:         jyevents.NewState(),
		battleSkillNo:   801201, // 搏击格斗 8012 第 1 式
		battleSkillType: 0x02,
	}
	c.evState.Skills[8001] = 99 // 已学更高，但当前报的是 8012
	c.evState.Skills[8012] = 42
	c.evState.Skills[8006] = 7
	c.evState.Attrs[attrTotalWeaponStrength] = 40

	in := classicAttackInput(c, tables)
	if in.SkillLevel != 42 {
		t.Errorf("T = %v，期望上报招式 8012 的等级 42（不是已学最高的 99）", in.SkillLevel)
	}
	if math.Abs(in.Coef-0.3) > 1e-9 {
		t.Errorf("W = %v，期望 8012 的 300×0.001=0.3（不是 8001 的 0.5）", in.Coef)
	}
	if in.BaseSkill != 42 {
		t.Errorf("BaseSkill = %v，应与 T 同源为 42", in.BaseSkill)
	}
	if in.BasicInner != 7 {
		t.Errorf("BasicInner = %v，期望基本内功 7", in.BasicInner)
	}
	if in.WeaponAtk != 40 {
		t.Errorf("WeaponA = %v，期望装备强度 40", in.WeaponAtk)
	}
}

// 门派/绝技(03)、内功(AE) 不是 17173 公式里的「基础武功基底」。
// 这两类上报不能污染 T/W，必须回退到已学基础武功里的最高等级。
func TestClassicAttackInputRejectsNonBaseReportedSkill(t *testing.T) {
	old := cfg
	defer func() { cfg = old }()
	cfg = defaultServerConfig()

	tables := jydata.NewTables()
	tables.Skills[8001] = &jydata.SkillCoef{ID: 8001, Attack: 500}
	tables.Skills[8003] = &jydata.SkillCoef{ID: 8003, Attack: 700}
	tables.Skills[3908] = &jydata.SkillCoef{ID: 3908, Attack: 999}

	c := &Conn{evState: jyevents.NewState()}
	c.evState.Skills[8001] = 37
	c.evState.Skills[8003] = 55

	for _, tc := range []struct {
		name string
		no   uint32
		typ  byte
	}{
		{name: "门派绝技", no: 390801, typ: 0x03},
		{name: "内功", no: 801201, typ: 0xAE},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c.battleSkillNo, c.battleSkillType = tc.no, tc.typ
			in := classicAttackInput(c, tables)
			if in.SkillLevel != 55 {
				t.Errorf("T = %v，期望回退到已学基础剑法 55", in.SkillLevel)
			}
			if math.Abs(in.Coef-0.7) > 1e-9 {
				t.Errorf("W = %v，期望已学最高基础武功 8003 的 0.7", in.Coef)
			}
			if in.BaseSkill != 55 {
				t.Errorf("BaseSkill = %v，期望 55", in.BaseSkill)
			}
		})
	}
}

// loadTestTables 从仓库 data/ 读真实表，避免手造数据掩盖系别映射错误。
func loadTestTables(t *testing.T) *jydata.Tables {
	t.Helper()
	tbl, err := loadTables("data")
	if err != nil {
		t.Fatalf("加载数据表失败: %v", err)
	}
	return tbl
}
