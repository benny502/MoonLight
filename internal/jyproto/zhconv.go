package jyproto

import "strings"

// 客户端是 Big5（繁体），而我们的文本来源有两类「非 Big5」：
//   1. 数据表里的简体字（事件表/师傅表都是 GBK 简体，例如「金钱」「杀气」）
//   2. 我们自己写的中文提示（一不小心就写成简体，比如「师傅」）
// 两者都会让 ToBig5 直接报错、整条消息发不出去（实测客户端收不到任何提示）。
//
// 所以所有发往客户端的文本都过一遍：先做简→繁替换（完整表见 zhconv_table.go，
// 2612 条覆盖 CJK 基本区），再把 Big5 里仍没有的字换成 '?'。宁可显示一个 '?'，
// 也不能整条丢掉。

// big5Variant 是「异体字归一」表，在简→繁之后再过一道。
//
// 起因：zhconv 生成的 s2t 表对一批字选的是**异体**写法，而 Big5 只收录正体，
// 于是这些字在 ToBig5 里编不出来，最终被替换成 '?'。实测标记表 6124 条里
// 有 55 条（0.9%）卡在这里，全部来自下面这 9 个字：
//
//	峯→峰  啓→啟  爲→為  裏→裡  羣→群  衆→眾  僞→偽  嫺→嫻  煕→熙
//
// 左边都是 Big5 没有的异体，右边才是 Big5 正体。只做异体→正体，不改语义。
var big5Variant = map[rune]rune{
	'峯': '峰',
	'啓': '啟',
	'爲': '為',
	'裏': '裡',
	'羣': '群',
	'衆': '眾',
	'僞': '偽',
	'嫺': '嫻',
	'煕': '熙',
}

// ToTraditional 按 zhconv_table.go 的完整简繁表把简体字换成繁体，再按 big5Variant
// 把异体归一成 Big5 正体。完整表之前是 432 条手工表，导致标记名 25% 含 '?'
// （乐/顽/赢/兰/买 等常用字都缺）。
func ToTraditional(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if t, ok := s2t[r]; ok {
			r = t
		}
		if v, ok := big5Variant[r]; ok {
			r = v
		}
		b.WriteRune(r)
	}
	return b.String()
}

// SanitizeForBig5 先做简→繁，再把 Big5 表里没有的字换成 '?'。
// 返回值一定能被 ToBig5 编码。
func SanitizeForBig5(s string) string {
	s = ToTraditional(s)
	if _, err := ToBig5(s); err == nil {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		one := string(r)
		if r < 0x80 {
			b.WriteRune(r)
			continue
		}
		if _, err := ToBig5(one); err != nil {
			b.WriteByte('?')
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}
