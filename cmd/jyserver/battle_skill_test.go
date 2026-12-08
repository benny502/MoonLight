package main

// 特技链路端到端接入测试（2026-12-08）。
//
// 钉住 applyBattleHitEx 的四件事：
//  1. 0xD7 上报 type=03 ⇒ 走特技公式（伤害高于同条件普攻）；
//  2. 特技按武学类型扣内力（门派 −1 / 绝技 −50）并扣杀气（绝技 −5000）；
//  3. 内力为 0 时用非基础武功 ⇒ NoInner，不扣血、由调用方回 0xEF 0x10；
//  4. 基础武功（type=02）不扣内力，与旧行为一致。

import (
	"testing"

	"jyserver/internal/jydata"
	"jyserver/internal/jyevents"
)

const testSkillMob = 38127

// newSkillBattleConn 造一个最小可用的战斗连接：一只 10 万血、实战 1200 的怪。
func newSkillBattleConn(t *testing.T, skillNo uint32, skillType byte, nei int, skills map[int]int) *Conn {
	t.Helper()

	oldTables := setup.tables
	setup.tables = &jydata.Tables{
		Skills: map[uint32]*jydata.SkillCoef{
			// 基础武功：攻 200、类型 0（不扣内力）
			8012: {ID: 8012, Type: 0, Attack: 200, MaxLevel: 150},
			// 门派武功：攻 80、类型 1（每击 −1 内力）
			3937: {ID: 3937, Type: 1, Attack: 80, MaxLevel: 200},
			// 绝技：攻 450、类型 2（每击 −50 内力、−5000 杀气）
			5508: {ID: 5508, Type: 2, Attack: 450, MaxLevel: 500},
		},
		Mobs: map[uint32]*jydata.Mob{
			testSkillMob: {ID: testSkillMob, HP: 100000, Attack: 30, Defense: 2, Combat: 1200},
		},
	}
	t.Cleanup(func() { setup.tables = oldTables })

	st := jyevents.NewState()
	st.Attrs = map[string]int{
		"实战经验":      600,
		"杀气":        9000,
		kVitNei:     nei,
		kVitNeiMax:  200,
		kVitJingMax: 260, kVitQiMax: 108, kVitShenMax: 308,
		kVitFoodMax: 100, kVitWaterMax: 100,
	}
	st.Skills = skills

	return &Conn{
		battleRoster:    []battleUnit{{EID: 0x05F675EF, Tag: battleTagEnemy, MobID: testSkillMob}},
		battleMob:       map[uint32]uint32{0x05F675EF: testSkillMob},
		battleSkillNo:   skillNo,
		battleSkillType: skillType,
		evState:         st,
		log:             &Logger{},
	}
}

// 门派武功（type=1）每击扣 1 点内力，且伤害必须高于同条件普攻。
func TestSpecialSkillDeductsOneInner(t *testing.T) {
	// 同一角色：普攻一次
	basic := newSkillBattleConn(t, 801201, 0x02, 100, map[int]int{8012: 10})
	basicRes := basic.applyBattleHitEx(0x05F675EF)
	if basicRes.Special {
		t.Fatal("type=02 基础武功不该走特技链路")
	}
	if basicRes.NeiSpent != 0 || basicRes.VitalsChanged {
		t.Errorf("基础武功不该扣内力：扣了 %d", basicRes.NeiSpent)
	}

	// 门派武功一次。注意必须同时学 8012：特技的 P 基准固定在基础武功上
	// （privateSkillBaseInputLocked），这样两条链路才共用同一个攻击力。
	school := newSkillBattleConn(t, 393701, 0x03, 100, map[int]int{8012: 10, 3937: 10})
	res := school.applyBattleHitEx(0x05F675EF)
	if !res.Special {
		t.Fatal("type=03 必须走特技链路")
	}
	if res.NeiSpent != 1 {
		t.Errorf("门派武功应扣 1 点内力，实际 %d", res.NeiSpent)
	}
	if res.Vitals.Nei != 99 {
		t.Errorf("内力应剩 99，实际 %d", res.Vitals.Nei)
	}
	if res.KillSpent != 0 {
		t.Errorf("门派武功不该扣杀气，实际 %d", res.KillSpent)
	}

	// 同 P 下特技必须高于普攻（用户 2026-12-08 14:45 的硬要求）。
	basicDmg := basicRes.MaxHP - basicRes.HP
	schoolDmg := res.MaxHP - res.HP
	if schoolDmg <= basicDmg {
		t.Errorf("特技伤害 %d 应高于普攻 %d（同条件）", schoolDmg, basicDmg)
	}
}

// TestSpecialSkillAlwaysOutscalesBasic 钉住「特技从起始点就高于普攻」。
//
// 上一版的门派武学是「低等级弱于普攻、满级才反超」，用户 2026-12-08 14:45 否决：
// 「特技的曲线必须高于普功，从起始点开始就是这样」。修法是把特技的攻击力基准
// 固定在基础武功上（privateSkillBaseInputLocked），于是特技 = 普攻 × W × gL × gC，
// 三个因子都 ≥1 ⇒ 任何等级档都严格更高。
func TestSpecialSkillAlwaysOutscalesBasic(t *testing.T) {
	cases := []struct {
		name        string
		basicLevel  int
		schoolLevel int
	}{
		{"初始 1 级", 1, 1},
		{"十级", 10, 10},
		{"满级", 150, 200},
	}
	for _, tc := range cases {
		basic := newSkillBattleConn(t, 801201, 0x02, 100, map[int]int{8012: tc.basicLevel})
		school := newSkillBattleConn(t, 393701, 0x03, 100,
			map[int]int{8012: tc.basicLevel, 3937: tc.schoolLevel})
		b := basic.applyBattleHitEx(0x05F675EF)
		s := school.applyBattleHitEx(0x05F675EF)
		bd, sd := b.MaxHP-b.HP, s.MaxHP-s.HP
		t.Logf("%s：普攻 %d / 特技 %d（%.2f 倍）", tc.name, bd, sd, float64(sd)/float64(bd))
		if sd <= bd {
			t.Errorf("%s：特技 %d 必须严格高于普攻 %d", tc.name, sd, bd)
		}
	}
}

// 绝技（type=2）每击扣 50 内力 + 5000 杀气。
func TestUltimateSkillDeductsInnerAndKill(t *testing.T) {
	c := newSkillBattleConn(t, 550801, 0x03, 120, map[int]int{5508: 300})
	res := c.applyBattleHitEx(0x05F675EF)
	if !res.Special {
		t.Fatal("绝技必须走特技链路")
	}
	if res.NeiSpent != 50 {
		t.Errorf("绝技应扣 50 点内力，实际 %d", res.NeiSpent)
	}
	if res.Vitals.Nei != 70 {
		t.Errorf("内力应剩 70，实际 %d", res.Vitals.Nei)
	}
	if res.KillSpent != 5000 || res.KillValue != 4000 {
		t.Errorf("杀气应扣 5000 剩 4000，实际扣 %d 剩 %d", res.KillSpent, res.KillValue)
	}
	// 绝技攻 450 → W=1.625，伤害必须明显高于门派武功的 0.7。
	if res.MaxHP-res.HP <= 0 {
		t.Errorf("绝技伤害应 > 0，实际 %d", res.MaxHP-res.HP)
	}
}

// 内力为 0 时用非基础武功 ⇒ 中断这一击，不扣血（私服发 0xEF <eid> 0x10）。
func TestNoInnerInterruptsSkill(t *testing.T) {
	c := newSkillBattleConn(t, 393701, 0x03, 0, map[int]int{3937: 10})
	res := c.applyBattleHitEx(0x05F675EF)
	if !res.NoInner {
		t.Fatal("内力 0 用门派武功必须判 NoInner")
	}
	if res.Hit {
		t.Error("中断的一击不该算命中")
	}
	if res.HP != 0 || res.MaxHP != 0 {
		t.Errorf("中断的一击不该产生血量结果，实际 %d/%d", res.HP, res.MaxHP)
	}
	if res.NeiSpent != 0 || res.VitalsChanged {
		t.Errorf("中断不该扣内力，实际 %d", res.NeiSpent)
	}

	// 同一角色改用基础武功：内力 0 也能打（私服基础武功不扣内）。
	basic := newSkillBattleConn(t, 801201, 0x02, 0, map[int]int{8012: 10})
	bres := basic.applyBattleHitEx(0x05F675EF)
	if bres.NoInner {
		t.Error("基础武功在内力 0 时不该被中断")
	}
	if !bres.Hit {
		t.Error("基础武功应正常命中")
	}
}

// 暴击按心法暴击列算概率、固定双倍。这里只验「暴击率 100% 时伤害正好翻倍」。
func TestSpecialSkillCritDoubles(t *testing.T) {
	// 心法 3921 攻 80、暴击列 250 ⇒ skillCritRate = 250/250×2 = 2… 不够 100。
	// 直接把暴击列拉到 25000 造出必暴，避免依赖随机种子。
	oldTables := setup.tables
	defer func() { setup.tables = oldTables }()

	mk := func(crit uint32) int32 {
		c := newSkillBattleConn(t, 393701, 0x03, 100, map[int]int{3937: 10, 3921: 100})
		setup.tables.Skills[3921] = &jydata.SkillCoef{
			ID: 3921, Type: 0, Attack: 80, Defense: 80, MaxLevel: 200,
			Crit: crit, EquipPos: "{心;}",
		}
		// 装备心法：占第 0 槽，让 privateEquipSkillLocked 能找到「心」。
		c.evState.Attrs[equipAttrKey(0)] = 3921
		res := c.applyBattleHitEx(0x05F675EF)
		return res.MaxHP - res.HP
	}

	// crit=0 ⇒ 暴击率 0 ⇒ 永不暴击；crit=25000 ⇒ 25000/250×100 = 10000 ⇒ 必暴。
	plain := mk(0)
	crit := mk(25000)
	if crit != plain*2 {
		t.Errorf("暴击伤害 %d 应为普通 %d 的两倍", crit, plain)
	}
}
