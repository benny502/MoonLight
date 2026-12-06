package main

// 回归：消点成功后**不得**重发已学武功整表（文档 72 §13 的结论已在 12-06 推翻）。
//
// 真帧来源：2026-12-04 16:57–17:00 用户会话日志。
//
//	16:57:31 C->S 0x5E 师傅39023/武功3921/投1 → S->C 0x68（只见 0x68，无 0xAA/0x70）
//	16:57:34 C->S 0x5E 师傅39023/武功8006/投1 → S->C 0x68 + 4×0x7B（仍无 0xAA/0x70）
//	16:57:45 C->S 0x61 05 51 0F → S->C 0x6E 05 51 0F（灯笼勾蒋家心法 3921）
//	17:00   战斗仍出「易筋经」飘字
//
// 当时的判断是「消点不调 sendSkillList，所以客户端武功表是空的，才导致飘字不对」，
// 于是在 handleLearn5E 里补了一次 sendSkillList。
//
// 2026-12-06 实测推翻该判断：临时跳过这一帧后，
// 新学的搏击格斗在武学面板正常出现、基本内功的等级与熟练度即时更新、精稳定 450，
// 三项全对。真帧本来就不发，说明客户端确实拿 0x68 自己回显。
// 而补的这一帧排在 0x7B 回填之后，客户端处理武功表时会重建武功对象、连带重算
// 精气神，把刚回填的精冲成 0 —— 正是「消点扣光精」的根因。
//
// 拜师（handleLearnMaster）与登录（handleReady）路径仍照发，那是「新增一门武功」的场景。

import (
	"os"
	"strings"
	"testing"
)

// TestLearn3921GoesToAA 锁定用户真帧里那两门武功的通道归属：
// 蒋家心法 3921 是进阶武学 → 0xAA；基本内功 8006 → 0x70。
func TestLearn3921GoesToAA(t *testing.T) {
	skills := map[int]int{3921: 1, 8006: 1}
	expOf := func(id int) int {
		if id == 3921 {
			return 5
		}
		return 12
	}
	basics, advanced, _ := splitSkillRows(skills, expOf, func(id int) bool { return true })

	if len(basics) != 1 || basics[0].ID != 8006 {
		t.Fatalf("基本槽应为 [8006]，实际 %+v", basics)
	}
	if len(advanced) != 1 || advanced[0].ID != 3921 {
		t.Fatalf("进阶槽应为 [3921 蒋家心法]，实际 %+v", advanced)
	}

	// 0xAA 载荷真字节：{u16 id, u16 level, u32 exp} 小端。
	got := buildSkillListAA(advanced)
	want := []byte{0x51, 0x0F, 0x01, 0x00, 0x05, 0x00, 0x00, 0x00}
	if len(got) != len(want) {
		t.Fatalf("0xAA 载荷长度 %d，应为 %d：% X", len(got), len(want), got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("0xAA 载荷第 %d 字节 = 0x%02X，应为 0x%02X：% X", i, got[i], want[i], got)
		}
	}
}

// TestLearn5ECallsSendSkillList 源码级守护：消点成功路径必须重发整表。
// 不用反射/打桩是因为 Conn 依赖真实 socket 与 setup 全局；这里只守住
// "函数体内有调用" 这一不变量，防止后续重构再次把这一行删掉。
func TestLearn5EDoesNotResendSkillList(t *testing.T) {
	src, err := os.ReadFile("handlers.go")
	if err != nil {
		t.Fatal(err)
	}
	s := string(src)
	start := strings.Index(s, "func handleLearn5E(")
	if start < 0 {
		t.Fatal("找不到 handleLearn5E")
	}
	// 取到下一个顶层 func 为止
	rest := s[start:]
	end := strings.Index(rest[1:], "\nfunc ")
	if end < 0 {
		t.Fatal("找不到 handleLearn5E 函数末尾")
	}
	body := rest[:end+1]
	if strings.Contains(body, "c.sendSkillList()") {
		t.Fatal("handleLearn5E 不应再调用 c.sendSkillList()：" +
			"0x68 已带全新等级与熟练度，客户端能自己回显（2026-12-06 实测）；" +
			"且该帧排在 0x7B 之后会把刚回填的精冲成 0")
	}
	// 2026-12-04：私服魔改为「消点不扣精」后，客户端本地扣的精不会上报，
	// 服务端必须在成功路径上回权威当前值，否则面板会被客户端自己扣到 0。
	// §21 修正：回填帧必须走 sendLearnVitalsBurst（官服 2×48B 全量 + 24B 当前），
	// 且调用点在 applyLearnCaps 的 4 帧上限之后 —— 单帧 sendVitals 会在上限帧前发，
	// 客户端处理上限变化后把当前值清成 0（用户实测 21:22）。
	if !strings.Contains(body, "c.sendLearnVitalsBurst()") {
		t.Fatal("handleLearn5E 免费消点路径未调用 c.sendLearnVitalsBurst()：" +
			"客户端面板精会停留在本地扣减后的值（用户实测 1000+ 精消 1 点见底）")
	}
	applyIdx := strings.Index(body, "c.applyLearnCaps(")
	refillIdx := strings.Index(body, "c.sendLearnVitalsBurst()")
	if applyIdx < 0 || refillIdx < 0 || refillIdx < applyIdx {
		t.Fatal("sendLearnVitalsBurst 必须在 applyLearnCaps 之后：" +
			"上限帧后到的当前值帧会被客户端用来刷新面板（文档 72 §21）")
	}
}
