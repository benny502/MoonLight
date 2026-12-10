package jyevents

// 2026-12-09 定案：验证: 指令的语义按私服 事件程序.ecode 对齐。
// 决定性证据：全表 82 条「验证:X 后发放同一 X」、0 条「验证:X 后消耗 X」。
// 标记/物品要求身上【没有】，时间/实战要求数值够，门派是离散等值。

import (
	"strings"
	"testing"
)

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

// 标记被 `标记:X:-1` 清掉后，验证:标记:X 必须重新通过。
//
// 数据里清标记写的是 -1（如 9514/2 的 标记:33468:-1），落库值是 -1 而不是 0；
// 私服判 `查询身上标记 > 0` 才拒绝，所以 -1 算「没有」。
// 若这里写成 == 0，给「新手点点明」发斧头的那条事件补上守卫后，交完任务就永久接不了。
func TestCondMarkNegativeMeansAbsent(t *testing.T) {
	st := NewState()
	a, _ := ParseAction("验证:标记:33468")

	// 先按数据真实写法清一次标记（-1），再跑守卫。
	clr, _ := ParseAction("标记:33468:-1")
	if _, err := st.Run(&Event{Actions: []Action{clr}}); err != nil {
		t.Fatalf("清除标记不该报错: %v", err)
	}
	if got, _ := st.Cond(a); !got {
		t.Fatalf("标记被置 -1 后应视为「没有」，验证应通过，实际被拒（值 %d）", st.Marks[33468])
	}

	// 置 1 后必须拒绝。
	set, _ := ParseAction("标记:33468:1")
	if _, err := st.Run(&Event{Actions: []Action{set}}); err != nil {
		t.Fatalf("置标记不该报错: %v", err)
	}
	if got, _ := st.Cond(a); got {
		t.Fatalf("标记=1 时应拒绝，实际通过")
	}
}

// 「新手点点明」发新手斧头/种子那条必须是一次性的：连点两次只发一份，
// 交完任务（标记被清成 -1）后可以再领 —— 这是「领种子→种地→交收成」的循环。
//
// 2026-12-10 实机：9514/4 原来没有 验证: 守卫，每点一次都给一把斧头 + 10 个种子。
// 同任务在 8000/462 上本来就写了 `验证:标记:33470;`，是原表漏了 7 行。
func TestNewbieFarmStarterGuard(t *testing.T) {
	sc, err := LoadFile("../../cmd/jyserver/data/事件.csv")
	if err != nil {
		t.Skipf("事件表路径不可用: %v", err)
	}
	e, ok := sc.Get(9514, 4)
	if !ok {
		t.Fatal("找不到 9514/4")
	}

	st := NewState()
	if _, err := st.Run(e); err != nil {
		t.Fatalf("第一次应能领到斧头和种子: %v", err)
	}
	if st.Items[45014] != 1 || st.Items[44201] != 10 {
		t.Fatalf("应发 45014×1 + 44201×10，实际 %d / %d", st.Items[45014], st.Items[44201])
	}

	// 第二次点同一个选项必须被守卫挡住，不能再发。
	if _, err := st.Run(e); err != ErrGuard {
		t.Fatalf("标记已在，第二次应被守卫拒绝，实际 err=%v", err)
	}
	if st.Items[45014] != 1 || st.Items[44201] != 10 {
		t.Fatalf("守卫拒绝后不该再发，实际 %d / %d", st.Items[45014], st.Items[44201])
	}

	// 交任务把标记清成 -1 之后，应该又能领（循环）。
	clr, _ := ParseAction("标记:33468:-1")
	if _, err := st.Run(&Event{Actions: []Action{clr}}); err != nil {
		t.Fatalf("清标记不该报错: %v", err)
	}
	if _, err := st.Run(e); err != nil {
		t.Fatalf("交完任务应可再领，实际 %v", err)
	}
	if st.Items[45014] != 2 {
		t.Fatalf("第二轮应再发一把斧头，实际 %d", st.Items[45014])
	}
}

// 所有发新手斧头的事件都必须带 验证: 守卫（原表漏了 7 行，只剩 8000/462 是对的）。
func TestNewbieAxeEventsAllGuarded(t *testing.T) {
	sc, err := LoadFile("../../cmd/jyserver/data/事件.csv")
	if err != nil {
		t.Skipf("事件表路径不可用: %v", err)
	}
	var checked int
	for _, k := range sc.Order() {
		e, _ := sc.Get(k.MapID, k.EventID)
		if e == nil || !strings.Contains(e.RawResult, "物品:45014:1") &&
			!strings.Contains(e.RawResult, "物品:45010:1") {
			continue
		}
		checked++
		if !strings.HasPrefix(strings.TrimSpace(e.RawResult), "验证:标记:") {
			t.Fatalf("%d/%d 发新手斧头却没有 验证: 守卫：%s", k.MapID, k.EventID, e.RawResult)
		}
	}
	if checked < 8 {
		t.Fatalf("只找到 %d 条发斧头的事件，预期至少 8 条", checked)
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

// 新手点点明交任务（9514/2）用已有条件表达「必须带着标记来交」：
//   - 正向条件走「需要条件」列：标记:33468:1（Event.Check 已支持）
//   - 反向条件走结果里的 验证:物品:33442：交完会发 33442，持有就不能再交
//
// 不新增验证类型，避免把自造语义混进私服脚本格式。
func TestNewbieTurnInUsesExistingConditions(t *testing.T) {
	sc, err := LoadFile("../../cmd/jyserver/data/事件.csv")
	if err != nil {
		t.Skipf("事件表路径不可用: %v", err)
	}
	e, ok := sc.Get(9514, 2)
	if !ok {
		t.Fatal("找不到 9514/2")
	}
	if !strings.Contains(e.NeedCond, "标记:33468:1") {
		t.Fatalf("9514/2 需要条件应为 标记:33468:1，实际 %q", e.NeedCond)
	}
	if !strings.Contains(e.RawResult, "验证:物品:33442") {
		t.Fatalf("9514/2 应有反向守卫 验证:物品:33442，实际 %q", e.RawResult)
	}

	// 带着标记、够 3 个稻米、没有交任务凭证 → 条件都通过。
	st := NewState()
	st.Marks[33468] = 1
	st.Items[33441] = 1
	st.Items[44206] = 3
	if ok, why := e.Check(CondCtx{Marks: map[uint32]int32{33468: 1}}); !ok {
		t.Fatalf("持有标记应通过需要条件，实际 %s", why)
	}
	if _, err := st.Run(e); err != nil {
		t.Fatalf("未持 33442 应通过守卫，实际 %v", err)
	}

	// 标记被清掉（-1）后不能再交。
	if ok, _ := e.Check(CondCtx{Marks: map[uint32]int32{33468: -1}}); ok {
		t.Fatal("标记已清（-1）时不应通过需要条件")
	}

	// 稻米不足时，扣减本身就是条件：整条事件不执行，凭证也不发。
	stShort := NewState()
	stShort.Marks[33468] = 1
	stShort.Items[33441] = 1
	stShort.Items[44206] = 2
	if _, err := stShort.Run(e); err != ErrGuard {
		t.Fatalf("稻米只有 2 个应被拒绝，实际 err=%v", err)
	}
	if stShort.Marks[33468] != 1 || stShort.Items[33442] != 0 {
		t.Fatal("稻米不足时不应清标记或发凭证")
	}

	// 已领过交任务凭证（33442）说明交过了，反向守卫要挡住重复点击。
	st2 := NewState()
	st2.Marks[33468] = 1
	st2.Items[33441] = 1
	st2.Items[44206] = 3
	st2.Items[33442] = 1
	if _, err := st2.Run(e); err != ErrGuard {
		t.Fatalf("持有 33442 应被反向守卫拒绝，实际 err=%v", err)
	}
	if st2.Items[33442] != 1 || st2.Marks[33468] != 1 {
		t.Fatal("守卫拒绝后不应改动标记或物品")
	}
}
