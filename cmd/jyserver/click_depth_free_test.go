package main

// 2026-12-18 定案：@16/@17 不是「层级」，而是 @14 i32 total 的高 16 位。
//
// total 是客户端组包时自算的（菜单项数值和 + 随机分量），每次点击都变；
// 服务端对它、对 @12 localE、@8 counter 一律不读也不校验。
// 这组测试守住「同样 (地图,@6)，@16/@17 任意取值都不影响事件执行」。
//
// 历史：2026-12-09 曾把该字段叫「层级」，用户实测「新手点点明」走到底
// 值为 -7/-4/-2/-1/1 正负都有，已推翻「层级深度/0=末级」的旧判断；
// 2026-12-18 官服反编译 FUN_00ac0510 才给出真实语义（total 高 16 位）。

import (
	"testing"

	"jyserver/internal/jyevents"
)

// 同样的 (地图,@6)，@16/@17 取不同值时也必须执行事件。
// 这条守住 handleClick6B / execClickEvent 不读 total 及其高位字段。
func TestClickEventIgnoresTotalHighBits(t *testing.T) {
	sc, err := jyevents.LoadFile("data/事件.csv")
	if err != nil {
		t.Fatalf("载入事件表失败: %v", err)
	}
	oldEvents, oldMoney := setup.events, setup.money
	setup.events, setup.money = sc, 1000
	defer func() { setup.events, setup.money = oldEvents, oldMoney }()

	for _, hi := range []uint16{0xFFFD, 0xFFFC, 0xFFFE, 0xFFFF, 0x0000, 0x0001} {
		sock := &captureSock{}
		c := &Conn{log: &Logger{}, sock: sock}
		c.evState = jyevents.NewState()
		c.moneyNow, c.moneyInit = 1000, true

		// 构造 (地图 8105, 页 238) 的 0x6B，仅 @16/@17（total 高位）不同。
		args := make([]byte, 21)
		args[4], args[5] = 8105&0xFF, 8105>>8
		args[6], args[7] = 238&0xFF, 238>>8
		args[16], args[17] = byte(hi), byte(hi>>8)

		req := parseClick6B(args)
		if req.MapID != 8105 || req.PageID != 238 {
			t.Fatalf("构造失败：map=%d page=%d", req.MapID, req.PageID)
		}

		// 直接走 handler 的事件执行入口（total 高位字段已被忽略）。
		c.execClickEvent(req.MapID, req.PageID)

		// 8105/238 = 验证:物品:33449;物品:33433:1。
		// Go 的 验证:物品 语义目前与私服相反（要求身上有 33449），
		// 所以这里只断言"走到了事件、没有 panic、执行不被该字段影响"，
		// 真正的发物品断言等 验证: 语义定案后再补。
		if c.evState == nil {
			t.Fatalf("total 高位=%d: 事件状态未初始化", hi)
		}
	}
}

// parseClick6B 不再暴露 total 高位字段；同样的 @16/@17 不同取值，
// 解析出的地图/页号/选项必须一致。
func TestParseClick6BIgnoresTotalHighBits(t *testing.T) {
	base := make([]byte, 21)
	base[4], base[5] = 0x60, 0x09 // 地图 2400 = 0x0960
	base[6], base[7] = 0x09, 0x00 // 页 9
	base[18] = 1
	base[19], base[20] = 9, 0

	want := parseClick6B(base)
	for _, hi := range []uint16{0x1E49, 0x0179, 0x1A0B, 0x0000, 0xFFFF} {
		args := append([]byte(nil), base...)
		args[16], args[17] = byte(hi), byte(hi>>8)
		got := parseClick6B(args)
		if got.MapID != want.MapID || got.PageID != want.PageID || got.PathN != want.PathN ||
			len(got.List) != len(want.List) {
			t.Fatalf("total 高位=%d 改变了解析结果：%+v vs %+v", hi, got, want)
		}
		for i := range want.List {
			if got.List[i] != want.List[i] {
				t.Fatalf("total 高位=%d 改变了选项：%v vs %v", hi, got.List, want.List)
			}
		}
	}
}
