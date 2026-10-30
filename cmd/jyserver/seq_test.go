package main

import "testing"

// 「点一次播一组」必须严格按顺序推进，越界后不再返回。
func TestNextSeqDramaAdvances(t *testing.T) {
	oldSeq, oldList := setup.dramaSeq, setup.drama
	defer func() { setup.dramaSeq, setup.drama = oldSeq, oldList }()

	setup.drama = []dramaGroup{
		{Group: 0, Title: "第一组", Nodes: []dramaNode{{Text: "甲"}}},
		{Group: 1, Title: "第二组", Nodes: []dramaNode{{Text: "乙"}}},
	}
	setup.dramaSeq = 0

	c := &Conn{dramaSeqIdx: -1}
	for want := 0; want < 2; want++ {
		g, idx, ok := c.nextSeqDrama()
		if !ok || idx != want {
			t.Fatalf("第 %d 次应返回组 %d，实际 ok=%v idx=%d", want+1, want, ok, idx)
		}
		if g.Group != want {
			t.Fatalf("组号不符: %d", g.Group)
		}
	}
	if _, _, ok := c.nextSeqDrama(); ok {
		t.Fatal("越界后应返回 ok=false")
	}

	// 从中间开始
	setup.dramaSeq = 1
	c2 := &Conn{dramaSeqIdx: -1}
	if _, idx, ok := c2.nextSeqDrama(); !ok || idx != 1 {
		t.Fatalf("起始组号应为 1，实际 ok=%v idx=%d", ok, idx)
	}

	// 关闭时什么都不播
	setup.dramaSeq = -1
	c3 := &Conn{dramaSeqIdx: -1}
	if _, _, ok := c3.nextSeqDrama(); ok {
		t.Fatal("关闭 drama-seq 时不应返回剧情")
	}
}
