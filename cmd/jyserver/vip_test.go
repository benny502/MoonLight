package main

import (
	"bytes"
	"testing"

	"jyserver/internal/jyevents"
	"jyserver/internal/jyproto"
)

// TestVipStateEffectiveLevel VIP 开关与等级按角色保存；关闭时生效等级一定是 0。
func TestVipStateEffectiveLevel(t *testing.T) {
	if got := (vipState{Enabled: false, Level: 6}).effectiveLevel(); got != 0 {
		t.Fatalf("关闭时生效等级应为 0，实际 %d", got)
	}
	if got := (vipState{Enabled: true, Level: 6}).effectiveLevel(); got != 6 {
		t.Fatalf("开启等级 6 应生效，实际 %d", got)
	}
	if got := normalizeVipLevel(-1); got != 0 {
		t.Fatalf("负等级应钳到 0，实际 %d", got)
	}
	if got := normalizeVipLevel(300); got != 255 {
		t.Fatalf("客户端等级是 1 字节，应钳到 255，实际 %d", got)
	}
}

// TestAutoPickupByVIP 私服判据是 VIP 等级 > 1（白金），不是 VIP 开关布尔值。
func TestAutoPickupByVIP(t *testing.T) {
	for _, tc := range []struct {
		level int
		want  bool
	}{{0, false}, {1, false}, {2, true}, {6, true}, {8, true}} {
		if got := autoPickupByVIP(tc.level); got != tc.want {
			t.Fatalf("等级 %d 自动拾取 = %v，应为 %v", tc.level, got, tc.want)
		}
	}
}

// TestVipTitleBytes 按私服 `V<等级>Z<转身>-<外号>` 逐字节编码。
func TestVipTitleBytes(t *testing.T) {
	title := []byte{0xA4, 0x70, 0xC2, 0xCE} // Big5「小蟲」
	if got := vipTitleBytes(title, 0); !bytes.Equal(got, title) {
		t.Fatalf("等级 0 不应改外号，实际 % X", got)
	}

	want := append([]byte("V6Z0-"), title...)
	if got := vipTitleBytes(title, 6); !bytes.Equal(got, want) {
		t.Fatalf("VIP6 外号 = % X，应为 % X", got, want)
	}
	if got := string(vipTitleBytes(nil, 6)); got != "V6Z0-" {
		t.Fatalf("空外号应只留前缀，实际 %q", got)
	}

	// 0x1E 外号槽 10B：5B 前缀 + 最多 4B 原外号（按双字节边界截）。
	long := []byte("1234567890123456")
	got := vipTitleBytes(long, 6)
	if len(got) != 9 || string(got) != "V6Z0-1234" {
		t.Fatalf("超长外号截断错误：%q (%d B)", got, len(got))
	}
}

// TestVipTitleInCharDataWire 前缀写进 0x1E 定宽槽后，读回仍与原字节一致。
func TestVipTitleInCharDataWire(t *testing.T) {
	name := []byte{0xA4, 0x70, 0xC2, 0xCE}
	title := []byte{0xA4, 0xB4, 0xBF, 0xC0}
	payload, err := buildCharPayload(name, vipTitleBytes(title, 6), 2824, 370, 310, 100000)
	if err != nil {
		t.Fatalf("构造 0x1E 失败: %v", err)
	}
	gotName, gotTitle, _, _, _, err := jyproto.ReadCharSlots(payload)
	if err != nil {
		t.Fatalf("读回 0x1E 槽位失败: %v", err)
	}
	if gotName != string(name) {
		t.Fatalf("名字槽被改：%q", gotName)
	}
	if want := string(append([]byte("V6Z0-"), title...)); gotTitle != want {
		t.Fatalf("外号槽 = %q，应为 %q", gotTitle, want)
	}
}

// TestVipStateStoreRoundTrip 开关与等级写进该角色存档的属性域，互不串号。
func TestVipStateStoreRoundTrip(t *testing.T) {
	withWebTestStore(t)
	const acc, other = uint32(777101), uint32(777102)

	st, err := readVipState(acc)
	if err != nil || st.Enabled || st.Level != 0 {
		t.Fatalf("未设置时应为关闭/0，实际 %+v err=%v", st, err)
	}
	if err := writeVipState(acc, vipState{Enabled: true, Level: 6}); err != nil {
		t.Fatal(err)
	}
	if err := writeVipState(other, vipState{Enabled: true, Level: 3}); err != nil {
		t.Fatal(err)
	}
	st, err = readVipState(acc)
	if err != nil || !st.Enabled || st.Level != 6 {
		t.Fatalf("读回角色 VIP 失败：%+v err=%v", st, err)
	}
	p, _, err := setup.store.Load(acc)
	if err != nil {
		t.Fatal(err)
	}
	if p.Attrs[attrVipEnabled] != 1 || p.Attrs[attrVipLevel] != 6 {
		t.Fatalf("属性键写错：%v", p.Attrs)
	}
	st, err = readVipState(other)
	if err != nil || !st.Enabled || st.Level != 3 {
		t.Fatalf("另一个角色被串改：%+v err=%v", st, err)
	}

	// 关掉角色后两个键都归零，下次登录不再发等级帧、不再自动拾取。
	if err := writeVipState(acc, vipState{Enabled: false, Level: 6}); err != nil {
		t.Fatal(err)
	}
	st, err = readVipState(acc)
	if err != nil || st.Enabled || st.effectiveLevel() != 0 {
		t.Fatalf("关闭后生效等级应为 0，实际 %+v err=%v", st, err)
	}
}

// TestVipConfigNoLongerDrivesState [vip]/[vipdebug] 已从配置移除，写了也不该生效。
func TestVipConfigNoLongerDrivesState(t *testing.T) {
	withWebTestStore(t)
	old := cfg
	defer func() { cfg = old }()
	cfg = defaultServerConfig()
	applyConfig([]byte("[vip]\nenabled=1\nlevel=6\n[vipdebug]\nenabled=1\nlevel=8\n"))
	st, err := readVipState(777103)
	if err != nil || st.Enabled || st.Level != 0 {
		t.Fatalf("配置项不应再驱动 VIP：%+v err=%v", st, err)
	}
}

// TestApplyVipStateLocked 会话初值与自动拾取随角色状态走，不读全局配置。
func TestApplyVipStateLocked(t *testing.T) {
	old := cfg
	defer func() { cfg = old }()
	cfg = defaultServerConfig()
	cfg.AutoPickup = false

	c := &Conn{evState: jyevents.NewState()}
	c.applyVipStateLocked(vipState{Enabled: true, Level: 6})
	if !c.vipEnabled || c.vipLevel != 6 || !c.autoPickupOn() {
		t.Fatalf("VIP6 应开自动拾取：%+v vipAuto=%v", c.vipState(), c.autoPickupOn())
	}
	if c.evState.Attrs[attrVipEnabled] != 1 || c.evState.Attrs[attrVipLevel] != 6 {
		t.Fatalf("在线账本没同步：%v", c.evState.Attrs)
	}
	c.applyVipStateLocked(vipState{Enabled: true, Level: 1})
	if c.autoPickupOn() {
		t.Fatal("等级 1 不应自动拾取")
	}
	c.applyVipStateLocked(vipState{Enabled: false, Level: 6})
	if c.effectiveVipLevel() != 0 || c.autoPickupOn() {
		t.Fatalf("关闭后应全部归零：等级 %d vipAuto=%v", c.effectiveVipLevel(), c.autoPickupOn())
	}
}

// TestSendVipLevelFrame 校验 0xA9 sub=0x97 sub2=0x40 逐字节结构；
// 关闭时发等级 0 清掉在线实体的 +0x323。
func TestSendVipLevelFrame(t *testing.T) {
	sock := &captureSock{}
	c := &Conn{log: &Logger{}, sock: sock, account: 123456}
	if err := c.sendVipLevelFrame(6); err != nil {
		t.Fatal(err)
	}
	frames := framesByCmd(sock, 0xA9)
	if len(frames) != 1 {
		t.Fatalf("应发 1 条 0xA9，实际 %d", len(frames))
	}
	want := []byte{0x97, 0x40, ' ', ' ', '1', '2', '3', '4', '5', '6', 0x06}
	if !bytes.Equal(frames[0], want) {
		t.Fatalf("0xA9 载荷 = % X，应为 % X", frames[0], want)
	}

	// 8 位账号不补空格；超过 8 位取末 8 位，保证记录仍为 8 字节。
	if got := buildVipLevelPayload(12345678, 0); !bytes.Equal(got[:2], []byte{0x97, 0x40}) ||
		string(got[2:10]) != "12345678" || got[10] != 0 {
		t.Fatalf("8 位账号载荷错误：% X", got)
	}
	if got := buildVipLevelPayload(123456789, 3); string(got[2:10]) != "23456789" {
		t.Fatalf("超长账号应截末 8 位，实际 %q", string(got[2:10]))
	}

	sock2 := &captureSock{}
	c2 := &Conn{log: &Logger{}, sock: sock2, account: 123456}
	if err := c2.sendVipLevelFrame(0); err != nil {
		t.Fatal(err)
	}
	frames2 := framesByCmd(sock2, 0xA9)
	if len(frames2) != 1 || frames2[0][10] != 0 {
		t.Fatalf("关闭时应发等级 0，实际 % X", frames2)
	}

	// 未开 VIP 的角色保持原版行为：登录落地后一条也不发。
	sock3 := &captureSock{}
	c3 := &Conn{log: &Logger{}, sock: sock3, account: 123456}
	c3.sendCurrentVipLevelFrame()
	if got := framesByCmd(sock3, 0xA9); len(got) != 0 {
		t.Fatalf("未开 VIP 不应发 0xA9，实际 %d 条", len(got))
	}
}

// TestSendLoginDisclaimer 登录免责声明走 0x14 sub=03，整段文本可编码为 Big5 且无缺字。
func TestSendLoginDisclaimer(t *testing.T) {
	safe := jyproto.SanitizeForBig5(loginDisclaimerText)
	if bytes.ContainsRune([]byte(safe), '?') {
		t.Fatalf("免责声明有字符无法转 Big5：%q", safe)
	}
	want, err := jyproto.BuildDialog14(jyproto.DialogSubSystem, safe)
	if err != nil {
		t.Fatalf("构造免责声明 0x14 失败: %v", err)
	}
	if len(want) > 249 {
		t.Fatalf("免责声明载荷 %d 字节，超出短包上限 249", len(want))
	}

	sock := &captureSock{}
	c := &Conn{log: &Logger{}, sock: sock}
	c.sendLoginDisclaimer()

	frames := framesByCmd(sock, 0x14)
	if len(frames) != 1 {
		t.Fatalf("应发 1 条免责声明，实际 %d", len(frames))
	}
	if !bytes.Equal(frames[0], want) {
		t.Fatalf("免责声明帧 = % X，应为 % X", frames[0], want)
	}
}

// TestSendVipLoginStatus VIP 等级文本走 0x14 sub=03，内容随角色状态变化。
func TestSendVipLoginStatus(t *testing.T) {
	sock := &captureSock{}
	c := &Conn{log: &Logger{}, sock: sock, vipEnabled: true, vipLevel: 3}
	c.sendVipLoginStatus()
	frames := framesByCmd(sock, 0x14)
	if len(frames) != 1 {
		t.Fatalf("应发 1 条 VIP 文本，实际 %d", len(frames))
	}
	want, err := jyproto.BuildDialog14(jyproto.DialogSubSystem, "VIP等級﹕3級﹗")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(frames[0], want) {
		t.Fatalf("VIP 文本 = % X，应为 % X", frames[0], want)
	}

	sock2 := &captureSock{}
	c2 := &Conn{log: &Logger{}, sock: sock2}
	c2.sendVipLoginStatus()
	if got := framesByCmd(sock2, 0x14); len(got) != 0 {
		t.Fatalf("未开 VIP 不应发文本，实际 %d 条", len(got))
	}
}
