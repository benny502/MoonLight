package jyevents

import "testing"

// TestCheckMoneyAndSect 钉住「拜师」这类前置条件的判定语义。
func TestCheckMoneyAndSect(t *testing.T) {
	ctx := CondCtx{Money: 300, Marks: map[uint32]int32{}, Sect: 0}

	// 拜师：需要 300 两 且 无门派
	e := &Event{NeedCond: "金钱>=300;无门派"}
	if ok, why := e.Check(ctx); !ok {
		t.Fatalf("300 两 + 无门派 应该通过，却失败：%s", why)
	}

	// 钱不够
	ctx.Money = 299
	if ok, why := e.Check(ctx); ok {
		t.Fatalf("299 两 应该不通过，却通过了")
	} else if why == "" {
		t.Fatalf("不通过时必须给出原因")
	}

	// 钱够但已入门派
	ctx.Money = 1000
	ctx.Sect = 3
	if ok, _ := e.Check(ctx); ok {
		t.Fatalf("已入门派应该不通过")
	}

	// 排斥条件：已拜师就不能再拜
	e2 := &Event{NeedCond: "无门派", ExclCond: "标记:50564:1"}
	ctx.Sect, ctx.Money = 0, 1000
	if ok, _ := e2.Check(ctx); !ok {
		t.Fatalf("未拜师时应该通过")
	}
	ctx.Marks[50564] = 1
	if ok, why := e2.Check(ctx); ok {
		t.Fatalf("已拜师（标记=1）时应被排斥条件拒绝")
	} else if why == "" {
		t.Fatalf("排斥命中时要给原因")
	}
}

// TestCheckUnknownIsLenient 不认识的写法不能拦人（避免数据写错导致玩法全废）。
func TestCheckUnknownIsLenient(t *testing.T) {
	e := &Event{NeedCond: "某种未知语法"}
	if ok, _ := e.Check(CondCtx{}); !ok {
		t.Fatal("未知条件应放行")
	}
}
