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
	got := classicBasePower(81, 0.383)
	if math.Abs(got-203541.903) > 0.001 {
		t.Errorf("攻击威力 81³×0.383 = %.3f，应为 203541.903", got)
	}

	got = classicPower2(70, 0.0345)
	if math.Abs(got-169.05) > 0.001 {
		t.Errorf("防御威力 70²×0.0345 = %.3f，应为 169.05", got)
	}

	got = classicBasicMul(100, 90)
	if math.Abs(got-1.29) > 1e-9 {
		t.Errorf("基本加成 = %.6f，应为 1.29", got)
	}

	// 原文「150 武器 + 4300 万实战 → 2.9」是约数；精确值 1 + 1.5 + 0.43 = 2.93。
	got = classicEquipMul(150, 43_000_000)
	if math.Abs(got-2.93) > 1e-9 {
		t.Errorf("装备实战加成 = %.6f，应为 2.93（原文约数 2.9）", got)
	}
}

// 装备+实战倍率里，实战虚拟装备攻 = combat/1e7*10：每 1000 万 = +10 → 倍率 +0.1。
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
	atk := classicTotalAtk(classicAtkInput{
		SkillLevel: 81, Coef: 0.383,
		BaseSkill: 100, BasicInner: 90,
		WeaponAtk: 150, Combat: 43_000_000, StateMul: 1,
	})
	want := 203541.903 * 1.29 * 2.93
	if math.Abs(atk-want) > 0.01 {
		t.Errorf("攻击总值 %.3f，期望 %.3f", atk, want)
	}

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

// 状态倍率 ≤0 时按 1 处理（防止零值输入把攻击/防御归零）。
func TestClassicStateMulInvalidFallsBackToOne(t *testing.T) {
	in := classicAtkInput{SkillLevel: 10, Coef: 0.2, BaseSkill: 10, StateMul: 0}
	got := classicTotalAtk(in)
	if math.Abs(got-classicTotalAtk(classicAtkInput{SkillLevel: 10, Coef: 0.2, BaseSkill: 10, StateMul: 1})) > 1e-9 {
		t.Error("StateMul=0 应等价于 1")
	}
}

// 端到端接入测试：applyBattleHit 必须走实战压制模型。
// 用「玩家实战远低于怪 ⇒ 下限 1」这条与配置无关的行为做钉子。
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
	// 怪 38127 实战 1200 ⇒ 压制极小 ⇒ 下限 1。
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

// 基础武功等级只看玩家「学会的等级」，与装备/灯笼无关（用户定案）。
func TestClassicBaseSkillFromLearnedSkills(t *testing.T) {
	tables := loadTestTables(t)

	// 场景 1：只学了基本刀法 37 级，即使灯笼里插的是剑法也不影响。
	c := &Conn{evState: jyevents.NewState()}
	c.evState.Skills[8001] = 37
	c.evState.Attrs[equipAttrKey(5)] = 2113
	if got := classicBaseSkillOf(c, tables); got != 37 {
		t.Errorf("只学刀法 37 级 → 应得 37，实际 %v", got)
	}

	// 场景 2：学了多门，取最高。
	c.evState.Skills[8003] = 55
	c.evState.Skills[8012] = 42
	if got := classicBaseSkillOf(c, tables); got != 55 {
		t.Errorf("学了 37/55/42 → 应取最高 55，实际 %v", got)
	}

	// 场景 3：全没学 → 固定兜底 10。
	c2 := &Conn{evState: jyevents.NewState()}
	c2.evState.Attrs[equipAttrKey(5)] = 3924
	if got := classicBaseSkillOf(c2, tables); got != classicDefaultBaseSkill {
		t.Errorf("没学基础武功 → 兜底 %v，实际 %v", float64(classicDefaultBaseSkill), got)
	}
}

// 基础武功的 W（攻系数）来自玩家练得最高的那门基础武功；与装备无关。
func TestClassicAtkCoefIgnoresEquipment(t *testing.T) {
	tables := loadTestTables(t)
	c := &Conn{evState: jyevents.NewState()}
	c.evState.Skills[8005] = 60             // 基本棍法 60 级（表里攻列 200）
	c.evState.Attrs[equipAttrKey(5)] = 2113 // 灯笼插剑法，不应影响

	got := classicAtkCoefOf(c, tables)
	want := 200.0 * classicCoefScale
	if got != want {
		t.Errorf("W 应为基础武功攻系数 %v，实际 %v", want, got)
	}
}

// d7Args 造一条 C→S 0xD7（28B），只填 classic 用到的 eid/type/招式编号字段。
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

// 0xD7 上报基础武功时，T/W/BaseSkill 必须同源同门。
func TestClassicAttackInputPrefersReportedBaseSkill(t *testing.T) {
	tables := jydata.NewTables()
	tables.Skills[8001] = &jydata.SkillCoef{ID: 8001, Attack: 500}
	tables.Skills[8012] = &jydata.SkillCoef{ID: 8012, Attack: 300}

	c := &Conn{
		evState:         jyevents.NewState(),
		battleSkillNo:   801201,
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

// 门派/绝技(03)、内功(AE) 不能污染 T/W，必须回退到已学基础武功里的最高等级。
func TestClassicAttackInputRejectsNonBaseReportedSkill(t *testing.T) {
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
