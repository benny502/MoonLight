package jyevents

// 2026-12-09 定案：验证: 指令的语义按私服 事件程序.ecode 对齐。
// 决定性证据：全表 82 条「验证:X 后发放同一 X」、0 条「验证:X 后消耗 X」。
// 标记/物品要求身上【没有】，时间/实战要求数值够，门派是离散等值。

import "testing"

func TestCondSemantics(t *testing.T) {
	st := NewState()
	st.Attrs["时间"] = 200
	st.Attrs["实战"] = 2000

	cases := []struct {
		name string
		arg  string
		want bool
	}{
		// 标记：没有才通过（一次性任务防重）
		{"标记-没有时通过", "标记:51392", true},
		// 物品：没有才通过
		{"物品-没有时通过", "物品:33449", true},
		// 门派：离散 ID，等值
		{"门派-无门派匹配0", "门派:0", true},
		{"门派-无门派不匹配33", "门派:33", false},
		// 时间/实战：数值 >= 阈值
		{"时间-够", "时间:100", true},
		{"实战-够", "实战:1000", true},
	}
	for _, tc := range cases {
		a, ok := ParseAction("验证:" + tc.arg)
		if !ok {
			t.Fatalf("%s: 解析失败", tc.name)
		}
		got, _ := st.Cond(a)
		if got != tc.want {
			t.Fatalf("%s: 期望 %v，实际 %v", tc.name, tc.want, got)
		}
	}

	// 有标记/物品时必须拒绝
	st.Marks[51392] = 1
	st.Items[33449] = 1
	for _, tc := range []struct {
		name string
		arg  string
	}{
		{"标记-有时拒绝", "标记:51392"},
		{"物品-有时拒绝", "物品:33449"},
	} {
		a, _ := ParseAction("验证:" + tc.arg)
		if got, _ := st.Cond(a); got {
			t.Fatalf("%s: 应拒绝，实际通过", tc.name)
		}
	}

	// 门派设为 33 后，验证:门派:33 应通过，验证:门派:0 应拒绝
	st.Attrs["门派"] = 33
	for _, tc := range []struct {
		arg  string
		want bool
	}{{"门派:33", true}, {"门派:0", false}} {
		a, _ := ParseAction("验证:" + tc.arg)
		if got, _ := st.Cond(a); got != tc.want {
			t.Fatalf("门派=33 时验证 %s：期望 %v，实际 %v", tc.arg, tc.want, got)
		}
	}

	// 数值不足时拒绝
	st2 := NewState()
	st2.Attrs["时间"] = 50
	st2.Attrs["实战"] = 100
	for _, tc := range []struct {
		arg  string
		want bool
	}{{"时间:100", false}, {"实战:1000", false}} {
		a, _ := ParseAction("验证:" + tc.arg)
		if got, _ := st2.Cond(a); got != tc.want {
			t.Fatalf("验证 %s：期望 %v，实际 %v", tc.arg, tc.want, got)
		}
	}
}

// 「新手点点明」8105/238 = 验证:物品:33449;物品:33433:1。
// 未持结业证书应发 33433；持有结业证书应被守卫拒绝。
func TestNewbiePointEventGuard(t *testing.T) {
	sc, err := LoadFile("../../cmd/jyserver/data/事件.csv")
	if err != nil {
		t.Skipf("事件表路径不可用: %v", err)
	}
	e, ok := sc.Get(8105, 238)
	if !ok {
		t.Fatal("找不到 8105/238")
	}

	st := NewState()
	r, err := st.Run(e)
	if err != nil {
		t.Fatalf("未持证书应通过守卫并发物品，实际 %v (%s)", err, r.Guard)
	}
	if st.Items[33433] != 1 {
		t.Fatalf("应发 33433×1，实际 %d", st.Items[33433])
	}

	st2 := NewState()
	st2.Items[33449] = 1
	r2, err := st2.Run(e)
	if err != ErrGuard {
		t.Fatalf("持有结业证书应被守卫拒绝，实际 err=%v (%s)", err, r2.Guard)
	}
	if st2.Items[33433] != 0 {
		t.Fatalf("守卫拒绝后不应发物品，实际 %d", st2.Items[33433])
	}
}
