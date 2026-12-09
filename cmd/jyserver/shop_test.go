package main

import (
	"bytes"
	"encoding/hex"
	"testing"
)

// 用官服真实商品列表（161 字节）验证：解析出来 20 件，水 0x80E9 价 2，再构造回去字节一致。
func TestShopList09Official(t *testing.T) {
	official, _ := hex.DecodeString(
		"008990000028000000" + "8a90000032000000" + "8b9000003c000000" +
			"2f79000007000000" + "3479000005000000" + "1a7900000a000000" +
			"e980000002000000" + "cfaf000014000000" + "d2af000014000000" +
			"c9af000014000000" + "caaf000014000000" + "786d000032000000" +
			"756d000064000000" + "ceaf000014000000" + "d5af000014000000" +
			"d6af000014000000" + "cbaf000014000000" + "ccaf000014000000" +
			"8b6d00003c000000" + "8f6d0000c8000000")
	if len(official) != 161 {
		t.Fatalf("官服样本应为 161 字节，实际 %d", len(official))
	}
	items := parseShopList09(official)
	if len(items) != 20 {
		t.Fatalf("应解析出 20 件，实际 %d", len(items))
	}
	water := false
	for _, it := range items {
		if it.ID == 0x80E9 {
			water = true
			if it.Price != 2 {
				t.Errorf("水的价格应为 2，实际 %d", it.Price)
			}
		}
	}
	if !water {
		t.Error("商品表里应有 0x80E9（水）")
	}
	// 我们的默认目录必须能原样重建这 161 字节
	got := buildShopList09(items)
	if !bytes.Equal(got, official) {
		t.Fatalf("重建字节不一致\n得到 %x\n期望 %x", got, official)
	}
}

// 0x0A 载荷必须按 8 字节切成「物品id + 价格」。
// 真实样本：23:39:09 本服日志 `22 79 00 00 F4 01 00 00` = 鸡腿 31010，价格 500。
func TestParseBuy0AIsPriceNotCount(t *testing.T) {
	raw, _ := hex.DecodeString("22790000f4010000")
	lines := parseBuy0A(raw)
	if len(lines) != 1 {
		t.Fatalf("应解析出 1 件，实际 %d", len(lines))
	}
	if lines[0].ID != 31010 {
		t.Errorf("物品 id 应为 31010，实际 %d", lines[0].ID)
	}
	if lines[0].Price != 500 {
		t.Errorf("第二字段是价格 500（不是数量），实际 %d", lines[0].Price)
	}
}

// 多件购买：两组 8 字节 → 两条记录。
func TestParseBuy0AMultiple(t *testing.T) {
	raw, _ := hex.DecodeString("22790000f4010000" + "e980000002000000")
	lines := parseBuy0A(raw)
	if len(lines) != 2 {
		t.Fatalf("应解析出 2 件，实际 %d", len(lines))
	}
	if lines[1].ID != 0x80E9 || lines[1].Price != 2 {
		t.Errorf("第二件应为 0x80E9/2，实际 %d/%d", lines[1].ID, lines[1].Price)
	}
}

// 购买回执必须是 9 字节一条：01 + u32 物品id + u32 **扣款后余额**。
//
// 对齐私服 窗口1程序集.ecode:4414
//
//	物品购买成功封包 += " 01 " + 物品名称[k] + " " + 四字节十转十六(角色金钱)
//
// 旧实现发 03 + id + 0，客户端把余额读成 0，于是 110000 买 500 的东西也弹「钱不够」。
func TestBuyAck09Shape(t *testing.T) {
	got := buildBuyAck0A([]buyAckRec{{ItemID: 0x80E9, Money: 109500}})
	want, _ := hex.DecodeString("01e9800000" + "bcab0100") // 109500 = 0x0001ABDC
	if !bytes.Equal(got, want) {
		t.Fatalf("得到 %x，期望 %x", got, want)
	}
	if len(got) != 9 {
		t.Fatalf("单件回执应为 9 字节，实际 %d", len(got))
	}
}
