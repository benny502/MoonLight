package main

// 文档 72 §37：拜师/学武类收费只看**标记**，不看门派字段。
//
// 背景：事件表里 2824/5（蒋从良「我想跟师父学武」）原本写的是
//   2824,,5,,2,无门派,标记:50564:1,属:金钱:-300;标记:50564:1,1
// 但服务端 CondCtx 从未传入 Sect（门派恒为 0），"无门派"条件永远为真、形同虚设，
// 真正拦住重复收费的只有排斥条件「标记:50564:1」。
//
// 用户 18:43 的判断：是否扣费只跟「有没有标记」有关，不该判断门派。
// 据此把 need 列的「无门派」清空，收费判定变成纯粹的「无 50564 才收，有就跳过」。
//
// 这两个测试钉住该行为：有标记→跳过；无标记→收费并写入标记。

import (
	"testing"

	"jyserver/internal/jyevents"
)

// 用真实事件表加载，确认 2824/5 已不含门派条件、只剩标记排斥。
func TestPaidEventHasNoSectCondition(t *testing.T) {
	sc, err := jyevents.LoadFile("data/事件.csv")
	if err != nil {
		t.Fatalf("载入事件表失败: %v", err)
	}
	e, ok := sc.Get(2824, 5)
	if !ok {
		t.Fatalf("事件表应含 (2824,5)")
	}
	if e.NeedCond != "" {
		t.Fatalf("(2824,5) 的 need 条件应为空（不再判断门派），实际 %q", e.NeedCond)
	}
	if e.ExclCond != "标记:50564:1" {
		t.Fatalf("(2824,5) 排斥条件应为「标记:50564:1」，实际 %q", e.ExclCond)
	}
}

// 纯标记判定：无 50564 → 通过（收费）；有 50564 → 排斥命中（跳过）。
// 关键：Sect 传任何值都不影响结果——门派不参与判断。
func TestPaidEventJudgedByMarkOnly(t *testing.T) {
	sc, err := jyevents.LoadFile("data/事件.csv")
	if err != nil {
		t.Fatalf("载入事件表失败: %v", err)
	}
	e, ok := sc.Get(2824, 5)
	if !ok {
		t.Fatalf("事件表应含 (2824,5)")
	}

	// 无标记：应该通过，且无论门派填什么都通过。
	for _, sect := range []int32{0, 1, 99} {
		pass, why := e.Check(jyevents.CondCtx{Money: 100000, Marks: map[uint32]int32{}, Sect: sect})
		if !pass {
			t.Fatalf("无 50564 标记时应通过收费（Sect=%d），却被拦：%s", sect, why)
		}
	}

	// 有标记：应该被排斥条件拦住，同样与门派无关。
	for _, sect := range []int32{0, 1, 99} {
		pass, _ := e.Check(jyevents.CondCtx{Money: 100000, Marks: map[uint32]int32{50564: 1}, Sect: sect})
		if pass {
			t.Fatalf("已有 50564 标记时不该再收费（Sect=%d），却通过了", sect)
		}
	}
}
