package main

import (
	"bytes"
	"testing"

	"jyserver/internal/jyproto"
)

func setSessionKeyForTest(t *testing.T, key byte) {
	t.Helper()
	old := setup.sessionKey
	setup.sessionKey = key
	t.Cleanup(func() { setup.sessionKey = old })
}

// TestLoginReplyNewCharShape 核对新号 0x01 应答的结构。
//
// 私服 `窗口1程序集.ecode:3745` 原帧前 4 字节是 A2 BC 08 5F；本服按目标 key 反解，
// 默认 key=0x7D 得 A2 BC 28 37。其余字段仍照私服；载荷 29 字节。
func TestLoginReplyNewCharShape(t *testing.T) {
	setSessionKeyForTest(t, 0x7D)
	reply := buildLoginReplyNewChar()
	want := []byte{
		0x01, 0xA2, 0xBC, 0x28, 0x37,
		0x0C, 0x25, 0x26, 0x77, 0x65, 0x6E, 0x21, 0x65, 0x6C, 0x6F, 0x72, 0x2A, 0x32,
		0x03, 0x2E, 0x2E, 0x2E,
		0x17, 0x12, 0x15, 0x14, 0x12, 0x13, 0x15,
	}
	if !bytes.Equal(reply, want) {
		t.Fatalf("新号应答 = % X，应为 % X", reply, want)
	}
	if len(reply) != 29 {
		t.Fatalf("新号应答 %d 字节，应为 29", len(reply))
	}

	// 结构自检：01 + u32 + <len><数据> + <len><数据> + 七维 7 字节
	p := reply
	if p[0] != 0x01 {
		t.Fatalf("首字节应为 01，实际 %02X", p[0])
	}
	off := 5
	n1 := int(p[off])
	tok := p[off+1 : off+1+n1]
	off += 1 + n1
	n2 := int(p[off])
	title := p[off+1 : off+1+n2]
	off += 1 + n2
	if off+7 != len(p) {
		t.Fatalf("七维起点 %d + 7 != %d", off, len(p))
	}
	var a [7]byte
	copy(a[:], p[off:off+7])
	if got := attrSum(a); got != 140 {
		t.Fatalf("新号七维和 = %d，应为 140", got)
	}
	if string(tok) != "%&wen!elor*2" {
		t.Fatalf("令牌 = %q，应为 %q", tok, "%&wen!elor*2")
	}
	// 私服用三个点表示「还没有角色」，这是新号/老号的区分标志。
	if string(title) != "..." {
		t.Fatalf("外号段 = %q，应为 \"...\"", title)
	}
}

// clientSessionKeyFromReply 独立复刻客户端换钥仿射，避免直接调用生产 helper 自证。
// 实测样本：A2 BC 28 37→7D、11 22 33 44→BF、A2 BC 08 5F→34。
func clientSessionKeyFromReply(reply []byte) int {
	if len(reply) < 5 {
		return -1
	}
	v := 199 + 138*int(reply[1]) + 307*int(reply[2]) + 93*int(reply[3]) + 78*int(reply[4])
	return (v + 0xA3) % 0xD9
}

// TestRekeyBytesForEveryKey 任意 0..216 的目标 key 都必须能反解出 0x01 前 4 字节。
func TestRekeyBytesForEveryKey(t *testing.T) {
	for target := 0; target < 0xD9; target++ {
		b := rekeyBytesForSessionKey(target)
		reply := append([]byte{0x01}, b[:]...)
		if got := clientSessionKeyFromReply(reply); got != target {
			t.Fatalf("key %d 反解 = % X，客户端换到 0x%02X", target, b, got)
		}
	}
}

// TestLoginRepliesAgreeOnClientSessionKey 新号/老号应答必须换到同一个目标 key。
// config=0 走自动识别，但仍发历史默认 key=0x7D；D9(=217) 表示目标 key 0。
func TestLoginRepliesAgreeOnClientSessionKey(t *testing.T) {
	for _, tc := range []struct {
		cfg  byte
		want int
	}{{0x00, 0x7D}, {0x7D, 0x7D}, {0x34, 0x34}, {0xD9, 0x00}} {
		setSessionKeyForTest(t, tc.cfg)
		replyNew := buildLoginReplyNewChar()
		replyOld := buildLoginReplyExisting(
			[]byte{0xA4, 0x70, 0xC2, 0xCE},
			[]byte{0xA4, 0x70, 0xC2, 0xCE},
			[7]byte{0x14, 0x12, 0x11, 0x17, 0x15, 0x13, 0x16},
		)
		for name, reply := range map[string][]byte{"new": replyNew, "old": replyOld} {
			if got := clientSessionKeyFromReply(reply); got != tc.want {
				t.Errorf("cfg=%02X %s 应答换钥 = 0x%02X，应为 0x%02X", tc.cfg, name, got, tc.want)
			}
		}
		if !bytes.Equal(replyNew[:5], replyOld[:5]) {
			t.Errorf("cfg=%02X 新号/老号前 4 字节不一致：% X vs % X", tc.cfg, replyNew[:5], replyOld[:5])
		}
	}
}

// TestBuildLoginReplyExisting 用官服老号真帧反推：结构必须是
// 01 + u32 + <len><名字> + <len><外号> + 七维，且能原样解析回来。
//
// 官服真帧（27 字节）：
//
//	01 DD 39 43 D7 09 A4 70 C2 CE 31 30 30 38 36 04 A4 70 C2 CE 14 12 11 17 15 13 16
//	   名字 = 小蟲10086（9B）  外号 = 小蟲（4B）  七维和 140
func TestBuildLoginReplyExisting(t *testing.T) {
	name := []byte{0xA4, 0x70, 0xC2, 0xCE, '1', '0', '0', '8', '6'} // 小蟲10086
	title := []byte{0xA4, 0x70, 0xC2, 0xCE}                         // 小蟲
	attrs := [7]byte{0x14, 0x12, 0x11, 0x17, 0x15, 0x13, 0x16}

	got := buildLoginReplyExisting(name, title, attrs)

	want := []byte{
		0x01, 0xA2, 0xBC, 0x28, 0x37,
		0x09, 0xA4, 0x70, 0xC2, 0xCE, '1', '0', '0', '8', '6',
		0x04, 0xA4, 0x70, 0xC2, 0xCE,
		0x14, 0x12, 0x11, 0x17, 0x15, 0x13, 0x16,
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("老号应答 = % X，应为 % X", got, want)
	}

	// 反向解析，确认槽位没写错
	if got[0] != 0x01 {
		t.Fatalf("首字节应为 01，实际 %02X", got[0])
	}
	off := 5
	if int(got[off]) != len(name) {
		t.Fatalf("名字长度 = %d，应为 %d", got[off], len(name))
	}
	if !bytes.Equal(got[off+1:off+1+len(name)], name) {
		t.Fatalf("名字槽写错")
	}
	off += 1 + len(name)
	if int(got[off]) != len(title) {
		t.Fatalf("外号长度 = %d，应为 %d", got[off], len(title))
	}
	if !bytes.Equal(got[off+1:off+1+len(title)], title) {
		t.Fatalf("外号槽写错")
	}
	off += 1 + len(title)
	if !bytes.Equal(got[off:off+7], attrs[:]) {
		t.Fatalf("七维 = % X，应为 % X", got[off:off+7], attrs)
	}
}

// TestParseBuildCharOfficial 用官服新号建角真帧对账：
//
//	01 F2 0A | 04 A4 70 C2 CE | 04 A4 70 C2 CE | 10 16 1E 15 11 12 15 | 01 01 01 01
//	标记 地图 | 名字「小蟲」    | 外号「小蟲」    | 七维                 | 头像 造型 月 日
func TestParseBuildCharOfficial(t *testing.T) {
	payload := []byte{
		0x01, 0xF2, 0x0A,
		0x04, 0xA4, 0x70, 0xC2, 0xCE,
		0x04, 0xA4, 0x70, 0xC2, 0xCE,
		0x10, 0x16, 0x1E, 0x15, 0x11, 0x12, 0x15,
		0x01, 0x01, 0x01, 0x01,
	}
	if len(payload) != 24 {
		t.Fatalf("样本应为 24 字节，实际 %d", len(payload))
	}
	req, ok := parseBuildChar(payload)
	if !ok {
		t.Fatal("官服 24 字节建角载荷应能解析")
	}
	if req.Map != 2802 {
		t.Errorf("地图 = %d，应为 2802（京城）", req.Map)
	}
	if string(req.Name) != string([]byte{0xA4, 0x70, 0xC2, 0xCE}) {
		t.Errorf("名字 = % X，应为 小蟲", req.Name)
	}
	if string(req.Title) != string([]byte{0xA4, 0x70, 0xC2, 0xCE}) {
		t.Errorf("外号 = % X，应为 小蟲", req.Title)
	}
	wantAttrs := [7]byte{0x10, 0x16, 0x1E, 0x15, 0x11, 0x12, 0x15}
	if req.Attrs != wantAttrs {
		t.Errorf("七维 = %v，应为 %v", req.Attrs, wantAttrs)
	}
	if req.HeadImage != 1 || req.Model != 1 || req.Month != 1 || req.Day != 1 {
		t.Errorf("头像/造型/月/日 = %d/%d/%d/%d，应全为 1",
			req.HeadImage, req.Model, req.Month, req.Day)
	}
}

// TestParseBuildCharRejectsOldAccount 老号登录的 0x19 只有 1 字节 `01`，不能被当成建角包。
func TestParseBuildCharRejectsOldAccount(t *testing.T) {
	for _, args := range [][]byte{nil, {}, {0x01}, make([]byte, 15)} {
		if _, ok := parseBuildChar(args); ok {
			t.Errorf("%d 字节的 0x19 不该判为建角包", len(args))
		}
	}
}

// TestParseBuildCharRejectsTruncated 长度字段指向包外时必须判否，不能越界 panic。
func TestParseBuildCharRejectsTruncated(t *testing.T) {
	bad := []byte{
		0x01, 0xF2, 0x0A,
		0x40, // 名字长度 64，实际后面没这么多字节
		0xA4, 0x70, 0xC2, 0xCE,
	}
	if _, ok := parseBuildChar(bad); ok {
		t.Fatal("名字长度越界时不该判为建角包")
	}
}

// TestRollSevenAttrs 摇点必须落在私服规则内：每项 15~25、和恰为 140。
func TestRollSevenAttrs(t *testing.T) {
	for i := 0; i < 2000; i++ {
		a := rollSevenAttrs()
		if got := attrSum(a); got != 140 {
			t.Fatalf("第 %d 次摇点和 = %d，应为 140（%v）", i, got, a)
		}
		for j, v := range a {
			if v < 15 || v > 25 {
				t.Fatalf("第 %d 次第 %d 项 = %d，超出 15~25（%v）", i, j, v, a)
			}
		}
	}
}

// TestPatchBaseAttrsIntoTemplate 七维必须写进 0x1E 的 len-837 起 7 个字节。
//
// 1413 模板同位置原本是 [17 24 26 19 19 20 20]，写完之后要变成玩家摇出来的值，
// 而且包长不能变（定宽槽，改长度会让后面所有距尾字段错位）。
func TestPatchBaseAttrsIntoTemplate(t *testing.T) {
	tmpl := jyproto.CharTemplateNew()
	attrs := map[string]int{"臂力": 16, "胆识": 22, "悟性": 30, "富源": 21, "定力": 17, "机敏": 18, "根骨": 21}

	out, err := patchCharAttrs(tmpl, attrs)
	if err != nil {
		t.Fatalf("写七维失败: %v", err)
	}
	if len(out) != len(tmpl) {
		t.Fatalf("包长从 %d 变成 %d，定宽槽不能改长度", len(tmpl), len(out))
	}
	off := len(out) - 837
	want := []byte{16, 22, 30, 21, 17, 18, 21}
	if !bytes.Equal(out[off:off+7], want) {
		t.Fatalf("七维 = %v，应为 %v", out[off:off+7], want)
	}
	// 模板其余字节不能被动到
	if !bytes.Equal(out[:off], tmpl[:off]) || !bytes.Equal(out[off+7:], tmpl[off+7:]) {
		t.Fatal("七维以外的字节被改动了")
	}
}

// TestBaseAttrsOfStore 存档里的七维要按 jyproto.AttrNames 的顺序读出来。
func TestBaseAttrsOfStore(t *testing.T) {
	got := baseAttrsOf(map[string]int{
		"臂力": 16, "胆识": 22, "悟性": 30, "富源": 21, "定力": 17, "机敏": 18, "根骨": 21,
		"实战经验": 1200, // 非七维键必须被忽略
	})
	want := [7]byte{16, 22, 30, 21, 17, 18, 21}
	if got != want {
		t.Fatalf("七维 = %v，应为 %v", got, want)
	}
	// 没有七维的旧档：全 0，调用方据此不写槽
	if z := baseAttrsOf(nil); z != [7]byte{} {
		t.Fatalf("空存档应得全 0，实际 %v", z)
	}
}

// TestAppearanceLandsAtEndRelativeSlots 外观四项必须落在 0x1E 的距尾槽位上。
//
// 三份官服模板（1413/1428/1358，同一角色不同物品数）互证：
//
//	头像 len-349 │ 造型 len-348 │ 性别 len-720 │ 生日月 len-724 │ 生日日 len-723
//
// 等价的「账号 + 562/563/191/187/188」算法在 1413 模板上给出同一组下标
// （账号 = 0x1F6 = 502），这里两种算法都断言一遍，防止以后改槽位时只对一半。
func TestAppearanceLandsAtEndRelativeSlots(t *testing.T) {
	tmpl := jyproto.CharTemplateNew()

	// 用户实测建角帧：选的是女角色，客户端发 头像=0x80 造型=0x80 生日 8/18。
	req, ok := parseBuildChar([]byte{
		0x01, 0xE8, 0x0C, 0x04, 0xA4, 0x70, 0xC2, 0xCE, 0x04, 0xA4, 0x70, 0xC2, 0xCE,
		0x0F, 0x11, 0x1E, 0x16, 0x18, 0x13, 0x12, 0x80, 0x80, 0x08, 0x12,
	})
	if !ok {
		t.Fatal("真实建角帧应解析成功")
	}
	out, err := patchCharAttrs(tmpl, appearanceOf(req))
	if err != nil {
		t.Fatalf("写外观失败: %v", err)
	}
	if len(out) != len(tmpl) {
		t.Fatalf("包长从 %d 变成 %d，定宽槽不能改长度", len(tmpl), len(out))
	}

	n := len(out)
	cases := []struct {
		name    string
		fromEnd int
		want    byte
	}{
		{"头像", 349, 0x80},
		{"造型", 348, 0x80},
		{"性别", 720, 2}, // 头像 0x80 不在 1~4 → 女
		{"生日月", 724, 8},
		{"生日日", 723, 18},
	}
	for _, c := range cases {
		if got := out[n-c.fromEnd]; got != c.want {
			t.Errorf("%s @len-%d = 0x%02X，应为 0x%02X", c.name, c.fromEnd, got, c.want)
		}
	}

	// 交叉验证：账号 + 562/563/191/187/188 必须指向同一批字节
	acc := 7 + 5*int(u16LE(tmpl, 5)) + 45
	byAcc := map[string]struct {
		off  int
		want byte
	}{
		"头像":  {acc + 562, 0x80},
		"造型":  {acc + 563, 0x80},
		"性别":  {acc + 191, 2},
		"生日月": {acc + 187, 8},
		"生日日": {acc + 188, 18},
	}
	for name, c := range byAcc {
		if got := out[c.off]; got != c.want {
			t.Errorf("%s @账号+%d = 0x%02X，应为 0x%02X（与距尾算法不一致）",
				name, c.off-acc, got, c.want)
		}
	}
}

// TestSexOfHead 性别只由头像决定：1~4 男，其余女（私服 `启动登录`:1223）。
func TestSexOfHead(t *testing.T) {
	for _, h := range []byte{1, 2, 3, 4} {
		if got := sexOfHead(h); got != 1 {
			t.Errorf("头像 %d 应判男（1），实际 %d", h, got)
		}
	}
	for _, h := range []byte{0, 5, 8, 0x80, 0xFF} {
		if got := sexOfHead(h); got != 2 {
			t.Errorf("头像 %d 应判女（2），实际 %d", h, got)
		}
	}
}

// u16LE 读小端 u16（测试内部用，避免把 jyproto 的私有函数导出）。
func u16LE(b []byte, o int) uint16 {
	return uint16(b[o]) | uint16(b[o+1])<<8
}

// 用户实测建角帧（扬州）：30 字节，名字「小蟲111」外号「小蟲123」，地图 0x1FA9 = 8105。
var realBuildCharYangzhou = []byte{
	0x01, 0xA9, 0x1F,
	0x07, 0xA4, 0x70, 0xC2, 0xCE, 0x31, 0x31, 0x31,
	0x07, 0xA4, 0x70, 0xC2, 0xCE, 0x31, 0x32, 0x33,
	0x19, 0x12, 0x1E, 0x10, 0x16, 0x0F, 0x13,
	0x80, 0x81, 0x01, 0x01,
}

// TestBirthPointTable 四座城的布告/武官子场景都要有出生点。
func TestBirthPointTable(t *testing.T) {
	want := map[uint16]birthPoint{
		8105: {1240, 484}, // 扬州市区 衙门布告栏
		3304: {641, 219},  // 大理 布告
		2824: {444, 404},  // 京城 武官
		1311: {461, 409},  // 西夏 武官
	}
	for id, bp := range want {
		got, ok := birthPointOf(id)
		if !ok {
			t.Errorf("地图 %d 没有出生点", id)
			continue
		}
		if got != bp {
			t.Errorf("地图 %d 出生点 = %v，应为 %v", id, got, bp)
		}
	}
	if _, ok := birthPointOf(9999); ok {
		t.Error("未登记的地图不该有出生点")
	}
}

// TestBuildCharLandsOnBirthPoint 建角后坐标必须是出生点，不能是 (0,0)。
//
// (0,0) 是地图角落，实测落在扬州市区房顶上，人物能小范围挪但走不下来。
func TestBuildCharLandsOnBirthPoint(t *testing.T) {
	c := &Conn{log: &Logger{}}
	req, ok := parseBuildChar(realBuildCharYangzhou)
	if !ok {
		t.Fatal("真实建角帧应解析成功")
	}
	if req.Map != 8105 {
		t.Fatalf("地图 = %d，应为 8105", req.Map)
	}
	c.applyBuildChar(req)
	if c.lastMap != 8105 || c.lastX != 1240 || c.lastY != 484 {
		t.Fatalf("落点 = 地图 %d (%d,%d)，应为 8105 (1240,484)", c.lastMap, c.lastX, c.lastY)
	}
}

// TestSnapZeroPosition 坐标为 (0,0) 的坏档要在进图前被挪到出生点。
func TestSnapZeroPosition(t *testing.T) {
	// (0,0) + 有出生点数据的图 → 纠正
	c := &Conn{log: &Logger{}, lastMap: 8105}
	c.snapZeroPositionToBirthPoint()
	if c.lastX != 1240 || c.lastY != 484 {
		t.Fatalf("(0,0) 应被挪到 (1240,484)，实际 (%d,%d)", c.lastX, c.lastY)
	}

	// 已有坐标 → 一个字节都不动
	c2 := &Conn{log: &Logger{}, lastMap: 8105, lastX: 100, lastY: 200}
	c2.snapZeroPositionToBirthPoint()
	if c2.lastX != 100 || c2.lastY != 200 {
		t.Fatalf("已有坐标不该被改，实际 (%d,%d)", c2.lastX, c2.lastY)
	}

	// 图不在表里 → 不动（打警告由建角路径负责）
	c3 := &Conn{log: &Logger{}, lastMap: 9999}
	c3.snapZeroPositionToBirthPoint()
	if c3.lastX != 0 || c3.lastY != 0 {
		t.Fatalf("未登记的图不该被改，实际 (%d,%d)", c3.lastX, c3.lastY)
	}
}
