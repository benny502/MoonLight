package main

import (
	"bytes"
	"encoding/hex"
	"testing"
)

// 官服三个 0x6B 样本 → 0x7D 都是回显 @6 与 @21。
func TestMenuAck7DMatchesOfficial(t *testing.T) {
	cases := []struct{ in, want string }{
		{"6e060000f20a7b00060000004a00a2c8fcff016900a2002412", "7b00a200"},
		{"03060000f20a7c000800000085008042f9ff016a00a3002412", "7c00a300"},
		{"84060000f20a83000d0000009f0018f1ffff017100aa002412", "8300aa00"},
	}
	for _, c := range cases {
		raw, _ := hex.DecodeString(c.in)
		if len(raw) != 25 {
			t.Fatalf("样本长度应为 25，实际 %d", len(raw))
		}
		ack := []byte{raw[6], raw[7], raw[21], raw[22]}
		want, _ := hex.DecodeString(c.want)
		if !bytes.Equal(ack, want) {
			t.Errorf("得到 %x，期望 %x", ack, want)
		}
	}
}

// 0x08 末字节必须回显 0x5D 的第 7 字节（官服实测 05）。
func TestSetPos08FlagEcho(t *testing.T) {
	got := buildSetPos08(2802, 110, 370, 0x05)
	want, _ := hex.DecodeString("f20a6e00720105")
	if !bytes.Equal(got, want) {
		t.Fatalf("得到 %x，期望 %x", got, want)
	}
	// 旧样本（flag=01）仍应成立
	got2 := buildSetPos08(2801, 4670, 1570, 0x01)
	want2, _ := hex.DecodeString("f10a3e12220601")
	if !bytes.Equal(got2, want2) {
		t.Fatalf("得到 %x，期望 %x", got2, want2)
	}
}
