package main

import (
	"bytes"
	"encoding/hex"
	"testing"
)

// 官服两次实测的 C→S 0x08 结构一致（只有首 u32 与末尾字节不同）。
// 用真实样本验证解析：地图 4000、坐标 4872,1656、flag 0x04。
func TestParseEnter08Official(t *testing.T) {
	samples := []string{
		"14000000a00f081378060473", // 我方服务器收到的
		"10000000a00f08137806041e", // 官服抓包
	}
	for _, smp := range samples {
		raw, _ := hex.DecodeString(smp)
		if len(raw) != 12 {
			t.Fatalf("样本长度应为 12，实际 %d", len(raw))
		}
		mp := uint16(raw[4]) | uint16(raw[5])<<8
		x := uint16(raw[6]) | uint16(raw[7])<<8
		y := uint16(raw[8]) | uint16(raw[9])<<8
		flag := raw[10]
		if mp != 4000 || x != 4872 || y != 1656 || flag != 0x04 {
			t.Errorf("%s 解析错: map=%d x=%d y=%d flag=%02X", smp, mp, x, y, flag)
		}
	}
}

// 落地序列的 0x08 与官服样本逐字节一致。
func TestSceneEntrySetPos(t *testing.T) {
	got := buildSetPos08(4000, 4872, 1656, 0x04)
	want, _ := hex.DecodeString("a00f0813780604")
	if !bytes.Equal(got, want) {
		t.Fatalf("得到 %x，期望 %x", got, want)
	}
}
