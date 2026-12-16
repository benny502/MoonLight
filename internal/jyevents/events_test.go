package jyevents

import (
	"strings"
	"testing"
)

func loadTestScript(t *testing.T) *Script {
	t.Helper()
	sc, err := LoadFile("testdata/events.csv")
	if err != nil {
		t.Fatalf("载入失败: %v", err)
	}
	return sc
}

func TestLoadCount(t *testing.T) {
	sc := loadTestScript(t)
	if sc.Len() < 10000 {
		t.Fatalf("事件数太少: %d", sc.Len())
	}
	t.Logf("载入事件 %d 条，跳过 %d 行", sc.Len(), sc.Bad())
}

func TestParseAction(t *testing.T) {
	a, ok := ParseAction("标记:50528:1")
	if !ok || a.Kind != "标记" || len(a.Args) != 2 ||
		a.Args[0] != "50528" || a.Args[1] != "1" {
		t.Fatalf("解析错误: %+v", a)
	}
}

// 例 1：交物品换奖励（地图 8 / 事件 11 / type=3）
func TestEventGiveReward(t *testing.T) {
	sc := loadTestScript(t)
	e, ok := sc.Get(8, 11)
	if !ok {
		t.Fatal("找不到地图8事件11")
	}
	t.Logf("事件: 名称=%q type=%d 指令数=%d", e.Name, e.Type, len(e.Actions))

	st := NewState()
	// 验证:标记:51392 = 身上【没有】51392 才能领（一次性任务防重）。
	// 新号默认无标记，直接满足；不要再手工置位。

	r, err := st.Run(e)
	if err != nil {
		t.Fatalf("执行失败: %v (%s)", err, r.Guard)
	}
	for _, line := range r.Applied {
		t.Logf("  %s", line)
	}
	if st.Items[28007] != 6 || st.Items[28048] != 2 {
		t.Fatalf("奖励物品不对: %v", st.Items)
	}
	if st.Marks[51392] != 1 {
		t.Fatalf("完成标记未置位")
	}
	if st.Attrs["名声"] != 20 || st.Attrs["历练"] != 20 {
		t.Fatalf("属性不对: %v", st.Attrs)
	}
}

// 守卫不满足时必须中止：身上【已有】防重标记就不该再领。
func TestGuardBlocks(t *testing.T) {
	sc := loadTestScript(t)
	e, ok := sc.Get(8, 11)
	if !ok {
		t.Fatal("找不到事件")
	}
	st := NewState()
	st.Marks[51392] = 1 // 已领过 → 验证:标记:51392 不通过
	r, err := st.Run(e)
	if err != ErrGuard {
		t.Fatalf("应当在守卫处中止，实际 err=%v", err)
	}
	if len(st.Items) != 0 {
		t.Fatalf("守卫失败却发了物品: %v", st.Items)
	}
	t.Logf("正确中止于: %s", r.Guard)
}

// 例 2：学武学（地图 92 / 事件 1 / 辟邪剑法）
func TestEventLearnSkill(t *testing.T) {
	sc := loadTestScript(t)
	e, ok := sc.Get(92, 1)
	if !ok {
		t.Skip("该事件不存在")
	}
	st := NewState()
	st.Items[31063] = 5
	r, err := st.Run(e)
	if err != nil {
		t.Fatalf("执行失败: %v (%s)", err, r.Guard)
	}
	for _, line := range r.Applied {
		t.Logf("  %s", line)
	}
	if st.Skills[3810] != 1 {
		t.Fatalf("未学会武学 3810: %v", st.Skills)
	}
}

// 统计：把全部事件跑一遍，看有多少指令是未实现的
func TestRunAllCollectUnknown(t *testing.T) {
	sc := loadTestScript(t)
	unknown := map[string]int{}
	guardBlocked := 0
	ran := 0
	for _, k := range sc.order {
		e := sc.events[k]
		st := NewState()
		// 2026-12-09 语义反转后：验证:标记/物品 要求身上【没有】，
		// 新 State 默认就满足；数值类（时间/实战/门派）仍需预置到阈值。
		for _, a := range e.Actions {
			if a.Kind == "验证" && len(a.Args) >= 2 {
				switch a.Args[0] {
				case "标记", "标记2", "物品":
					// 保持为空：没有才通过
				default:
					st.Attrs[a.Args[0]] = atoi(a.Args[1])
				}
			}
		}
		r, err := st.Run(e)
		ran++
		if err != nil {
			guardBlocked++
			continue
		}
		for _, u := range r.Unknown {
			unknown[u]++
		}
	}
	t.Logf("已执行 %d 条事件，其中守卫拦截 %d 条", ran, guardBlocked)
	if len(unknown) > 0 {
		t.Logf("未实现的指令（去重后 %d 种）:", len(unknown))
		n := 0
		for u, c := range unknown {
			if n >= 12 {
				break
			}
			t.Logf("  %-24s ×%d", strings.TrimSpace(u), c)
			n++
		}
	}
}

// S1：反向 指令静态定案 —— 22 条全为 `反向:0:0`，命中后置门派反向标记。
// 反编译证据：sf_6b_FUN_0063be2f.c:3022 比较 DAT_00cb2ee8（GBK"反向"），
// 命中后写 DAT_00dd8518[门派ID-1].field_1000 = 1。
func TestReverseInstruction(t *testing.T) {
	// 合成指令
	st := NewState()
	r, err := st.Run(&Event{Actions: []Action{{Kind: "反向", Args: []string{"0", "0"}}}})
	if err != nil {
		t.Fatalf("执行失败: %v", err)
	}
	if len(r.Unknown) != 0 {
		t.Fatalf("反向不应进 Unknown: %v", r.Unknown)
	}
	if st.Attrs["反向"] != 1 {
		t.Fatalf("反向标记未置位: %v", st.Attrs)
	}

	// 真实事件 101/4：`反向:0:0`
	sc := loadTestScript(t)
	e, ok := sc.Get(101, 4)
	if !ok {
		t.Fatal("找不到地图101事件4")
	}
	st2 := NewState()
	r2, err := st2.Run(e)
	if err != nil {
		t.Fatalf("执行真实事件失败: %v", err)
	}
	if len(r2.Unknown) != 0 || st2.Attrs["反向"] != 1 {
		t.Fatalf("真实反向事件未生效: applied=%v unknown=%v attrs=%v",
			r2.Applied, r2.Unknown, st2.Attrs)
	}
}

// S1：输 指令 —— 唯一一条 3304/116 `输:金钱:-500`，语义为属性增量（负数为扣除）。
func TestLoseInstruction(t *testing.T) {
	st := NewState()
	r, err := st.Run(&Event{Actions: []Action{{Kind: "输", Args: []string{"金钱", "-500"}}}})
	if err != nil {
		t.Fatalf("执行失败: %v", err)
	}
	if len(r.Unknown) != 0 {
		t.Fatalf("输不应进 Unknown: %v", r.Unknown)
	}
	if st.Attrs["金钱"] != -500 {
		t.Fatalf("扣钱未生效: %v", st.Attrs)
	}

	// 真实事件 3304/116
	sc := loadTestScript(t)
	e, ok := sc.Get(3304, 116)
	if !ok {
		t.Fatal("找不到地图3304事件116")
	}
	st2 := NewState()
	r2, err := st2.Run(e)
	if err != nil {
		t.Fatalf("执行真实事件失败: %v", err)
	}
	if len(r2.Unknown) != 0 || st2.Attrs["金钱"] != -500 {
		t.Fatalf("真实输事件未生效: applied=%v unknown=%v attrs=%v",
			r2.Applied, r2.Unknown, st2.Attrs)
	}
}

// 基本:基本内功:500 必须映射到基本武功 8006 的熟练度键（熟练度_8006），
// 不能再写成 Attrs["基本内功"] 这种客户端不认识的假属性。
func TestBasicSkillInstruction(t *testing.T) {
	st := NewState()
	r, err := st.Run(&Event{Actions: []Action{{Kind: "基本", Args: []string{"基本内功", "500"}}}})
	if err != nil {
		t.Fatalf("执行失败: %v", err)
	}
	if len(r.Unknown) != 0 {
		t.Fatalf("基本不应进 Unknown: %v", r.Unknown)
	}
	if st.Attrs["熟练度_8006"] != 500 {
		t.Fatalf("熟练度_8006 应 +500，实际 %d（attrs=%v）", st.Attrs["熟练度_8006"], st.Attrs)
	}
	if _, bad := st.Attrs["基本内功"]; bad {
		t.Fatalf("不应再写假属性 基本内功: %v", st.Attrs)
	}
	if len(r.Changes) != 1 || r.Changes[0].Domain != "basic" ||
		r.Changes[0].Key != "8006" || r.Changes[0].Delta != 500 {
		t.Fatalf("应产出 basic 域变更: %+v", r.Changes)
	}

	// 真实事件 5101/10：基本:基本内功:500
	sc := loadTestScript(t)
	e, ok := sc.Get(5101, 10)
	if !ok {
		t.Fatal("找不到地图5101事件10")
	}
	st2 := NewState()
	if _, err := st2.Run(e); err != nil {
		t.Fatalf("执行真实事件失败: %v", err)
	}
	if st2.Attrs["熟练度_8006"] != 500 {
		t.Fatalf("5101/10 应使熟练度_8006=500，实际 %d", st2.Attrs["熟练度_8006"])
	}
}

// 基本武功名 → ID 映射必须与私服 事件程序.ecode:842-1104 的 16 个分支一致。
func TestBasicSkillIDMapping(t *testing.T) {
	cases := map[string]int{
		"基本刀法": 8001, "基本枪法": 8002, "基本剑法": 8003, "基本鞭法": 8004,
		"基本棍法": 8005, "基本内功": 8006, "基本刺术": 8007, "基本身法": 8008,
		"基本毒术": 8009, "基本医术": 8010, "基本阵法": 8011, "搏击格斗": 8012,
		"闪躲纵跃": 8013, "基本暗器": 8014, "拆招卸力": 8015, "读书识字": 8017,
	}
	for name, want := range cases {
		got, ok := BasicSkillID(name)
		if !ok || got != want {
			t.Errorf("BasicSkillID(%q) = %d,%v，期望 %d,true", name, got, ok, want)
		}
	}
}
