package jyproto

// 文本类 S2C 包的构造与解析。
//
// 两条通道都来自实测样本（`official_snap1` 抓包）：
//
//	0x14 = [u8 子命令][裸 Big5 文本]        —— 系统讯息 / 公告（sub=03 进左中聊天栏）
//	       样本：03 '目前伺服器的時間為2026/10/25 0:01:20'
//	             03 '剩下點數:0點  可玩期限:永久免費'
//	             06 '襄陽之役開始'
//	             06 '任我行奪回教主之位'
//	             04 <16 字节二进制>（四个 u32，非文本）
//
//	0x1A = [u8 0x64][裸 Big5 文本]          —— 左上角滚动提示（滚动讯息）
//
//	0xA9 = [u8 子命令][裸 Big5 文本]        —— sub=2 是文本通道
//	       注意：抓包里 2263 个 0xA9 中 2258 个是 sub=0x97 的周期包，
//	             **没有** 触发过 sub=2，所以这条按 handler 反推的布局实现，
//	             标签里注明了「未在抓包中验证」。

import (
	"fmt"
	"strings"
	"sync"
)

// 0x14 的子命令（实测）。
const (
	DialogSubBinary = 0x04 // 4 个 u32，非文本
	DialogSubSystem = 0x03 // 系统讯息（含时间、点数等）
	DialogSubNotice = 0x06 // 公告 / 事件提示

	// 0x08 = 玩家「持有物」变更：金钱、标记都走这条通道。
	// 私服新号首次付费真帧（2026-12-05 14:21:32）：
	//   08 aa f7 bf fa a7 ef c5 dc a1 54           =「金錢改變﹗」
	//   08 b1 6f a8 ec bc d0 b0 4f a1 52 a6 e8 ... =「得到標記﹕西夏武館標記 」
	// 客户端收到「得到標記」后把标记写进本地状态，对话树翻转到已付费分支。
	DialogSubItemChange = 0x08
)

// 0xA9 的子命令（按 handler 布局；sub=2 未在抓包中出现）。
const (
	TextA9SubText = 0x02
)

// ToBig5 把 UTF-8 文本转成 Big5 字节。
//
// ASCII 原样透传；非 ASCII 走 big5_table.go 里那张由原版台词语料生成的表。
// 表外的字符返回错误（而不是静默变成 '?'），方便尽早发现缺字。
func ToBig5(s string) ([]byte, error) {
	out := make([]byte, 0, len(s)*2)
	for _, r := range s {
		if r < 0x80 {
			out = append(out, byte(r))
			continue
		}
		pair, ok := big5Runes[r]
		if !ok {
			return nil, fmt.Errorf("字符 %q (U+%04X) 不在 Big5 表里（共 %d 条）",
				r, r, big5RuneCount)
		}
		out = append(out, pair[0], pair[1])
	}
	return out, nil
}

// BuildDialog14 构造 cmd=0x14 的载荷：子命令 + Big5 文本。
//
// 非文本子命令（0x04）不接受这个函数，请直接拼字节。
func BuildDialog14(sub byte, text string) ([]byte, error) {
	if sub == DialogSubBinary {
		return nil, fmt.Errorf("子命令 0x%02X 是二进制（4×u32），不能当文本发", sub)
	}
	body, err := ToBig5(text)
	if err != nil {
		return nil, err
	}
	if len(body) == 0 {
		return nil, fmt.Errorf("文本为空")
	}
	out := make([]byte, 0, 1+len(body))
	out = append(out, sub)
	out = append(out, body...)
	return out, nil
}

// ParseDialog14 解析 cmd=0x14 的载荷，返回子命令与原始文本字节（Big5）。
func ParseDialog14(p []byte) (sub byte, text []byte, err error) {
	if len(p) < 1 {
		return 0, nil, fmt.Errorf("0x14 载荷至少 1 字节")
	}
	return p[0], p[1:], nil
}

// BuildTextA9 构造 cmd=0xA9 的文本载荷：子命令 2 + Big5 文本。
func BuildTextA9(text string) ([]byte, error) {
	body, err := ToBig5(text)
	if err != nil {
		return nil, err
	}
	if len(body) == 0 {
		return nil, fmt.Errorf("文本为空")
	}
	out := make([]byte, 0, 1+len(body))
	out = append(out, TextA9SubText)
	out = append(out, body...)
	return out, nil
}

// ParseTextA9 解析 cmd=0xA9 的载荷，返回子命令与文本字节。
func ParseTextA9(p []byte) (sub byte, text []byte, err error) {
	if len(p) < 1 {
		return 0, nil, fmt.Errorf("0xA9 载荷至少 1 字节")
	}
	return p[0], p[1:], nil
}

var (
	big5ReverseOnce sync.Once
	big5Reverse     map[[2]byte]rune
)

// FromBig5 把 Big5 字节解成 UTF-8 文本（ToBig5 的逆操作）。
//
// 无头客户端用它显示 S→C 0x14 / 0x1A / 0xA9 文本。ASCII 原样透传；
// 表外双字节按 '?' 输出，不 panic、不截断后续字节。
func FromBig5(b []byte) string {
	big5ReverseOnce.Do(func() {
		big5Reverse = make(map[[2]byte]rune, len(big5Runes))
		for r, pair := range big5Runes {
			big5Reverse[pair] = r
		}
	})
	var sb strings.Builder
	for i := 0; i < len(b); {
		c := b[i]
		if c < 0x80 {
			sb.WriteByte(c)
			i++
			continue
		}
		if i+1 >= len(b) {
			sb.WriteByte('?')
			break
		}
		pair := [2]byte{c, b[i+1]}
		if r, ok := big5Reverse[pair]; ok {
			sb.WriteRune(r)
		} else {
			sb.WriteByte('?')
		}
		i += 2
	}
	return sb.String()
}
