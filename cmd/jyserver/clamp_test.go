package main

import "testing"

// 称号超长时不能中止整个场景：0x40 里保留全名，0x02 窗口里截断。
// 这个 bug 曾导致「一个 NPC 称号过长 → 3 个 NPC 全部没下发」。
func TestLongTitleDoesNotAbortScene(t *testing.T) {
	defs := []npcDef{
		{ID: 1, Map: 2801, X: 100, Y: 100, Name: "\xB3\xA2\xB9\x74", Title: "\xAB\x4C\xA4\xA7\xA4\x6A\xAA\xCC"},         // 郭靖 / 俠之大者（8 字节，OK）
		{ID: 2, Map: 2801, X: 140, Y: 100, Name: "\xB6\xC0\xBB\x54", Title: "\xB3\xCC\xB7\x52\xB9\x74\xAD\xF4\xAD\xF4"}, // 黃蓉 / 10 字节称号（超长）
	}
	p40, p02, err := buildScenePackets(defs)
	if err != nil {
		t.Fatalf("不应因为称号过长而失败: %v", err)
	}
	if len(p40) == 0 || len(p02) != 2*96 {
		t.Fatalf("两个实体都要下发：0x40=%d 字节 0x02=%d 字节", len(p40), len(p02))
	}
}

// clampBig5 只按偶数截断。
func TestClampBig5(t *testing.T) {
	cases := []struct {
		in   string
		n    int
		want string
	}{
		{"abcdef", 4, "abcd"},
		{"abcd", 4, "abcd"},
		{"ab", 4, "ab"},
		{"abcdefghij", 8, "abcdefgh"},
	}
	for _, c := range cases {
		if got := clampBig5(c.in, c.n); got != c.want {
			t.Errorf("clampBig5(%q,%d)=%q，期望 %q", c.in, c.n, got, c.want)
		}
	}
}
