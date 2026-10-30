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
	// 先满足 验证:标记:51392
	st.Marks[51392] = 1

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

// 守卫不满足时必须中止
func TestGuardBlocks(t *testing.T) {
	sc := loadTestScript(t)
	e, ok := sc.Get(8, 11)
	if !ok {
		t.Fatal("找不到事件")
	}
	st := NewState() // 没有标记 51392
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
		// 预置所有标记与属性，让守卫尽量通过
		for _, a := range e.Actions {
			if a.Kind == "验证" && len(a.Args) >= 2 {
				if a.Args[0] == "标记" {
					st.Marks[atoi(a.Args[1])] = 1
				} else {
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
