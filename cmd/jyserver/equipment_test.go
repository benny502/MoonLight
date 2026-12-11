package main

import (
	"encoding/binary"
	"testing"

	"jyserver/internal/jydata"
	"jyserver/internal/jyevents"
	"jyserver/internal/jyproto"
)

// 2026-12-07 用户实际穿的 3 件传家宝，逐字节照 Go 服日志。
var (
	equipHeirloomBlade = []byte{0x01, 0x06, 0x27, 0x2B, 0x00, 0x00, 0x14} // 刀 / 11047 / 耐久20
	equipHeirloomRobe  = []byte{0x01, 0x03, 0xB2, 0x69, 0x00, 0x00, 0xC8} // 衣 / 27058 / 耐久200
	equipHeirloomShoe  = []byte{0x01, 0x09, 0xAC, 0x65, 0x00, 0x00, 0xC8} // 鞋 / 26028 / 耐久200
)

func withItemEquipConn(t *testing.T) (*Conn, *captureSock, func()) {
	t.Helper()
	c, sock, done := withEquipConn(t)
	oldStore := setup.store
	setup.store = nil // 不写真实存档
	setup.tables.Equipment = map[uint32]*jydata.Equipment{
		11047: {ItemID: 11047, Name: "传家宝刀", Attack: 40, Durability: 20},
		27058: {ItemID: 27058, Name: "传家宝衣", Defense: 35, Durability: 200},
		26028: {ItemID: 26028, Name: "传家宝鞋", Defense: 10, Durability: 200},
	}
	c.account = 0x01020304 // 让账号字节固定为 04 03 02 01，便于钉住应答帧
	for _, id := range []int{11047, 27058, 26028} {
		c.evState.Items[id] = 1
	}
	return c, sock, func() {
		setup.store = oldStore
		done()
	}
}

// TestEquipItem15RealFrame 回归：真帧 7 字节必须按 `<01><pos><u16 id><00 00><耐久>` 解，
// 不能照私服源码把末字节当状态位；应答是 0x17 而不是 0x15。
func TestEquipItem15RealFrame(t *testing.T) {
	c, sock, done := withItemEquipConn(t)
	defer done()

	handleEquipItem15(c, equipHeirloomBlade)

	acks := framesByCmd(sock, cmdEquipAck17)
	want := []byte{0x04, 0x03, 0x02, 0x01, 0x06, 0x27, 0x2B, 0x00, 0x00, 0x14}
	if len(acks) != 1 || string(acks[0]) != string(want) {
		t.Fatalf("穿装备 0x17 应答不符：want % X got % X", want, acks)
	}
	if got := c.evState.Attrs[itemEquipAttrKey(0x06)]; got != 11047 {
		t.Fatalf("武器槽物品 ID = %d，期望 11047", got)
	}
	if got := c.evState.Attrs[itemEquipDuraAttrKey(0x06)]; got != 20 {
		t.Fatalf("武器槽耐久 = %d，期望 20", got)
	}
	if got := c.evState.Attrs[attrTotalWeaponStrength]; got != 40 {
		t.Fatalf("总共武器强度 = %d，期望 40", got)
	}
	// 穿上的物品不扣背包（私服只写 renwu.wuqi，不从物品表删除）
	if c.evState.Items[11047] != 1 {
		t.Fatalf("穿装备不该扣背包：%+v", c.evState.Items)
	}
}

// TestEquipStrengthAndUnequip16 回归：防具从 装备数据.csv 的防御列累加，
// 脱装备优先匹配「已穿」的槽，避免把前导 01 误当成头盔。
func TestEquipStrengthAndUnequip16(t *testing.T) {
	c, sock, done := withItemEquipConn(t)
	defer done()

	handleEquipItem15(c, equipHeirloomRobe)
	handleEquipItem15(c, equipHeirloomShoe)
	if got := c.evState.Attrs[attrTotalArmorStrength]; got != 45 {
		t.Fatalf("总防具强度 = %d，期望 35+10=45", got)
	}

	// 兼容 `<01><03>` 形态；两个字节都是合法槽位时，选已穿的那个。
	handleUnequipItem16(c, []byte{0x01, 0x03})
	acks := framesByCmd(sock, cmdUnequipAck18)
	want := []byte{0x04, 0x03, 0x02, 0x01, 0x03}
	if len(acks) != 1 || string(acks[0]) != string(want) {
		t.Fatalf("脱装备 0x18 应答不符：want % X got % X", want, acks)
	}
	if got := c.evState.Attrs[attrTotalArmorStrength]; got != 10 {
		t.Fatalf("脱衣后总防具强度 = %d，期望 10", got)
	}
	if got := c.evState.Attrs[itemEquipAttrKey(0x03)]; got != 0 {
		t.Fatalf("衣服槽未清空：%d", got)
	}
}

// TestClassicWeaponAtkUsesEquipment 回归：classic 模型必须读到真实装备强度，
// 不再是恒返 0 的占位实现。
func TestClassicWeaponAtkUsesEquipment(t *testing.T) {
	c, _, done := withItemEquipConn(t)
	defer done()

	handleEquipItem15(c, equipHeirloomBlade)
	if got := classicWeaponAtkOf(c, setup.tables); got != 40 {
		t.Fatalf("classic WeaponA = %v，期望 40", got)
	}
}

// TestEquipNegativeAttrDebuff 回归：装备表的负数减益必须真的作用到玩家七维，
// 脱下后原样还原。真表里的「(精九)噬天战甲」臂力 -2、「大锅盖」悟性 -24。
func TestEquipNegativeAttrDebuff(t *testing.T) {
	c, _, done := withItemEquipConn(t)
	defer done()

	setup.tables.Equipment[11047] = &jydata.Equipment{
		ItemID: 11047, Name: "重甲", Attack: 40,
		Strength: -2, Comprehension: -24,
	}
	c.evState.Attrs["臂力"] = 16
	c.evState.Attrs["悟性"] = 30

	handleEquipItem15(c, equipHeirloomBlade)
	if got := c.evState.Attrs["臂力"]; got != 14 {
		t.Errorf("穿重甲后臂力 = %d，期望 16-2=14", got)
	}
	if got := c.evState.Attrs["悟性"]; got != 6 {
		t.Errorf("穿重甲后悟性 = %d，期望 30-24=6", got)
	}

	handleUnequipItem16(c, []byte{0x01, 0x06})
	if got := c.evState.Attrs["臂力"]; got != 16 {
		t.Errorf("脱重甲后臂力 = %d，期望还原为 16", got)
	}
	if got := c.evState.Attrs["悟性"]; got != 30 {
		t.Errorf("脱重甲后悟性 = %d，期望还原为 30", got)
	}
}

// TestEquipAttrRefresh7B 回归：官服穿/脱装备后跟一条 0x7B 六项面板刷新
// （2026-12-08 equip2.pcap 定案）。抓包真值：
//
//	脱神佑刀  1F=24 20=27 19=367 2F=0   30=0 24=20
//	穿神佑刀  1F=24 20=28 19=375 2F=110 30=0 24=20
//
// 顺序照真帧，不要 sort；悟性 +1 同时把神上限推 +8。
func TestEquipAttrRefresh7B(t *testing.T) {
	c, sock, done := withItemEquipConn(t)
	defer done()

	blessedBlade := []byte{0x01, 0x06, 0xA3, 0x2B, 0x00, 0x00, 0x64} // 11171=0x2BA3 耐久100
	setup.tables.Equipment[11171] = &jydata.Equipment{
		ItemID: 11171, Name: "神佑刀", Attack: 110, Comprehension: 1,
	}
	c.evState.Items[11171] = 1
	c.evState.Attrs["胆识"] = 24
	c.evState.Attrs["悟性"] = 27
	c.evState.Attrs["根骨"] = 20
	// 神上限基线在 vit.shen_max 域，官服抓包真值 367（悟性27）；不是 Attrs["神上限"]。
	c.storeVitalsLocked(vitals{ShenMax: 367})

	handleEquipItem15(c, blessedBlade)

	frames := framesByCmd(sock, cmdAttr7B)
	if len(frames) != 1 {
		t.Fatalf("穿装备后 0x7B 帧数 = %d，期望 1", len(frames))
	}
	wantOn := buildAttrAck7B(
		AttrEntry{ID: AttrIDCourage, Value: 24},
		AttrEntry{ID: AttrIDWisdom, Value: 28},
		AttrEntry{ID: AttrIDFortune, Value: 0},
		AttrEntry{ID: AttrIDConstancy, Value: 0},
		AttrEntry{ID: AttrIDAgility, Value: 0},
		AttrEntry{ID: AttrIDShenMax, Value: 375},
		AttrEntry{ID: AttrIDWeaponPow, Value: 110},
		AttrEntry{ID: AttrIDArmorPow, Value: 0},
		AttrEntry{ID: AttrIDConstitution, Value: 20},
		AttrEntry{ID: AttrIDStrength, Value: 0}, // 推断项，本测试未设臂力
	)
	if string(frames[0]) != string(wantOn) {
		t.Fatalf("穿神佑刀 0x7B 不符：want % X got % X", wantOn, frames[0])
	}

	// 帧序：0x17 穿装备应答在前，0x7B 面板刷新在后（官服 0x76 → 0x7B）。
	idx17, idx7B := -1, -1
	for i, f := range sock.frames {
		if len(f) < 4 || f[0] != 0xF4 {
			continue
		}
		if f[3] == cmdEquipAck17 && idx17 < 0 {
			idx17 = i
		}
		if f[3] == cmdAttr7B && idx7B < 0 {
			idx7B = i
		}
	}
	if idx17 < 0 || idx7B < 0 || idx17 >= idx7B {
		t.Fatalf("帧序错：0x17@%d 0x7B@%d，期望 0x17 在前", idx17, idx7B)
	}

	handleUnequipItem16(c, []byte{0x01, 0x06})

	frames = framesByCmd(sock, cmdAttr7B)
	if len(frames) != 2 {
		t.Fatalf("脱装备后累计 0x7B 帧数 = %d，期望 2", len(frames))
	}
	wantOff := buildAttrAck7B(
		AttrEntry{ID: AttrIDCourage, Value: 24},
		AttrEntry{ID: AttrIDWisdom, Value: 27},
		AttrEntry{ID: AttrIDFortune, Value: 0},
		AttrEntry{ID: AttrIDConstancy, Value: 0},
		AttrEntry{ID: AttrIDAgility, Value: 0},
		AttrEntry{ID: AttrIDShenMax, Value: 367},
		AttrEntry{ID: AttrIDWeaponPow, Value: 0},
		AttrEntry{ID: AttrIDArmorPow, Value: 0},
		AttrEntry{ID: AttrIDConstitution, Value: 20},
		AttrEntry{ID: AttrIDStrength, Value: 0}, // 推断项，本测试未设臂力
	)
	if string(frames[1]) != string(wantOff) {
		t.Fatalf("脱神佑刀 0x7B 不符：want % X got % X", wantOff, frames[1])
	}
}

// TestEquipAttrRefresh7BArmorSlot 回归：防具槽穿脱只动 0x30 防具强度，
// 不误写 0x2F 武器强度；悟性不变时神上限也不该漂。
func TestEquipAttrRefresh7BArmorSlot(t *testing.T) {
	c, sock, done := withItemEquipConn(t)
	defer done()

	setup.tables.Equipment[27058] = &jydata.Equipment{
		ItemID: 27058, Name: "神佑袍", Defense: 90,
	}
	c.evState.Attrs["悟性"] = 30

	handleEquipItem15(c, equipHeirloomRobe)

	frames := framesByCmd(sock, cmdAttr7B)
	if len(frames) != 1 {
		t.Fatalf("穿防具后 0x7B 帧数 = %d，期望 1", len(frames))
	}
	got := map[byte]int64{}
	for off := 0; off+6 <= len(frames[0]); off += 6 {
		got[frames[0][off]] = int64(binary.LittleEndian.Uint32(frames[0][off+2 : off+6]))
	}
	if got[AttrIDWeaponPow] != 0 || got[AttrIDArmorPow] != 90 {
		t.Fatalf("强度刷新错：武器=%d 防具=%d，期望 0/90", got[AttrIDWeaponPow], got[AttrIDArmorPow])
	}
	if got[AttrIDWisdom] != 30 {
		t.Fatalf("悟性被防具误改：%d", got[AttrIDWisdom])
	}
}

// TestCharDataItemEquipBlock 钉住 0x1E 装备区布局（2026-12-07 定案）：
// 起点 = 0x7 + 物品条数*5，9 槽 × 5 字节 `<u16 id><00 00><耐久>`，
// 且绝不能压到装备区之后的 u32 账号字段。
//
// 依据：官服 1413 模板条数 90 → 装备区 0x1C9..0x1F6（45 字节全 0），
// 紧随其后就是 u32 账号 —— 与私服 0x1E 里
// `物品加标记总封包 + 装备封包 + 账号` 的字段顺序一致。
func TestCharDataItemEquipBlock(t *testing.T) {
	payload := jyproto.CharTemplateNew()
	start, err := charDataItemEquipOffset(payload)
	if err != nil {
		t.Fatalf("算装备区起点失败: %v", err)
	}
	if start != 0x1C9 {
		t.Fatalf("1413 模板装备区起点 = 0x%X，期望 0x1C9", start)
	}
	accountBefore := binary.LittleEndian.Uint32(payload[start+45 : start+49])

	st := jyevents.NewState()
	st.Attrs[itemEquipAttrKey(0x03)] = 27058 // 衣服 → 索引 2
	st.Attrs[itemEquipDuraAttrKey(0x03)] = 200
	st.Attrs[itemEquipAttrKey(0x06)] = 11047 // 武器 → 索引 5
	st.Attrs[itemEquipDuraAttrKey(0x06)] = 20
	st.Attrs[itemEquipAttrKey(0x09)] = 26028 // 鞋子 → 索引 8
	st.Attrs[itemEquipDuraAttrKey(0x09)] = 200

	n, err := patchCharDataItemEquip(payload, st)
	if err != nil {
		t.Fatalf("写装备区失败: %v", err)
	}
	if n != 3 {
		t.Fatalf("写入件数 = %d，期望 3", n)
	}

	slot := func(idx int) []byte {
		off := start + idx*charItemEquipSlotStep
		return payload[off : off+charItemEquipSlotStep]
	}
	cases := []struct {
		idx  int
		name string
		want []byte
	}{
		{2, "衣服", []byte{0xB2, 0x69, 0x00, 0x00, 0xC8}}, // 27058 = 0x69B2
		{5, "武器", []byte{0x27, 0x2B, 0x00, 0x00, 0x14}}, // 11047 = 0x2B27
		{8, "鞋子", []byte{0xAC, 0x65, 0x00, 0x00, 0xC8}}, // 26028 = 0x65AC
	}
	for _, c := range cases {
		if got := slot(c.idx); string(got) != string(c.want) {
			t.Fatalf("%s槽字节不符：want % X got % X", c.name, c.want, got)
		}
	}
	if got := slot(0); string(got) != string([]byte{0, 0, 0, 0, 0}) {
		t.Fatalf("头盔空槽不是全 0：% X", got)
	}
	if got := binary.LittleEndian.Uint32(payload[start+45 : start+49]); got != accountBefore {
		t.Fatalf("账号字段被覆盖：before %d after %d", accountBefore, got)
	}
}

// TestCharDataMarksThenEquip 回归：标记会把物品区撑长 5 字节/条，
// 装备区必须跟着后移，否则会把装备写到账号字段上。
func TestCharDataMarksThenEquip(t *testing.T) {
	payload := jyproto.CharTemplateNew()
	before, err := charDataItemCount(payload)
	if err != nil {
		t.Fatalf("读条数失败: %v", err)
	}

	st := jyevents.NewState()
	st.Marks[50505] = 1
	st.Attrs[itemEquipAttrKey(0x06)] = 11047
	st.Attrs[itemEquipDuraAttrKey(0x06)] = 20

	out, n, err := patchCharDataMarks(payload, st)
	if err != nil || n != 1 {
		t.Fatalf("插标记：n=%d err=%v", n, err)
	}
	if len(out) != len(payload)+5 {
		t.Fatalf("载荷长度 = %d，期望 %d", len(out), len(payload)+5)
	}
	after, err := charDataItemCount(out)
	if err != nil {
		t.Fatalf("读新条数失败: %v", err)
	}
	if after != before+1 {
		t.Fatalf("物品条数 = %d，期望 %d", after, before+1)
	}
	// 插入的标记记录必须在物品区末尾、装备区之前
	off := charItemSlotStart + (after-1)*charItemSlotStep
	if got := out[off : off+5]; string(got) != string([]byte{0x49, 0xC5, 0x00, 0x00, 0xC8}) {
		t.Fatalf("标记记录 = % X，期望 49 C5 00 00 C8", got)
	}

	if _, err := patchCharDataItemEquip(out, st); err != nil {
		t.Fatalf("撑长后写装备区失败: %v", err)
	}
	start, err := charDataItemEquipOffset(out)
	if err != nil {
		t.Fatalf("算新装备区起点失败: %v", err)
	}
	if start != 0x1C9+5 {
		t.Fatalf("撑长后装备区起点 = 0x%X，期望 0x1CE", start)
	}
	if got := out[start+5*charItemEquipSlotStep : start+6*charItemEquipSlotStep]; string(got) != string([]byte{0x27, 0x2B, 0x00, 0x00, 0x14}) {
		t.Fatalf("武器槽 = % X，期望 27 2B 00 00 14", got)
	}
}

// TestUnequip16UsesSecondByteAsSlot 回归：真帧 `<01><pos>` 的前导 01 是协议前缀，
// 不是头盔槽。2026-12-08 实测翻车：客户端发 `01 07` 想脱护腕，头盔也穿着东西，
// 旧实现把 01 当候选槽并优先命中，结果脱了头盔、护腕还在。
func TestUnequip16UsesSecondByteAsSlot(t *testing.T) {
	c, _, done := withItemEquipConn(t)
	defer done()

	// 头盔和护腕都穿上，再只脱护腕（pos=07）
	setup.tables.Equipment[25092] = &jydata.Equipment{ItemID: 25092, Name: "大锅盖", Defense: 50}
	setup.tables.Equipment[22006] = &jydata.Equipment{ItemID: 22006, Name: "强效护手", Defense: 55}
	c.evState.Items[25092] = 1
	c.evState.Items[22006] = 1
	handleEquipItem15(c, []byte{0x01, 0x01, 0x04, 0x62, 0x00, 0x00, 0xC8}) // 头盔 25092
	handleEquipItem15(c, []byte{0x01, 0x07, 0xF6, 0x55, 0x00, 0x00, 0x64}) // 护腕 22006

	handleUnequipItem16(c, []byte{0x01, 0x07}) // 客户端要脱护腕

	if got := c.evState.Attrs[itemEquipAttrKey(0x07)]; got != 0 {
		t.Errorf("护腕槽未清空：%d（期望 0）", got)
	}
	if got := c.evState.Attrs[itemEquipAttrKey(0x01)]; got != 25092 {
		t.Errorf("头盔被误脱：%d（期望仍是 25092）", got)
	}
}

// TestEquipAttrRefreshShenMaxFromVitals 回归：神上限基线必须读 vit.shen_max，
// 不是 Attrs["神上限"]（后者不存在）。2026-12-08 实测旧代码出现
// 「脱装备神上限=8 / 穿减益装备跳回 308」的乱跳。
func TestEquipAttrRefreshShenMaxFromVitals(t *testing.T) {
	c, sock, done := withItemEquipConn(t)
	defer done()

	setup.tables.Equipment[25092] = &jydata.Equipment{
		ItemID: 25092, Name: "大锅盖", Defense: 50, Comprehension: -24,
	}
	c.evState.Items[25092] = 1
	c.evState.Attrs["悟性"] = 31
	c.storeVitalsLocked(vitals{ShenMax: 308}) // 存档基线

	handleEquipItem15(c, []byte{0x01, 0x01, 0x04, 0x62, 0x00, 0x00, 0xC8})

	frames := framesByCmd(sock, cmdAttr7B)
	if len(frames) != 1 {
		t.Fatalf("0x7B 帧数 = %d，期望 1", len(frames))
	}
	// 悟性 31-24=7，神上限 308 + (-24)*8 = 116（不是 0+(-24)*8<0→308）
	got := map[byte]int64{}
	for off := 0; off+6 <= len(frames[0]); off += 6 {
		got[frames[0][off]] = int64(binary.LittleEndian.Uint32(frames[0][off+2 : off+6]))
	}
	if got[AttrIDWisdom] != 7 {
		t.Errorf("悟性 = %d，期望 7", got[AttrIDWisdom])
	}
	if got[AttrIDShenMax] != 116 {
		t.Errorf("神上限 = %d，期望 308-24*8=116", got[AttrIDShenMax])
	}
}

// TestEquipAttrRefreshStrength 回归：装备的臂力增减必须进刷新帧最后一条（0x1E 推断项）。
// 真表「破龙帽 25025」臂力 -5：25 → 20，脱下还原 25。
func TestEquipAttrRefreshStrength(t *testing.T) {
	c, sock, done := withItemEquipConn(t)
	defer done()

	setup.tables.Equipment[25025] = &jydata.Equipment{
		ItemID: 25025, Name: "破龙帽", Defense: 5, Strength: -5,
	}
	c.evState.Items[25025] = 1
	c.evState.Attrs["臂力"] = 25

	handleEquipItem15(c, []byte{0x01, 0x01, 0xC1, 0x61, 0x00, 0x00, 0x02}) // 25025=0x61C1 耐久2
	if got := c.evState.Attrs["臂力"]; got != 20 {
		t.Fatalf("穿破龙帽后臂力 = %d，期望 25-5=20", got)
	}
	frames := framesByCmd(sock, cmdAttr7B)
	if len(frames) != 1 {
		t.Fatalf("0x7B 帧数 = %d，期望 1", len(frames))
	}
	// 最后一条 6 字节就是臂力
	tail := frames[0][len(frames[0])-6:]
	want := []byte{AttrIDStrength, attrFlagSet, 20, 0, 0, 0}
	if string(tail) != string(want) {
		t.Fatalf("臂力刷新条目不符：want % X got % X（整帧 % X）", want, tail, frames[0])
	}

	handleUnequipItem16(c, []byte{0x01, 0x01})
	if got := c.evState.Attrs["臂力"]; got != 25 {
		t.Fatalf("脱破龙帽后臂力 = %d，期望还原 25", got)
	}
	frames = framesByCmd(sock, cmdAttr7B)
	if len(frames) != 2 {
		t.Fatalf("脱装备后 0x7B 帧数 = %d，期望 2", len(frames))
	}
	tail = frames[1][len(frames[1])-6:]
	want = []byte{AttrIDStrength, attrFlagSet, 25, 0, 0, 0}
	if string(tail) != string(want) {
		t.Fatalf("脱下后臂力条目不符：want % X got % X", want, tail)
	}
}

// TestEquipBleedDebuffMapsToStrength 回归：客户端把「流血<0」显示为臂力减益
// （用户截图强效护手 22006 显示臂力 -4，CSV 是臂力=0/流血=-4）。
// 全表流血<0 只有 4 件护手、臂力列都为 0；流血>0 的 682 件是武器特效不能碰。
func TestEquipBleedDebuffMapsToStrength(t *testing.T) {
	c, _, done := withItemEquipConn(t)
	defer done()

	// 强效护手 22006：流血 -4、臂力 0 → 客户端应显示臂力 -4
	setup.tables.Equipment[22006] = &jydata.Equipment{
		ItemID: 22006, Name: "强效护手", Defense: 55, Strength: 0, Bleed: -4,
	}
	c.evState.Items[22006] = 1
	c.evState.Attrs["臂力"] = 25

	handleEquipItem15(c, []byte{0x01, 0x07, 0xF6, 0x55, 0x00, 0x00, 0x64}) // 22006=0x55F6
	if got := c.evState.Attrs["臂力"]; got != 21 {
		t.Errorf("穿强效护手后臂力 = %d，期望 25-4=21（流血负值并入）", got)
	}
	handleUnequipItem16(c, []byte{0x01, 0x07})
	if got := c.evState.Attrs["臂力"]; got != 25 {
		t.Errorf("脱强效护手后臂力 = %d，期望还原 25", got)
	}

	// 血刀 11023：流血 +9 是攻击特效，不能并进臂力
	setup.tables.Equipment[11023] = &jydata.Equipment{
		ItemID: 11023, Name: "血刀", Attack: 100, Strength: 0, Bleed: 9,
	}
	c.evState.Items[11023] = 1
	handleEquipItem15(c, []byte{0x01, 0x06, 0xCF, 0x2B, 0x00, 0x00, 0x64}) // 11023=0x2BCF
	if got := c.evState.Attrs["臂力"]; got != 25 {
		t.Errorf("流血正值不该改臂力：得到 %d，期望 25", got)
	}
}

// TestEquipAttrRefreshClampsNegativeAttr 回归：多件减悟性装备把悟性打到负数时，
// 0x7B 必须下发 0（面板 u8/u32 无符号），不能发 u32 补码让客户端溢出。
// 同时账本保留真值 —— 脱装备要能还原，穿时夹断账本会永久丢资质。
// 2026-12-08 实测：悟性 -15 发出 `20 01 F1 FF FF FF`，面板溢出。
func TestEquipAttrRefreshClampsNegativeAttr(t *testing.T) {
	c, sock, done := withItemEquipConn(t)
	defer done()

	// 大锅盖 25092 悟性 -24 已穿（账本已含这 -24）；再穿砍柴刀 -2 → 账本 -19-2 = -21
	c.evState.Items[11199] = 1
	c.evState.Attrs["悟性"] = 5 - 24                  // 初始5，穿大锅盖后账本 -19
	c.evState.Attrs[itemEquipAttrKey(0x01)] = 25092 // 模拟已穿大锅盖
	setup.tables.Equipment[25092] = &jydata.Equipment{ItemID: 25092, Name: "大锅盖", Comprehension: -24}
	setup.tables.Equipment[11199] = &jydata.Equipment{ItemID: 11199, Name: "砍柴刀", Comprehension: -2}

	handleEquipItem15(c, []byte{0x01, 0x06, 0xBF, 0x2B, 0x00, 0x00, 0xC8}) // 11199=0x2BBF

	// 账本保留真值 -21，不能夹断
	if got := c.evState.Attrs["悟性"]; got != -21 {
		t.Fatalf("账本悟性 = %d，期望保留真值 5-24-2=-21", got)
	}
	frames := framesByCmd(sock, cmdAttr7B)
	if len(frames) != 1 {
		t.Fatalf("0x7B 帧数 = %d，期望 1", len(frames))
	}
	got := map[byte]int64{}
	for off := 0; off+6 <= len(frames[0]); off += 6 {
		got[frames[0][off]] = int64(binary.LittleEndian.Uint32(frames[0][off+2 : off+6]))
	}
	if got[AttrIDWisdom] != 0 {
		t.Errorf("面板悟性下发 = %d，期望夹到 0（不能发 u32 补码）", got[AttrIDWisdom])
	}
	// 神上限 = vit.shen_max(308) + 装备悟性和(-26)*8 = 100，正数原样下发
	if got[AttrIDShenMax] != 100 {
		t.Errorf("神上限下发 = %d，期望 308-26*8=100", got[AttrIDShenMax])
	}

	// 脱掉砍柴刀 → 悟性 -19；再脱大锅盖 → 回到 5（证明账本真值没丢）
	handleUnequipItem16(c, []byte{0x01, 0x06})
	if got := c.evState.Attrs["悟性"]; got != -19 {
		t.Errorf("脱砍柴刀后悟性 = %d，期望 -19", got)
	}
	handleUnequipItem16(c, []byte{0x01, 0x01})
	if got := c.evState.Attrs["悟性"]; got != 5 {
		t.Errorf("脱大锅盖后悟性 = %d，期望还原初始 5（账本真值被夹断会丢）", got)
	}
}

// TestEquipAttrRefresh7BSevenAttrs 回归：穿「粗布披风」(20001, 定力+1) 后，
// 0x7B 必须带齐七维的富源 0x21 / 定力 0x22 / 机敏 0x23。
// 2026-12-11 用户实测穿上后属性栏定力不变，根因是这三项漏在下发帧之外。
// 私服 `辅助.ecode:改变自身属性` 逐项发 `7B 21/22/23 01 <u32>`，id 已确证。
func TestEquipAttrRefresh7BSevenAttrs(t *testing.T) {
	c, sock, done := withItemEquipConn(t)
	defer done()

	setup.tables.Equipment[20001] = &jydata.Equipment{
		ItemID: 20001, Name: "粗布披风", Defense: 5, Constancy: 1,
	}
	c.evState.Items[20001] = 1
	c.evState.Attrs["臂力"] = 25
	c.evState.Attrs["胆识"] = 18
	c.evState.Attrs["悟性"] = 30
	c.evState.Attrs["富源"] = 16
	c.evState.Attrs["机敏"] = 15
	c.evState.Attrs["根骨"] = 19
	c.evState.Attrs["定力"] = 22 // 穿上 +1 → 23

	// 0x15 穿：pos=04 披风，itemID 20001=0x4E21，耐久 30
	handleEquipItem15(c, []byte{0x01, 0x04, 0x21, 0x4E, 0x00, 0x00, 0x1E})

	if got := c.evState.Attrs["定力"]; got != 23 {
		t.Fatalf("账本定力 = %d，期望 22+1=23", got)
	}

	frames := framesByCmd(sock, cmdAttr7B)
	if len(frames) != 1 {
		t.Fatalf("穿披风后 0x7B 帧数 = %d，期望 1", len(frames))
	}
	// 按 id 逐项查，顺序不在这里断言（另有用例钉死帧序）。
	want := map[byte]int32{
		AttrIDCourage: 18, AttrIDWisdom: 30,
		AttrIDFortune: 16, AttrIDConstancy: 23, AttrIDAgility: 15,
		AttrIDConstitution: 19, AttrIDStrength: 25, AttrIDArmorPow: 5,
	}
	p := frames[0]
	for len(p) >= 6 {
		id, val := p[0], int32(binary.LittleEndian.Uint32(p[2:6]))
		if w, ok := want[id]; ok {
			if val != w {
				t.Errorf("0x7B 属性 %02X = %d，期望 %d", id, val, w)
			}
			delete(want, id)
		}
		p = p[6:]
	}
	for id := range want {
		t.Errorf("0x7B 缺属性 %02X", id)
	}
}
