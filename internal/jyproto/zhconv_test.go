package jyproto

import "testing"

// 我们发往客户端的文本必须都能编成 Big5，否则整条消息会丢
func TestSanitizeForBig5CoversOurTexts(t *testing.T) {
	cases := []string{
		"【事件9】金钱 -800", // 事件反馈（数据表简体）
		"【師傅】王虎　傳你蔣家心法、中鋒刀法，已記入武學。", // 学武提示（繁体）
		"標記 50528 +1；物品 40574 -1",
		"屬性 殺氣 -100；屬性 金錢 -10",
		"聲望 +5；歷練 +20",
		"门派 全真；师傅 王虎", // 故意混简体
		"測試",          // 纯繁体，应原样
	}
	for _, s := range cases {
		safe := SanitizeForBig5(s)
		if _, err := ToBig5(safe); err != nil {
			t.Fatalf("%q → %q 仍不可编码: %v", s, safe, err)
		}
		if safe != s {
			t.Logf("规范化: %q → %q", s, safe)
		}
	}
}

// 简体→繁体：常见的几个字必须换对
func TestToTraditional(t *testing.T) {
	pairs := [][2]string{
		{"金钱", "金錢"}, {"杀气", "殺氣"}, {"师傅", "師傅"}, {"标记", "標記"},
		{"武学", "武學"}, {"门派", "門派"}, {"历练", "歷練"}, {"声望", "聲望"},
	}
	for _, p := range pairs {
		if got := ToTraditional(p[0]); got != p[1] {
			t.Errorf("ToTraditional(%q) = %q，期望 %q", p[0], got, p[1])
		}
	}
}

// Big5 里真没有的字要换成 '?'，不能报错
func TestToTraditionalFallback(t *testing.T) {
	s := "测试🙂" // emoji 肯定不在 Big5
	safe := SanitizeForBig5(s)
	if _, err := ToBig5(safe); err != nil {
		t.Fatalf("应能编码，实际 %v", err)
	}
	t.Logf("%q → %q", s, safe)
}
