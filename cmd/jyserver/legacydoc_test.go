package main

import (
	"bytes"
	"encoding/hex"
	"testing"
)

// 用 2010 年原始资料里的郭靖做基准：
//
//	F5 B3 55 00 40 | 00 B4 C4 04 | 04 "郭靖" | 08 "俠之大者" | 88 13 00 00 01 00 04 04
//
// 我们生成的单实体字节必须与之一致（id 可不同）。
func TestBuildEntityMatchesLegacyDoc(t *testing.T) {
	defs := []npcDef{{
		ID:    80000000, // 0x04C4B400，与资料一致
		Map:   4000,
		X:     4670,
		Y:     1570,
		Name:  "\xB3\xA2\xB9\x74",                 // 郭靖
		Title: "\xAB\x4C\xA4\xA7\xA4\x6A\xAA\xCC", // 俠之大者
		Look:  0x1388,
	}}
	p40, _, err := buildScenePackets(defs)
	if err != nil {
		t.Fatalf("构造失败: %v", err)
	}
	want, _ := hex.DecodeString("00B4C404" + "04" + "B3A2B974" + "08" + "AB4CA4A7A46AAACC" + "8813000001000404")
	if !bytes.Equal(p40, want) {
		t.Fatalf("与 2010 资料不一致\n得到 %x\n期望 %x", p40, want)
	}
}
