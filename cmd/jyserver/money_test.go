package main

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
)

// 探测写入必须按 4 字节步长、值递增且可反推。
func TestMoneyProbeWriteAndDecode(t *testing.T) {
	buf := make([]byte, 512)
	entries, err := applyMoneyProbe(buf, 0x100, 8)
	if err != nil {
		t.Fatalf("写入失败: %v", err)
	}
	if len(entries) != 8 {
		t.Fatalf("应写 8 个槽，实际 %d", len(entries))
	}
	for i, en := range entries {
		if en.Offset != 0x100+4*i {
			t.Errorf("第 %d 个偏移应为 0x%X，实际 0x%X", i, 0x100+4*i, en.Offset)
		}
		got := binary.LittleEndian.Uint32(buf[en.Offset:])
		if got != en.Value {
			t.Errorf("偏移 0x%X 写入 %d，读回 %d", en.Offset, en.Value, got)
		}
		if idx := moneyFromProbeValue(got); idx != i {
			t.Errorf("值 %d 反推索引应为 %d，实际 %d", got, i, idx)
		}
	}
	// 不属于探测序列的值应反推失败
	if idx := moneyFromProbeValue(12345); idx != -1 {
		t.Errorf("非探测值应返回 -1，实际 %d", idx)
	}
	// 越界必须报错（不能悄悄写到载荷外）
	if _, err := applyMoneyProbe(buf, 500, 8); err == nil {
		t.Error("越界应报错")
	}
}

// 参数解析
func TestParseOffsetCount(t *testing.T) {
	s, c, err := parseOffsetCount("0x228,70")
	if err != nil || s != 0x228 || c != 70 {
		t.Fatalf("解析错: %d %d %v", s, c, err)
	}
	for _, bad := range []string{"", "0x228", "x,3", "0x228,y"} {
		if _, _, err := parseOffsetCount(bad); err == nil {
			t.Errorf("%q 应报错", bad)
		}
	}
}

// 在真实 1413 模板上跑一遍：探测区不能越界，且不破坏名字槽/坐标。
func TestMoneyProbeOnRealTemplate(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "internal", "jyproto", "testdata", "char_1e_1413.bin"))
	if err != nil {
		t.Skipf("模板缺失: %v", err)
	}
	nameBefore := append([]byte(nil), raw[0x1FA:0x20B]...)
	posBefore := append([]byte(nil), raw[0x21C:0x228]...)
	if _, err := applyMoneyProbe(raw, 0x228, 70); err != nil {
		t.Fatalf("探测失败: %v", err)
	}
	for i := range nameBefore {
		if raw[0x1FA+i] != nameBefore[i] {
			t.Fatal("探测不应改动名字槽")
		}
	}
	for i := range posBefore {
		if raw[0x21C+i] != posBefore[i] {
			t.Fatal("探测不应改动地图/坐标")
		}
	}
}
