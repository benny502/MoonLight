package main

import (
	"strings"
	"testing"

	"jyserver/internal/jyevents"
)

// 事件执行链路：查表 → 执行 → 状态真的变了。
// 用仓库自带的事件表样本（map=8, 事件 3 = 「标记:50528:1」）。
func TestRunEventChain(t *testing.T) {
	sc, err := jyevents.LoadFile("../../internal/jyevents/testdata/events.csv")
	if err != nil {
		t.Fatalf("载入事件表失败: %v", err)
	}
	if sc.Len() == 0 {
		t.Fatal("事件表为空")
	}
	e, ok := sc.Get(8, 3)
	if !ok {
		t.Fatal("样本里应有 map=8 事件=3")
	}

	st := jyevents.NewState()
	text := applyEvent(st, e)
	if strings.Contains(text, "执行失败") {
		t.Fatalf("不应失败: %s", text)
	}
	if text == "" || !strings.HasPrefix(text, "【") {
		t.Fatalf("反馈文本格式不对: %q", text)
	}
	if st.Marks[50528] != 1 {
		t.Fatalf("执行后 标记 50528 应为 1，实际 %d（反馈=%s）", st.Marks[50528], text)
	}
	t.Logf("反馈: %s", text)
}

// 同一份状态再跑一次，标记应保持（幂等写入，不报错）。
func TestRunEventTwice(t *testing.T) {
	sc, err := jyevents.LoadFile("../../internal/jyevents/testdata/events.csv")
	if err != nil {
		t.Fatal(err)
	}
	e, ok := sc.Get(8, 3)
	if !ok {
		t.Fatal("缺样本事件")
	}
	st := jyevents.NewState()
	applyEvent(st, e)
	applyEvent(st, e)
	if st.Marks[50528] != 1 {
		t.Fatalf("重复执行后仍应为 1，实际 %d", st.Marks[50528])
	}
}
