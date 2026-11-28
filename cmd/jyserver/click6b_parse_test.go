package main

import "testing"

// 0x6B 解析真值：四帧来自私服真机（西夏 1311 / 京城 2824）与 11-28 本服实测。
// 每条都对照过服务端当时的 0x7D 回复（见 逆向分析-45 §2）。
func TestParseClick6B(t *testing.T) {
	cases := []struct {
		name    string
		hex     string
		mapID   uint16
		pageID  uint16
		depth   int16
		pathN   int
		options []uint16
	}{
		{
			name:    "本服 2824 顶菜单（蒋从良）",
			hex:     "89 03 00 00 08 0B 01 00 03 00 00 00 73 00 79 86 FD FF 02 00 00 01 00 01 00 00 00",
			mapID:   2824,
			pageID:  1,
			depth:   -3,
			pathN:   2,
			options: []uint16{1},
		},
		{
			name:    "本服 2824 选「拜师」后（付款页）",
			hex:     "BE 02 00 00 08 0B 02 00 08 00 00 00 0E 00 3C 58 FE FF 00 02 00 00 00",
			mapID:   2824,
			pageID:  2,
			depth:   -2,
			pathN:   0,
			options: []uint16{2},
		},
		{
			name:    "私服 1311 顶菜单",
			hex:     "F6 03 00 00 1F 05 04 00 22 00 00 00 96 00 87 86 FD FF 02 02 00 03 00 06 00 00 00",
			mapID:   1311,
			pageID:  4,
			depth:   -3,
			pathN:   2,
			options: []uint16{6},
		},
		{
			name:    "私服 1311 末级（拜师费）",
			hex:     "4F 02 00 00 1F 05 06 00 29 00 00 00 C2 01 3C D3 00 00 02 06 00 07 00 08 00 09 00 0A 00 00 00",
			mapID:   1311,
			pageID:  6,
			depth:   0,
			pathN:   2,
			options: []uint16{8, 9, 10},
		},
	}
	for _, c := range cases {
		raw, err := parseHex(c.hex)
		if err != nil {
			t.Fatalf("%s: 十六进制有误: %v", c.name, err)
		}
		req := parseClick6B(raw)
		if req.MapID != c.mapID || req.PageID != c.pageID || req.Depth != c.depth || req.PathN != c.pathN {
			t.Errorf("%s: 解析出 map=%d 页=%d 层级=%d 走过=%d，期望 %d/%d/%d/%d",
				c.name, req.MapID, req.PageID, req.Depth, req.PathN, c.mapID, c.pageID, c.depth, c.pathN)
		}
		got := req.pageOptions()
		if len(got) != len(c.options) {
			t.Errorf("%s: 选项 %v，期望 %v", c.name, got, c.options)
			continue
		}
		for i := range got {
			if got[i] != c.options[i] {
				t.Errorf("%s: 选项 %v，期望 %v", c.name, got, c.options)
				break
			}
		}
	}
}

// buildPage7D 的字节布局：[u16 页id][选项…]，与私服 0x7D 逐字节一致。
func TestBuildPage7D(t *testing.T) {
	got := buildPage7D(5, []uint16{7})
	if want := []byte{5, 0, 7, 0}; string(got) != string(want) {
		t.Fatalf("得到 % x，期望 % x", got, want)
	}
	got = buildPage7D(6, []uint16{8, 9, 10})
	if want := []byte{6, 0, 8, 0, 9, 0, 10, 0}; string(got) != string(want) {
		t.Fatalf("得到 % x，期望 % x", got, want)
	}
}
