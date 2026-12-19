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
		pathN   int
		options []uint16
	}{
		{
			name:    "本服 2824 顶菜单（蒋从良）",
			hex:     "89 03 00 00 08 0B 01 00 03 00 00 00 73 00 79 86 FD FF 02 00 00 01 00 01 00 00 00",
			mapID:   2824,
			pageID:  1,
			pathN:   2,
			options: []uint16{1},
		},
		{
			name:    "本服 2824 选「拜师」后（付款页）",
			hex:     "BE 02 00 00 08 0B 02 00 08 00 00 00 0E 00 3C 58 FE FF 00 02 00 00 00",
			mapID:   2824,
			pageID:  2,
			pathN:   0,
			options: []uint16{2},
		},
		{
			name:    "私服 1311 顶菜单",
			hex:     "F6 03 00 00 1F 05 04 00 22 00 00 00 96 00 87 86 FD FF 02 02 00 03 00 06 00 00 00",
			mapID:   1311,
			pageID:  4,
			pathN:   2,
			options: []uint16{6},
		},
		{
			name:    "私服 1311 末级（拜师费）",
			hex:     "4F 02 00 00 1F 05 06 00 29 00 00 00 C2 01 3C D3 00 00 02 06 00 07 00 08 00 09 00 0A 00 00 00",
			mapID:   1311,
			pageID:  6,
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
		if req.MapID != c.mapID || req.PageID != c.pageID || req.PathN != c.pathN {
			t.Errorf("%s: 解析出 map=%d 页=%d 走过=%d，期望 %d/%d/%d",
				c.name, req.MapID, req.PageID, req.PathN, c.mapID, c.pageID, c.pathN)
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

// 9 条官服真帧逐字节回放：客户端侧 internal/jyclient/TestBuildClick6BMatchesOfficialWire
// 已用反编译 FUN_00ac0510 的算法重算全部字段并逐字节吻合；这里从**服务端**侧断言
// 同一批帧的解析结果 —— 丢末位 u16 尾巴（0x0BEF/0x0449，连接级恒定，非选项），
// 其余选项原样保留（含真实的 0「離開」），@18 起只当已走层数、不做门禁。
// 若哪天有人把「trim trailing zero」或「按 total 做末级门禁」改回来，这组会立刻挂。
func TestParseClick6BOfficialNineFrames(t *testing.T) {
	cases := []struct {
		name    string
		hex     string
		mapID   uint16
		pageID  uint16
		pathN   int
		options []uint16
	}{
		{
			name:  "2400/9 普知 首击",
			hex:   "B0 02 00 00 60 09 09 00 05 00 00 00 C5 01 49 1E 00 00 01 09 00 08 00 00 00 EF 0B",
			mapID: 2400, pageID: 9, pathN: 1,
			options: []uint16{9, 8, 0},
		},
		{
			name:  "2400/9 普知 二击（counter/localE/total 均变，选项不变）",
			hex:   "1C 02 00 00 60 09 09 00 13 00 00 00 23 01 49 1E 00 00 01 09 00 08 00 00 00 EF 0B",
			mapID: 2400, pageID: 9, pathN: 1,
			options: []uint16{9, 8, 0},
		},
		{
			name:  "2400/9 普知 三击",
			hex:   "0B 02 00 00 60 09 09 00 1A 00 00 00 0B 01 49 1E 00 00 01 09 00 08 00 00 00 EF 0B",
			mapID: 2400, pageID: 9, pathN: 1,
			options: []uint16{9, 8, 0},
		},
		{
			name:  "5100/1 分支点（尾巴 0449）",
			hex:   "BD 05 00 00 EC 13 01 00 10 00 00 00 8E 00 CF E6 FE FF 04 00 00 01 00 02 00 18 00 01 00 49 04",
			mapID: 5100, pageID: 1, pathN: 4,
			options: []uint16{0, 1, 2, 0x18, 1},
		},
		{
			name:  "5100/2（已走 0）",
			hex:   "0A 03 00 00 EC 13 02 00 13 00 00 00 96 01 94 79 00 00 00 02 00 03 00 49 04",
			mapID: 5100, pageID: 2, pathN: 0,
			options: []uint16{2, 3},
		},
		{
			name:  "5101/54 拜师探针（尾巴 0449）",
			hex:   "BF 0D 00 00 ED 13 36 00 16 00 00 00 8E 00 A5 ED FE FF 0B 3C 00 3D 00 3E 00 CD 00 CE 00 CF 00 D0 00 D1 00 F5 00 F6 00 FC 00 55 00 49 04",
			mapID: 5101, pageID: 54, pathN: 11,
			options: []uint16{0x3C, 0x3D, 0x3E, 0xCD, 0xCE, 0xCF, 0xD0, 0xD1, 0xF5, 0xF6, 0xFC, 0x55},
		},
		{
			name:  "5101/55 拜师执行页",
			hex:   "79 0B 00 00 ED 13 37 00 1B 00 00 00 8E 01 56 94 00 00 0B 3C 00 3D 00 3E 00 CD 00 CE 00 CF 00 D0 00 D1 00 F5 00 F6 00 FC 00 56 00 57 00 49 04",
			mapID: 5101, pageID: 55, pathN: 11,
			options: []uint16{0x3C, 0x3D, 0x3E, 0xCD, 0xCE, 0xCF, 0xD0, 0xD1, 0xF5, 0xF6, 0xFC, 0x56, 0x57},
		},
		{
			name:  "5101/89 分支页",
			hex:   "9E 06 00 00 ED 13 59 00 1D 00 00 00 38 00 90 E6 FE FF 02 4D 00 5F 00 82 00 49 04",
			mapID: 5101, pageID: 89, pathN: 2,
			options: []uint16{0x4D, 0x5F, 0x82},
		},
		{
			name:  "5101/90 分支页",
			hex:   "E3 03 00 00 ED 13 5A 00 1F 00 00 00 96 01 A7 00 00 00 02 4D 00 5F 00 31 00 49 04",
			mapID: 5101, pageID: 90, pathN: 2,
			options: []uint16{0x4D, 0x5F, 0x31},
		},
	}
	for _, c := range cases {
		raw, err := parseHex(c.hex)
		if err != nil {
			t.Fatalf("%s: 十六进制有误: %v", c.name, err)
		}
		req := parseClick6B(raw)
		if req.MapID != c.mapID || req.PageID != c.pageID || req.PathN != c.pathN {
			t.Errorf("%s: 解析出 map=%d 页=%d 已走=%d，期望 %d/%d/%d",
				c.name, req.MapID, req.PageID, req.PathN, c.mapID, c.pageID, c.pathN)
		}
		if len(req.List) != len(c.options) {
			t.Errorf("%s: 选项 %v（len=%d），期望 %v（len=%d）",
				c.name, req.List, len(req.List), c.options, len(c.options))
			continue
		}
		for i := range c.options {
			if req.List[i] != c.options[i] {
				t.Errorf("%s: 选项 %v，期望 %v", c.name, req.List, c.options)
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

// pageOptions 是测试断言用的「按 @18 跳过的剩余选项」视图。
//
// 2026-12-13 定案：这条推导**不用于构造 0x7D 回包** —— 回包选项数一律走
// lastNOptions(List, 事件表 type)，见 handleClick6B。它只在
// `PathN == len(List)-type` 时与私服一致，探针页（type=0）会多算。
// 留在测试里只为校验 parseClick6B 的解析结果。
func (r clickReq) pageOptions() []uint16 {
	return append([]uint16(nil), r.List[r.PathN:]...)
}
