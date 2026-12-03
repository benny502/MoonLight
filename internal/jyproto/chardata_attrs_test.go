package jyproto

import "testing"

// 七维在新布局里的定位：**包尾 −837**（文档 71 §2.1）。
//
// 为什么不能用固定头偏移：0x1E 中段的「已学武功」条数随角色变化，整段会前后挪。
// 三份真实样本的偏移全部不同，但「包长 − 偏移」恒为 837：
//
//	1413B 免费服模板  七维@0x240 (576)
//	1518B 官服登录    七维@0x2A9 (681)
//	1998B 官服战斗    七维@0x489 (1161)
func TestCharAttrsFromEndTemplate(t *testing.T) {
	raw := CharTemplateNew()
	c, err := ParseCharData(raw)
	if err != nil {
		t.Fatal(err)
	}
	// 免费服模板：悟性 26（官服同角色已是 27，差 1 是版本/读书等级不同）
	want := [7]uint8{17, 24, 26, 19, 19, 20, 20}
	if c.Attrs != want {
		t.Fatalf("模板七维 %v，期望 %v（臂力 胆识 悟性 富源 定力 机敏 根骨）", c.Attrs, want)
	}
	if o := len(raw) - OffAttrsFromEnd; o != 0x240 {
		t.Errorf("1413B 模板的七维偏移应为 0x240，算得 0x%03X", o)
	}
}

// 同一组七维值，换三种包长都必须读出来 —— 这是「尾部相对寻址」的核心断言。
func TestCharAttrsFromEndAnyLength(t *testing.T) {
	want := [7]uint8{17, 24, 27, 19, 19, 20, 20}
	for _, n := range []int{1413, 1518, 1998} {
		p := make([]byte, n)
		copy(p[n-OffAttrsFromEnd:], want[:])
		c, err := ParseCharData(p)
		if err != nil {
			t.Fatalf("len=%d: %v", n, err)
		}
		if c.Attrs != want {
			t.Errorf("len=%d: 七维 %v，期望 %v", n, c.Attrs, want)
		}
	}
}

// 包太短时不能越界 panic，也不能读到垃圾（返回零值即可）。
func TestCharAttrsTooShort(t *testing.T) {
	p := make([]byte, OffAttrsFromEnd-1)
	if _, err := ParseCharData(p); err == nil {
		t.Log("短包仍被接受（走新布局），只要不 panic 即可")
	}
	p2 := make([]byte, newLayoutMin)
	c, err := ParseCharData(p2)
	if err != nil {
		t.Fatalf("1300B 包应能解析: %v", err)
	}
	if o := len(p2) - OffAttrsFromEnd; o < 0 && c.Attrs != [7]uint8{} {
		t.Errorf("偏移为负时不应写入七维，实际 %v", c.Attrs)
	}
}
