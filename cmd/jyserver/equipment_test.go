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
