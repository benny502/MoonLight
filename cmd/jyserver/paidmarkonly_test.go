package main

// 文档 72 §37 / 拜师流程文档第 4 节：2824/5 是**数据串行**，必须停用。
//
// 2824/5 是已拜师树（页4 → 页5）的末级页，但它写的是
//
//	属:金钱:-300;标记:50564:1
//
// 而 50564 在 data/标记.csv 里叫「山居学武标记」，归属 1501 山居
// （1501/16 是 `标记:50564:-1;物品:40456:1`，把标记扣掉换个物品）。
// 整张事件表只有这两处用到 50564，2824/5 显然是复制山居那行时地图号没改。
//
// 危害（2026-12-05 18:23:33 实测）：
//
//	执行事件 map=2824 页=5 → 【事件5】金钱 -300、标记 50564=1（余 99700 两）
//
// 已经拜过师的玩家点页 5 被再扣 300 两，还多了一个假的山居标记。
//
// 而且 50564 根本到不了客户端：markAsItemID 只认 50505，所以它既不走 0x77
// 也不进 0x1E 物品区，纯属服务端账本里的脏数据，不可能影响对话树分支。
//
// 处置：把这一行的开关改成 0（停用而不是删除）。因为还不能排除
// 「2824 是张大图、页 5 其实是另一个 NPC 的事件、只是 (地图,页id) 这个键撞了」
// 这种可能，留着原行等以后按 NPC 身份区分时再判。
//
// 真正的重复收费防护在 paidMarkOf（见 eventfee_test.go），与排斥条件列无关。

import (
	"testing"

	"jyserver/internal/jyevents"
)

// 2824/5 必须保持停用，否则已拜师玩家点页 5 会被多扣 300 两并写入山居标记。
func TestPaidPage2824_5Disabled(t *testing.T) {
	sc, err := jyevents.LoadFile("data/事件.csv")
	if err != nil {
		t.Fatalf("载入事件表失败: %v", err)
	}
	e, ok := sc.Get(2824, 5)
	if !ok {
		t.Fatal("(2824,5) 应保留在事件表里（停用而非删除），实际已不存在")
	}
	if e.Enabled {
		t.Fatal("(2824,5) 必须停用：它写的是 50564 山居学武标记，与京城武馆无关；" +
			"启用会让已拜师玩家点页 5 再扣 300 两（2026-12-05 18:23:33 已发生过）")
	}
}

// 行为级回归：真的走一次 execClickEvent(2824,5)，必须一分钱不扣、一个标记不写。
// 这是「已拜师玩家点页 5 被多扣 300 两」那个 bug 的直接防线。
func TestPage2824_5ChargesNothing(t *testing.T) {
	sc, err := jyevents.LoadFile("data/事件.csv")
	if err != nil {
		t.Fatalf("载入事件表失败: %v", err)
	}
	oldEvents, oldMoney := setup.events, setup.money
	setup.events, setup.money = sc, 1000
	defer func() { setup.events, setup.money = oldEvents, oldMoney }()

	sock := &captureSock{}
	c := &Conn{log: &Logger{}, sock: sock}
	c.evState = jyevents.NewState()
	c.moneyNow, c.moneyInit = 1000, true

	c.execClickEvent(2824, 5)

	if c.moneyNow != 1000 {
		t.Fatalf("页 5 已停用，不该扣钱：期望 1000，实际 %d（扣了 %d）", c.moneyNow, 1000-c.moneyNow)
	}
	if v := c.evState.Marks[50564]; v != 0 {
		t.Fatalf("页 5 已停用，不该写 50564：实际 %d", v)
	}
}

// 收费判定只看标记，不看门派：Sect 传任何值都不影响结果。
// 服务端 CondCtx 从未传过 Sect，门派恒为 0，事件表里的「无门派」条件形同虚设，
// 所以 2824/3 的 need 列必须留空，别再把门派条件加回去。
func TestPaidEventJudgedByMarkOnly(t *testing.T) {
	sc, err := jyevents.LoadFile("data/事件.csv")
	if err != nil {
		t.Fatalf("载入事件表失败: %v", err)
	}
	e, ok := sc.Get(2824, 3)
	if !ok {
		t.Fatal("事件表应含 (2824,3)")
	}
	if e.NeedCond != "" {
		t.Fatalf("(2824,3) 的 need 条件应为空（不判断门派），实际 %q", e.NeedCond)
	}

	// 没有 50505：应当放行收费，且与门派无关。
	for _, sect := range []int32{0, 1, 99} {
		pass, why := e.Check(jyevents.CondCtx{Money: 100000, Marks: map[uint32]int32{}, Sect: sect})
		if !pass {
			t.Fatalf("无 50505 标记时应放行收费（Sect=%d），却被拦：%s", sect, why)
		}
	}

	// 已付费标记由 paidMarkOf 识别，排斥条件列留空也能拦住第二次扣钱。
	if got, ok := paidMarkOf(e); !ok || got != 50505 {
		t.Fatalf("(2824,3) 的已付费标记应=50505，实际=%d（识别=%v）", got, ok)
	}
}
