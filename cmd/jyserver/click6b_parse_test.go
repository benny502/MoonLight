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

// 2026-12-05 官服 L1：clearpoint_reference.log #807/#849。
// 尾巴 0x049C 绝不能当成选项回，否则 0x7D 会多一个 0x049C（客户端菜单错行）。
func TestParseClick6BOfficialTailIsNotOption(t *testing.T) {
	cases := []struct {
		name    string
		hex     string
		pageID  uint16
		pathN   int
		options []uint16
		want7D  string
	}{
		{
			name:    "官服 2824 页4（已付费分支）",
			hex:     "11 04 00 00 08 0B 04 00 47 00 00 00 7C 00 0B 85 FD FF 01 04 00 06 00 9C 04",
			pageID:  4,
			pathN:   1,
			options: []uint16{6},
			want7D:  "04 00 06 00",
		},
		{
			name:    "官服 2824 页5（第二层）",
			hex:     "C8 02 00 00 08 0B 05 00 4C 00 00 00 D0 01 0A D4 00 00 01 05 00 07 00 08 00 9C 04",
			pageID:  5,
			pathN:   1,
			options: []uint16{7, 8},
			want7D:  "05 00 07 00 08 00",
		},
		// 另一场登录（attack_types.log #2788/#2859）尾巴换成 0x05B3，
		// 证明末位 u16 是会话相关值，绝不是固定选项。
		{
			name:    "官服 2824 页4（另一会话尾巴05B3）",
			hex:     "A5 03 00 00 08 0B 04 00 3A 00 00 00 05 00 0B 85 FD FF 01 04 00 06 00 B3 05",
			pageID:  4,
			pathN:   1,
			options: []uint16{6},
			want7D:  "04 00 06 00",
		},
		{
			name:    "官服 2824 页5（另一会话尾巴05B3）",
			hex:     "6F 02 00 00 08 0B 05 00 3B 00 00 00 70 01 0A D4 00 00 01 05 00 07 00 08 00 B3 05",
			pageID:  5,
			pathN:   1,
			options: []uint16{7, 8},
			want7D:  "05 00 07 00 08 00",
		},
	}
	for _, c := range cases {
		raw, err := parseHex(c.hex)
		if err != nil {
			t.Fatalf("%s: 十六进制有误: %v", c.name, err)
		}
		req := parseClick6B(raw)
		if req.PageID != c.pageID || req.PathN != c.pathN {
			t.Errorf("%s: 页=%d 走过=%d，期望 %d/%d", c.name, req.PageID, req.PathN, c.pageID, c.pathN)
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
		want, err := parseHex(c.want7D)
		if err != nil {
			t.Fatal(err)
		}
		if got := buildPage7D(req.PageID, got); string(got) != string(want) {
			t.Errorf("%s: 0x7D = % x，期望 % x", c.name, got, want)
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

// pageOptions 是测试断言用的「按 @18 跳过的剩余选项」视图。
//
// 2026-12-13 定案：这条推导**不用于构造 0x7D 回包** —— 回包选项数一律走
// lastNOptions(List, 事件表 type)，见 handleClick6B。它只在
// `PathN == len(List)-type` 时与私服一致，探针页（type=0）会多算。
// 留在测试里只为校验 parseClick6B 的解析结果。
func (r clickReq) pageOptions() []uint16 {
	return append([]uint16(nil), r.List[r.PathN:]...)
}
