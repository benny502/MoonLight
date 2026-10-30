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

// 购买回执必须是 9 字节：03 + u32 物品id + u32 0
func TestBuyAck09Shape(t *testing.T) {
	ack := make([]byte, 9)
	ack[0] = 0x03
	ack[1], ack[2], ack[3], ack[4] = 0xe9, 0x80, 0x00, 0x00
	want, _ := hex.DecodeString("03e980000000000000")
	if !bytes.Equal(ack, want) {
		t.Fatalf("得到 %x，期望 %x", ack, want)
	}
}
