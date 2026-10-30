package jyproto

import (
	"bytes"
	"testing"
)

// 0x1E 的「已学武功」区是**按位置**定界的，不是按计数：
//   - 0x20D 起 16 条 × 9 字节（样本里 lv/exp/id 都合理，id 递增）
//   - 0x29D 起立刻变成 5 字节记录 `01 00 00 00 01` 重复
//   - 全包扫不到任何等于 16 / 22 的 u16，即没有条数字段
//
// 这些数字来自 testdata/char_1e.bin（1199 字节，含 5 字节包头）。
func TestCharDataSkillAreaIsPositional(t *testing.T) {
	c, err := ParseCharData(CharTemplate())
	if err != nil {
		t.Fatal(err)
	}
	if c.SkillListStart != 0x020D {
		t.Errorf("武功区起点应为 0x020D，实际 0x%04X", c.SkillListStart)
	}
	if c.TailStart != 0x029D {
		t.Errorf("武功区结束应为 0x029D，实际 0x%04X", c.TailStart)
	}
	if c.SkillSlots != 16 {
		t.Errorf("样本里应有 16 条武功，实际 %d", c.SkillSlots)
	}
	if len(c.Learned) != 16 {
		t.Fatalf("解析出的武功条数应为 16，实际 %d", len(c.Learned))
	}

	// 紧跟其后的 5 字节记录，验证「0x29D 是另一种结构」这个判断
	tmpl := CharTemplate()
	want := []byte{0x01, 0x00, 0x00, 0x00, 0x01}
	for i := 0; i < 8; i++ {
		o := c.TailStart + i*5
		if o+5 > len(tmpl) {
			t.Fatalf("第 %d 条 5 字节记录越界", i)
		}
		if !bytes.Equal(tmpl[o:o+5], want) {
			t.Fatalf("0x%04X 起的 5 字节记录应为 %x，实际 %x",
				o, want, tmpl[o:o+5])
		}
	}
}

// 条数不能增加：没有条数字段，多写会顶掉后面的 5 字节数组 —— 必须报错而不是静默出错包。
func TestBuildCharDataRefusesMoreSkills(t *testing.T) {
	c, err := NewCharData()
	if err != nil {
		t.Fatal(err)
	}
	c.Learned = append(c.Learned, LearnedSkill{Level: 1, ID: 0x1001})
	if _, err := BuildCharData(c); err == nil {
		t.Fatal("条数超过容量时应当报错")
	}
}

// 条数可以减少：用零槽补齐，包长与后面那段数据都保持不变。
func TestBuildCharDataCanShrinkSkills(t *testing.T) {
	c, err := NewCharData()
	if err != nil {
		t.Fatal(err)
	}
	orig := CharTemplate()
	c.Learned = c.Learned[:5]

	out, err := BuildCharData(c)
	if err != nil {
		t.Fatal(err)
	}
	if len(out) != len(orig) {
		t.Fatalf("缩短条数后包长应保持 %d，实际 %d", len(orig), len(out))
	}
	// 5..16 槽必须清零
	zero := make([]byte, learnedSize)
	for i := 5; i < c.SkillSlots; i++ {
		o := c.SkillListStart + i*learnedSize
		if !bytes.Equal(out[o:o+learnedSize], zero) {
			t.Fatalf("第 %d 槽应为 0，实际 %x", i, out[o:o+learnedSize])
		}
	}
	// 0x29D 之后必须与原包逐字节相同
	if !bytes.Equal(out[c.TailStart:], orig[c.TailStart:]) {
		t.Fatal("武功区之后的字节被改动了")
	}
	// 解析回来应是 5 条
	got, err := ParseCharData(out)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Learned) != 5 {
		t.Fatalf("重新解析后应有 5 条，实际 %d", len(got.Learned))
	}
}
