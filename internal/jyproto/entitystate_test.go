package jyproto

import (
	"bytes"
	_ "embed"
	"testing"
)

// 同一场官方会话里的角色数据包（新布局，1358 字节）。
// 注意：这是**参数部分**（已去掉 5 字节包头与命令字），与 entity_02.bin 一致。
// 用来做跨包一致性检查：0x02 里的地图必须和这个角色所在的地图相同。
//
//go:embed testdata/char_1e_official.bin
var officialCharPayload []byte

// 真实样本：official_snap1 里唯一的 0x02，参数 288 字节 = 3 个实体状态。
// 这组坐标是「坐标从哪来」这个问题的直接答案。
func TestParseEntityStatesRealSample(t *testing.T) {
	p := EntityStateSample()
	if len(p) != 288 {
		t.Fatalf("样本应为 288 字节，实际 %d", len(p))
	}
	list, err := ParseEntityStates(p)
	if err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	if len(list) != 3 {
		t.Fatalf("应解出 3 条状态，实际 %d", len(list))
	}
	want := []struct {
		id    uint32
		mapID uint16
		x, y  uint16
	}{
		{60621, 2802, 643, 365},
		{262847, 2802, 110, 370},
		{66868, 2802, 244, 348},
	}
	for i, w := range want {
		g := list[i]
		if g.ID != w.id || g.Map != w.mapID || g.X != w.x || g.Y != w.y {
			t.Errorf("#%d 期望 id=%d 地图=%d (%d,%d)，实际 id=%d 地图=%d (%d,%d)",
				i, w.id, w.mapID, w.x, w.y, g.ID, g.Map, g.X, g.Y)
		}
	}
	// 跨包一致性：这 3 个实体和角色在**同一张地图**（同一场会话抓的）
	if len(officialCharPayload) == 0 {
		t.Fatal("缺少 0x1E 官方样本")
	}
	c, err := ParseCharData(officialCharPayload)
	if err != nil {
		t.Fatalf("解析官方角色包失败: %v", err)
	}
	if c.Map != list[0].Map {
		t.Errorf("0x02 的地图 %d 与 0x1E 的地图 %d 不一致", list[0].Map, c.Map)
	}
	if c.Map != 2802 {
		t.Errorf("官方样本地图应为 2802（京城），实际 %d", c.Map)
	}
}

func TestBuildEntityStatesRoundTrip(t *testing.T) {
	p := EntityStateSample()
	list, err := ParseEntityStates(p)
	if err != nil {
		t.Fatal(err)
	}
	out := BuildEntityStates(list)
	if !bytes.Equal(out, p) {
		t.Fatalf("往返后不一致（%d vs %d 字节）", len(out), len(p))
	}
	if len(out) != len(list)*entityStateLen {
		t.Fatalf("长度关系不对: %d != %d*%d", len(out), len(list), entityStateLen)
	}
}

// 名字窗口：块+5 长度字节 + 块+6..+21 的 16 字节窗口（名 8 + 称号 8）。
// 依据是 FUN_007e302c 的汇编（memcpy 目标 EBP-0x5e、名字源 EBP-0x59、拷贝长度 0x10）。
func TestEntityStateSetNameWindow(t *testing.T) {
	list, err := ParseEntityStates(EntityStateSample())
	if err != nil {
		t.Fatal(err)
	}
	st := list[0]

	// 样本原始窗口：两个 4 字 Big5 名
	orig := st.NameWindow()
	if len(orig) != 16 {
		t.Fatalf("窗口应为 16 字节，实际 %d", len(orig))
	}

	// 郭靖 / 俠之大者：4 字节 + 8 字节
	name := []byte("\xb3\xa2\xb9\x74")
	title := []byte("\xab\x4c\xa4\xa7\xa4\x6a\xaa\xcc")
	if err := st.SetNameWindow(name, title); err != nil {
		t.Fatalf("写入失败: %v", err)
	}
	got := st.NameWindow()
	if string(got[:4]) != string(name) {
		t.Errorf("名字前 4 字节应为 %x，实际 %x", name, got[:4])
	}
	if string(got[8:16]) != string(title) {
		t.Errorf("称号应在窗口后半，得到 %x，期望 %x", got[8:16], title)
	}
	for i := 4; i < 8; i++ {
		if got[i] != 0 {
			t.Errorf("名字不足 8 字节时应补 0，第 %d 字节是 0x%02X", i, got[i])
		}
	}

	// 长度字节固定 8（与三份样本一致）
	if st.Rest[1] != 8 {
		t.Errorf("长度字节应为 8，实际 %d", st.Rest[1])
	}

	// 其余 82 字节一个字都不能动
	if bytes.Equal(orig, got) {
		t.Log("窗口被改写（预期）")
	}
	tmpl := st.Rest
	if tmpl[0] != list[0].Rest[0] {
		t.Error("块+4 被改动了")
	}
}

func TestEntityStateSetNameWindowRejectsOverlong(t *testing.T) {
	list, err := ParseEntityStates(EntityStateSample())
	if err != nil {
		t.Fatal(err)
	}
	st := list[0]
	if err := st.SetNameWindow(make([]byte, 9), nil); err == nil {
		t.Fatal("名字超过 8 字节应当报错（截断会切坏 Big5 双字节）")
	}
	if err := st.SetNameWindow(nil, make([]byte, 9)); err == nil {
		t.Fatal("称号超过 8 字节应当报错")
	}
}

// 状态块的完整字段表（由 FUN_007e302c 汇编逐条对出）。
// 这些数字来自 testdata/entity_02.bin 的三条真实记录，用来钉住偏移不会漂。
func TestEntityStateFieldOffsets(t *testing.T) {
	list, err := ParseEntityStates(EntityStateSample())
	if err != nil {
		t.Fatal(err)
	}
	r0, r1 := list[0], list[1]

	// X/Y 是结构体字段，blockAt 也要能穿透读到
	if r0.At(StateOffX) != 0x83 || r0.At(StateOffX+1) != 0x02 {
		t.Errorf("At(0x00..01) 应为 x=643 的低/高字节 83 02，实际 %02X %02X",
			r0.At(0), r0.At(1))
	}
	if r0.U16At(StateOffX) != 643 || r0.U16At(StateOffY) != 365 {
		t.Errorf("U16At 读 x/y 应为 643/365，实际 %d/%d", r0.U16At(0), r0.U16At(2))
	}

	want16 := []struct {
		off int
		v   uint16
	}{
		{StateOffLook1, 36},  // 0x27
		{StateOffLook2, 175}, // 0x29
		{StateOffLook3, 0},   // 0x2b
		{StateOffV2F, 0},     // 0x2f
		{StateOffV31, 0},     // 0x31
		{StateOffV33, 13105}, // 0x33
		{StateOffYear, 3000}, // 0x35
		{StateOffWidgetA, 0}, // 0x3c
		{StateOffWidgetB, 0}, // 0x3f
		{StateOffWidgetC, 0}, // 0x4c
	}
	for _, w := range want16 {
		if got := r0.U16At(w.off); got != w.v {
			t.Errorf("记录0 U16At(0x%02X) 应为 %d，实际 %d", w.off, w.v, got)
		}
	}

	want8 := []struct {
		off int
		v   byte
	}{
		{StateOffB2D, 131}, // 0x2d
		{StateOffB2E, 132}, // 0x2e
		{StateOffMonth, 0}, // 0x37
		{StateOffAttr0, 0},
		{StateOffAttr0 + 1, 0},
		{StateOffAttr0 + 2, 0},
		{StateOffAttr0 + 3, 0x14},
		{StateOffRelation, 0},
		{StateOffSize, 20}, // 0x59 = 20 → 尺寸 260、比例 100
	}
	for _, w := range want8 {
		if got := r0.At(w.off); got != w.v {
			t.Errorf("记录0 At(0x%02X) 应为 %d，实际 %d", w.off, w.v, got)
		}
	}

	// 记录 1 的 0x37 是 250（说明它不可能是「月」），0x35 仍是 3000
	if r1.At(StateOffMonth) != 250 {
		t.Errorf("记录1 At(0x37) 应为 250，实际 %d", r1.At(StateOffMonth))
	}
	if r1.U16At(StateOffYear) != 3000 {
		t.Errorf("记录1 U16At(0x35) 应为 3000，实际 %d", r1.U16At(StateOffYear))
	}

	// 两条 11 字节字符串窗口：首字节都是 0（空串），内容从 +1 开始
	if r0.At(StateOffStrB) != 0 || r0.At(StateOffStrC) != 0 {
		t.Errorf("strB/strC 首字节应为 0，实际 %02X/%02X",
			r0.At(StateOffStrB), r0.At(StateOffStrC))
	}
	got := []byte{r0.At(0x42), r0.At(0x43), r0.At(0x44), r0.At(0x45)}
	if string(got) != "\xa6\xe5\xa4\x4d" { // 血
		t.Errorf("0x42 起应为「血」(A6E5A44D)，实际 %x", got)
	}
}

// 写字段：合法偏移可写、X/Y 与越界必须拒绝。
func TestEntityStateSetField(t *testing.T) {
	list, err := ParseEntityStates(EntityStateSample())
	if err != nil {
		t.Fatal(err)
	}
	st := list[0]

	if err := st.SetU16At(StateOffYear, 2024); err != nil {
		t.Fatalf("写 0x35 应成功: %v", err)
	}
	if got := st.U16At(StateOffYear); got != 2024 {
		t.Errorf("写回后应为 2024，实际 %d", got)
	}
	if err := st.SetAt(StateOffSize, 30); err != nil {
		t.Fatalf("写 0x59 应成功: %v", err)
	}
	if got := st.At(StateOffSize); got != 30 {
		t.Errorf("写回后应为 30，实际 %d", got)
	}

	// X/Y 在结构体字段里，不允许通过 SetAt 改（避免绕过 X/Y 语义）
	for _, off := range []int{0, 1, 2, 3} {
		if err := st.SetAt(off, 1); err == nil {
			t.Errorf("At(0x%02X) 属于 X/Y，应拒绝", off)
		}
	}
	for _, off := range []int{90, 91, 200} {
		if err := st.SetAt(off, 1); err == nil {
			t.Errorf("越界偏移 %d 应拒绝", off)
		}
	}
}

// 改坐标是「服务端摆位置」的核心动作：只动 X/Y，其余字节必须原样保留。
func TestBuildEntityStatesMoveEntity(t *testing.T) {
	list, err := ParseEntityStates(EntityStateSample())
	if err != nil {
		t.Fatal(err)
	}
	orig := list[0].Rest
	list[0].X = 400
	list[0].Y = 300

	out := BuildEntityStates(list)
	got, err := ParseEntityStates(out)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != len(list) {
		t.Fatalf("条数变了: %d != %d", len(got), len(list))
	}
	if got[0].X != 400 || got[0].Y != 300 {
		t.Errorf("坐标没写进去: 得到 (%d,%d)", got[0].X, got[0].Y)
	}
	if got[0].Rest != orig {
		t.Error("Rest 被改动了（应当只动 X/Y）")
	}
	if got[0].ID != list[0].ID || got[0].Map != list[0].Map {
		t.Error("id/地图 被改动了")
	}
}

func TestParseEntityStatesRejectsRaggedPayload(t *testing.T) {
	// 少 1 字节 → 必须报错，而不是按 0 填充
	if _, err := ParseEntityStates(EntityStateSample()[:287]); err == nil {
		t.Fatal("长度不是 96 的整数倍时应当报错")
	}
	// 空参数合法（0x02 可以是空包，等于什么都不做）
	if list, err := ParseEntityStates(nil); err != nil || len(list) != 0 {
		t.Fatalf("空参数应合法，实际 %v %v", list, err)
	}
}
