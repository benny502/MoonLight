package main

import (
	"bytes"
	"encoding/hex"
	"testing"
)

// 0x08 必须与官服实测字节一致：f1 0a 3e 12 22 06 01（地图 2801、x 4670、y 1570）
func TestBuildSetPos08MatchesOfficial(t *testing.T) {
	got := buildSetPos08(2801, 4670, 1570, 0x01)
	want, _ := hex.DecodeString("f10a3e12220601")
	if !bytes.Equal(got, want) {
		t.Fatalf("得到 %x，期望 %x", got, want)
	}
}

// 0x5D 的解析：官服样本 5D f1 0a 3e 12 22 06 ... → 地图 2801 (4670,1570)
func TestParseTeleport5DPayload(t *testing.T) {
	raw, _ := hex.DecodeString("f10a3e1222060200000073")
	mapID := uint16(raw[0]) | uint16(raw[1])<<8
	x := uint16(raw[2]) | uint16(raw[3])<<8
	y := uint16(raw[4]) | uint16(raw[5])<<8
	if mapID != 2801 || x != 0x123e || y != 0x0622 {
		t.Fatalf("解析错: map=%d x=%d y=%d", mapID, x, y)
	}
}
