package jyproto

// 角色数据包的「解析 → 构造」往返测试。
// 只要往返后逐字节相同，就说明构造器把每一个字节都摆对了位置。

import (
	"bytes"
	"testing"
)

func TestCharDataRoundTrip(t *testing.T) {
	pkt := loadGolden(t)
	payload := pkt[5:]

	c, err := ParseCharData(payload)
	if err != nil {
		t.Fatal(err)
	}
	if c.TailStart != 0x029D {
		t.Fatalf("TailStart 应为 0x029D，实际 0x%04X", c.TailStart)
	}

	out, err := BuildCharData(c)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(out, payload) {
		// 找第一个不同的位置
		n := len(out)
		if len(payload) < n {
			n = len(payload)
		}
		for i := 0; i < n; i++ {
			if out[i] != payload[i] {
				t.Fatalf("往返后第 0x%04X 字节不同: 得到 %02X，期望 %02X（总长 %d vs %d）",
					i, out[i], payload[i], len(out), len(payload))
			}
		}
		t.Fatalf("长度不同: 得到 %d，期望 %d", len(out), len(payload))
	}
}

func TestBuildCharDataFromTemplate(t *testing.T) {
	// 不依赖 Raw，直接用内置模板重建
	c, err := NewCharData()
	if err != nil {
		t.Fatal(err)
	}
	out, err := BuildCharData(c)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(out, CharTemplate()) {
		t.Fatalf("用内置模板重建后不一致（长度 %d vs %d）", len(out), len(CharTemplate()))
	}
}

func TestBuildCharDataModified(t *testing.T) {
	c, err := NewCharData()
	if err != nil {
		t.Fatal(err)
	}

	// 改几个字段，构造后再解析回来验证
	c.Name = "TestHero12"     // 10 字节，正好不溢出 16
	c.Title = "Tester"
	c.Map = 1234
	c.X = 567
	c.Y = 890
	c.Money = 999999
	c.Attrs = [7]uint8{10, 20, 30, 40, 50, 60, 70}
	c.HP = [2]uint16{100, 200}
	c.Life[0].Level = 33
	c.Life[0].Exp = 4444
	c.Learned[0].Level = 7
	c.Learned[0].Exp = 8888

	payload, err := BuildCharData(c)
	if err != nil {
		t.Fatal(err)
	}
	if len(payload) != len(CharTemplate()) {
		t.Fatalf("条数没变，长度应保持 %d，实际 %d", len(CharTemplate()), len(payload))
	}

	got, err := ParseCharData(payload)
	if err != nil {
		t.Fatal(err)
	}
	if got.Name != c.Name || got.Title != c.Title {
		t.Errorf("名字/称号不符: %q / %q", got.Name, got.Title)
	}
	if got.Map != 1234 || got.X != 567 || got.Y != 890 {
		t.Errorf("地图坐标不符: %d (%d,%d)", got.Map, got.X, got.Y)
	}
	if got.Money != 999999 {
		t.Errorf("钱不符: %d", got.Money)
	}
	if got.Attrs != c.Attrs {
		t.Errorf("属性不符: %v", got.Attrs)
	}
	if got.HP != [2]uint16{100, 200} {
		t.Errorf("精不符: %v", got.HP)
	}
	if got.Life[0].Level != 33 || got.Life[0].Exp != 4444 {
		t.Errorf("刀法不符: %+v", got.Life[0])
	}
	if got.Learned[0].Level != 7 || got.Learned[0].Exp != 8888 {
		t.Errorf("第 1 条武功不符: %+v", got.Learned[0])
	}
}

func TestBuildCharPacketFraming(t *testing.T) {
	c, err := NewCharData()
	if err != nil {
		t.Fatal(err)
	}
	frame, err := BuildCharPacket(c, KeyInit)
	if err != nil {
		t.Fatal(err)
	}
	// BuildCharPacket 返回的是已加密的帧，先解出来再看包头
	plain := Xor(frame, KeyInit)
	if plain[0] != magicLong0 || plain[1] != magicLong1 {
		t.Fatalf("应该是长包，实际头 %02X %02X", plain[0], plain[1])
	}
	total := int(plain[2]) | int(plain[3])<<8
	if total != len(plain) {
		t.Fatalf("长度字段 %d 与实际 %d 不符", total, len(plain))
	}
	if total != len(CharTemplate())+5 {
		t.Fatalf("整包长度应为 %d，实际 %d", len(CharTemplate())+5, total)
	}
	if plain[4] != 0x1E {
		t.Fatalf("命令字应为 0x1E，实际 0x%02X", plain[4])
	}
}
