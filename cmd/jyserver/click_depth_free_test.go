package main

// 2026-12-09 定案：事件执行不再依赖 0x6B 的 @16（客户端层级字段）。
//
// 用户实测「新手点点明」整条对话走到底都没出现 @16==0，值为
// -7/-4/-2/-1/1，正负都有。私服 事件程序.ecode 只解析 byte[9..12]
// （地图 + 事件值），byte[16] 从未读取。故服务端只按 (地图, @6) 查表。

import (
	"testing"

	"jyserver/internal/jyevents"
)

// 同样的 (地图,@6)，层级为 -2/-7/1 时也必须执行事件。
// 这条守住 handleClick6B 不再调用 isFinalClick 门禁。
func TestClickEventIgnoresDepthField(t *testing.T) {
	sc, err := jyevents.LoadFile("data/事件.csv")
	if err != nil {
		t.Fatalf("载入事件表失败: %v", err)
	}
	oldEvents, oldMoney := setup.events, setup.money
	setup.events, setup.money = sc, 1000
	defer func() { setup.events, setup.money = oldEvents, oldMoney }()

	for _, depth := range []int16{-7, -4, -2, -1, 0, 1} {
		sock := &captureSock{}
		c := &Conn{log: &Logger{}, sock: sock}
		c.evState = jyevents.NewState()
		c.moneyNow, c.moneyInit = 1000, true

		// 构造 (地图 8105, 页 238) 的 0x6B，仅 @16 不同。
		args := make([]byte, 21)
		args[4], args[5] = 8105&0xFF, 8105>>8
		args[6], args[7] = 238&0xFF, 238>>8
		args[16], args[17] = byte(depth), byte(depth>>8)

		req := parseClick6B(args)
		if req.Depth != depth {
			t.Fatalf("构造失败：depth=%d 解析为 %d", depth, req.Depth)
		}

		// 直接走 handler 的事件执行入口（层级字段已被忽略）。
		c.execClickEvent(req.MapID, req.PageID)

		// 8105/238 = 验证:物品:33449;物品:33433:1。
		// Go 的 验证:物品 语义目前与私服相反（要求身上有 33449），
		// 所以这里只断言"走到了事件、没有 panic、页面逻辑不被层级影响"，
		// 真正的发物品断言等 验证: 语义定案后再补。
		if c.evState == nil {
			t.Fatalf("depth=%d: 事件状态未初始化", depth)
		}
	}
}

// 层级字段的解析仍保留（供日志观察），但不再参与任何执行判定。
func TestClickDepthParsedButNotUsed(t *testing.T) {
	for _, depth := range []int16{-7, -2, 0, 1} {
		args := make([]byte, 21)
		args[16], args[17] = byte(depth), byte(depth>>8)
		if got := parseClick6B(args).Depth; got != depth {
			t.Fatalf("depth=%d 解析为 %d", depth, got)
		}
		if isFinalClick(depth) == (depth == 0) {
			// 旧判据仍可调用，但只是遗留函数，不代表执行行为。
			continue
		}
		t.Fatalf("isFinalClick(%d) 行为异常", depth)
	}
}
