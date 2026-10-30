package jyproto

import "testing"

// 这些断言把「客户端收包分发器」的静态结论钉进测试里，
// 证据见 逆向分析-11-S2C命令字表.md：
//   FUN_0065969c @0x65969C，跳转表 @0x6596D3（256 项），
//   24/27 个实测抓包命令字命中非 default 分支。

func TestS2CTableSize(t *testing.T) {
	// 分发器 switch 的作用域是 0..0xFF，表里必须 256 项齐全
	if got := len(s2cTable); got != 256 {
		t.Fatalf("S2C 表应有 256 项，实际 %d", got)
	}
	for i := 0; i < 256; i++ {
		if _, ok := s2cTable[byte(i)]; !ok {
			t.Fatalf("S2C 表缺少命令字 0x%02X", i)
		}
	}
}

func TestS2CSceneCommandsHaveHandlers(t *testing.T) {
	// 登录后剧本里实际会发的包，客户端必须都有分支，否则会被丢弃
	// （对应 README「五、场景剧本」那一批，以及 0x01/0x1E 登录链）
	cmds := []byte{
		0x01, // 登录响应
		0x1E, // 角色数据
		0x02, // 空包
		0x40, // NPC / 场景全量
		0x44, // 组织
		0xB0, // 总坛
		0x9D, // 关系表
		0x89, // 数据发送完成
		0x31, // 场景初始化完成
		0x14, // 系统讯息
		0xBC, // 公告
		0x99, // 移动速度
		0x6D, // 伐木区
		0xBE, // 终身弟子
		0x7B, // 人物属性
		0xA9, // 周期状态
		0xB6, // 大块场景数据
	}
	for _, c := range cmds {
		if !S2CHasHandler(c) {
			t.Errorf("S2C 0x%02X 应有处理函数，实际 %s", c, S2CDescribe(c))
		}
	}
}

func TestS2CClientToServerCommandsAreDefault(t *testing.T) {
	// 这几个是 C->S 命令（0x0C 集卡奖励、0x0E 比赛报名、0x19 就绪），
	// 客户端收包器里没有分支 —— 反过来说明这张表确实是 S2C 方向。
	for _, c := range []byte{0x00, 0x0C, 0x0E, 0x19} {
		if S2CHasHandler(c) {
			t.Errorf("S2C 0x%02X 不应有处理函数", c)
		}
	}
}

func TestS2CSharedStubIsNotTreatedAsHandled(t *testing.T) {
	// 0xC6/0xD2..0xFB/0xFD/0xFE 共用 FUN_00665c50（统一的「未处理」兜底），
	// 对服务端来说等价于没有处理。
	for _, c := range []byte{0xC6, 0xD2, 0xFB, 0xFD} {
		info, ok := LookupS2C(c)
		if !ok {
			t.Fatalf("S2C 表缺少 0x%02X", c)
		}
		if info.Kind != S2CShared {
			t.Errorf("0x%02X 应为 shared，实际 %s", c, info.Kind)
		}
		if S2CHasHandler(c) {
			t.Errorf("0x%02X 是共用兜底，不应报告为有处理", c)
		}
	}
}

func TestS2CKnownHandlerIdentity(t *testing.T) {
	// 抽查两个已人工确认语义的处理函数，防止表被误改：
	//   0x1E 角色数据 -> FUN_00661734（读 4 字节 id + 2 字节条数 + 变长串）
	//   0x31 场景初始化 -> FUN_006624d4
	cases := map[byte]string{
		0x1E: "FUN_00661734",
		0x31: "FUN_006624d4",
		0x01: "FUN_0065d610",
	}
	for c, want := range cases {
		info, ok := LookupS2C(c)
		if !ok {
			t.Fatalf("S2C 表缺少 0x%02X", c)
		}
		if info.Handler != want {
			t.Errorf("0x%02X 处理函数应为 %s，实际 %s", c, want, info.Handler)
		}
	}
}
