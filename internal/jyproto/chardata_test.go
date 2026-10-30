package jyproto

// 角色数据包的回归测试，样本是真实的 0x1E 包（1199 字节）。
// 期望值来自 _re\decode_char_packet.py 的输出。

import (
	"os"
	"testing"
)

func loadGolden(t *testing.T) []byte {
	t.Helper()
	b, err := os.ReadFile("testdata/char_1e.bin")
	if err != nil {
		t.Fatalf("读样本失败: %v", err)
	}
	return b
}

func TestCharPacketFrame(t *testing.T) {
	pkt := loadGolden(t)
	if pkt[0] != magicLong0 || pkt[1] != magicLong1 {
		t.Fatalf("样本应该是长包，实际头 %02X %02X", pkt[0], pkt[1])
	}
	total := int(pkt[2]) | int(pkt[3])<<8
	if total != len(pkt) {
		t.Fatalf("长度字段 %d 与实际 %d 不符", total, len(pkt))
	}
	if pkt[4] != 0x1E {
		t.Fatalf("命令字应为 0x1E，实际 0x%02X", pkt[4])
	}
	var d Deframer
	pkts := d.Feed(pkt)
	if len(pkts) != 1 || pkts[0].Cmd != 0x1E {
		t.Fatalf("解帧失败: %v", pkts)
	}
	if len(pkts[0].Payload) != 1194 {
		t.Fatalf("参数长度应为 1194，实际 %d", len(pkts[0].Payload))
	}
}

func TestParseCharData(t *testing.T) {
	pkt := loadGolden(t)
	p := pkt[5:]

	c, err := ParseCharData(p)
	if err != nil {
		t.Fatal(err)
	}

	// 名字/称号是 Big5，测试里按 latin-1 存原始字节比对
	if got := []byte(c.Name); string(got) != string([]byte{0x2A, 0xB2, 0xF6, 0xBB, 0x79, 0x2A}) {
		t.Errorf("名字原始字节不符: % X", got)
	}
	if got := []byte(c.Title); string(got) != string([]byte{0xB5, 0x4C, 0xBC, 0xC4}) {
		t.Errorf("称号原始字节不符: % X", got)
	}

	if c.Map != 4000 {
		t.Errorf("地图应为 4000，实际 %d", c.Map)
	}
	if c.X != 4689 || c.Y != 1341 {
		t.Errorf("坐标应为 (4689,1341)，实际 (%d,%d)", c.X, c.Y)
	}
	if c.HP != [2]uint16{35200, 35200} {
		t.Errorf("精不符: %v", c.HP)
	}
	if c.MP != [2]uint32{11760147, 11760147} {
		t.Errorf("气不符: %v", c.MP)
	}
	if c.SP != [2]uint16{45100, 45100} {
		t.Errorf("神不符: %v", c.SP)
	}
	if c.Inner != [2]uint32{7500, 7500} {
		t.Errorf("内不符: %v", c.Inner)
	}
	wantAttrs := [7]uint8{164, 24, 242, 87, 123, 78, 30}
	if c.Attrs != wantAttrs {
		t.Errorf("属性不符: %v 期望 %v", c.Attrs, wantAttrs)
	}
	if c.StudyPts != 33150 {
		t.Errorf("学点应为 33150，实际 %d", c.StudyPts)
	}
	if c.CombatExp != 56850000 {
		t.Errorf("实战应为 56850000，实际 %d", c.CombatExp)
	}
	if c.Attack != 10980 || c.Defense != 23085 {
		t.Errorf("攻防不符: %d / %d", c.Attack, c.Defense)
	}
	if c.Load != 910 {
		t.Errorf("负重应为 910，实际 %d", c.Load)
	}
	if c.Money != 2541931 {
		t.Errorf("钱应为 2541931，实际 %d", c.Money)
	}

	// 当前装备的武学
	if c.CurUlt != [3]uint16{0x1583, 0x1581, 0x1586} {
		t.Errorf("当前绝学不符: %04X", c.CurUlt)
	}
	if c.CurInner != 0x0FB7 {
		t.Errorf("当前绝内应为 0x0FB7，实际 0x%04X", c.CurInner)
	}
	if c.CurLight != 0x0519 {
		t.Errorf("当前轻功应为 0x0519，实际 0x%04X", c.CurLight)
	}

	// 生活技能：17 项，刀法 141 / 枪法 140 / 毒术 0
	if len(c.Life) != 17 {
		t.Fatalf("生活技能应有 17 项，实际 %d", len(c.Life))
	}
	if c.Life[0].Name != "刀法" || c.Life[0].Level != 141 || c.Life[0].Exp != 1252175 {
		t.Errorf("刀法不符: %+v", c.Life[0])
	}
	if c.Life[1].Name != "枪法" || c.Life[1].Level != 140 {
		t.Errorf("枪法不符: %+v", c.Life[1])
	}
	if c.Life[8].Name != "毒术" || c.Life[8].Level != 0 {
		t.Errorf("毒术应为 0: %+v", c.Life[8])
	}

	// 已学武功：16 条，第一条峨嵋心法 0x04B0，第 16 条金蛇剑法 0x1581
	if len(c.Learned) != 16 {
		t.Fatalf("已学武功应有 16 条，实际 %d", len(c.Learned))
	}
	first := c.Learned[0]
	if first.ID != 0x04B0 || first.Level != 111 || first.Exp != 698961 {
		t.Errorf("第 1 条不符: %+v", first)
	}
	last := c.Learned[len(c.Learned)-1]
	if last.ID != 0x1581 || last.Level != 404 || last.Tail != 0x01 {
		t.Errorf("最后一条不符: %+v", last)
	}
}
