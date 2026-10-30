package main

import "testing"

// 探针必须按顺序循环，且关闭时不返回载荷。
func TestNextProbe88(t *testing.T) {
	oldProbe := reply88Probe
	defer func() { reply88Probe = oldProbe; reply88Mu.Lock(); reply88Idx = 0; reply88Mu.Unlock() }()

	reply88Probe = false
	if p, idx := nextProbe88(); p != nil || idx != -1 {
		t.Fatalf("关闭探针时应返回 nil/-1，得到 %v/%d", p, idx)
	}

	reply88Probe = true
	reply88Mu.Lock()
	reply88Idx = 0
	reply88Mu.Unlock()
	for i := 0; i < len(probe88)+2; i++ {
		p, idx := nextProbe88()
		if idx != i {
			t.Fatalf("第 %d 次调用索引应为 %d，实际 %d", i, i, idx)
		}
		want := probe88[i%len(probe88)]
		if len(p) != len(want) {
			t.Fatalf("第 %d 个载荷长度应为 %d，实际 %d", i, len(want), len(p))
		}
		for j := range want {
			if p[j] != want[j] {
				t.Fatalf("第 %d 个载荷内容不符：%x vs %x", i, p, want)
			}
		}
	}
}

// 官服实测载荷必须在探针表里作为基线存在。
func TestProbe88ContainsOfficialBaseline(t *testing.T) {
	want := []byte{0x01, 0x00, 0x00, 0x00, 0x00, 0x00}
	got := probe88[0]
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("probe88[0] 应为官服原样 %x，实际 %x", want, got)
		}
	}
	// 必须包含 TextMrg 起始 id 10001 的候选（0x2711）
	found := false
	for _, p := range probe88 {
		if len(p) == 6 && p[1] == 0x11 && p[2] == 0x27 {
			found = true
		}
	}
	if !found {
		t.Fatal("探针表里应包含 u32 id=10001 的候选")
	}
}
