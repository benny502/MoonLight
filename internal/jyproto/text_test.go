package jyproto

import (
	"bytes"
	"encoding/hex"
	"testing"
)

// 0x14 的真实样本（来自 official_snap1）必须能原样构造出来。
func TestBuildDialog14RealSamples(t *testing.T) {
	cases := []struct {
		sub  byte
		text string
		hex  string
	}{
		// 03 '目前伺服器的時間為2026/10/25 0:01:20'
		{DialogSubSystem, "目前伺服器的時間為2026/10/25 0:01:20",
			"03a5d8ab65a6f8aa41beb9aabaaec9b6a1acb0323032362f31302f323520303a30313a3230"},
		// 03 '剩下點數:0點  可玩期限:永久免費'
		{DialogSubSystem, "剩下點數:0點  可玩期限:永久免費",
			"03b3d1a455c249bcc63a30c2492020a569aab1b4c1adad3aa5c3a45ba74bb64f"},
		// 06 '襄陽之役開始'
		{DialogSubNotice, "襄陽之役開始", "06c1b8b6a7a4a7a7d0b67da96c"},
		// 06 '任我行奪回教主之位'
		{DialogSubNotice, "任我行奪回教主之位", "06a5f4a7daa6e6b9dca65eb1d0a544a4a7a6ec"},
	}
	for i, c := range cases {
		want, err := hex.DecodeString(c.hex)
		if err != nil {
			t.Fatalf("#%d 样本 hex 非法: %v", i, err)
		}
		got, err := BuildDialog14(c.sub, c.text)
		if err != nil {
			t.Fatalf("#%d 构造失败: %v", i, err)
		}
		if !bytes.Equal(got, want) {
			t.Errorf("#%d 与真实样本不一致\n得到 %x\n期望 %x", i, got, want)
		}
		// 反过来解析
		sub, body, err := ParseDialog14(got)
		if err != nil || sub != c.sub || string(body) != string(want[1:]) {
			t.Errorf("#%d 解析回来不对: sub=%02X body=%x err=%v", i, sub, body, err)
		}
	}
}

// sub=4 是 4×u32 的二进制，不能当文本发。
func TestBuildDialog14RejectsBinarySub(t *testing.T) {
	if _, err := BuildDialog14(DialogSubBinary, "x"); err == nil {
		t.Fatal("sub=0x04 应当被拒绝")
	}
}

// 缺字必须报错，而不是变成 '?'。
func TestToBig5RejectsUnknownRune(t *testing.T) {
	if _, err := ToBig5("\u2603"); err == nil { // ☃ 不在表里
		t.Fatal("表外字符应当报错")
	}
	// ASCII 透传
	b, err := ToBig5("AB1")
	if err != nil || string(b) != "AB1" {
		t.Fatalf("ASCII 应原样透传，得到 %x err=%v", b, err)
	}
}

// 0xA9 文本通道：[0x02] + Big5。
func TestBuildTextA9(t *testing.T) {
	p, err := BuildTextA9("襄陽之役開始")
	if err != nil {
		t.Fatalf("构造失败: %v", err)
	}
	if p[0] != TextA9SubText {
		t.Errorf("首字节应为 0x02，实际 0x%02X", p[0])
	}
	want, _ := hex.DecodeString("c1b8b6a7a4a7a7d0b67da96c")
	if !bytes.Equal(p[1:], want) {
		t.Errorf("文本字节不对: %x", p[1:])
	}
	sub, body, err := ParseTextA9(p)
	if err != nil || sub != TextA9SubText || !bytes.Equal(body, want) {
		t.Errorf("解析回来不对: sub=%02X body=%x err=%v", sub, body, err)
	}
}

func TestBuildDialog14RejectsEmpty(t *testing.T) {
	if _, err := BuildDialog14(DialogSubSystem, ""); err == nil {
		t.Fatal("空文本应当报错")
	}
	if _, _, err := ParseDialog14(nil); err == nil {
		t.Fatal("空载荷解析应当报错")
	}
}

// 语料里的每一句都要能转成 Big5（表是从这份语料生成的，不该有缺字）。
func TestBig5TableCoversDramaCorpus(t *testing.T) {
	lines := []string{
		"牛家村...",
		"果然下雪了,嗯,看來今晚只好在牛家村住上一宿",
		"陳總舵主，地上的字跡是什麼？",
		"你怎麼如此糊塗，竟會去相信皇帝？",
		"喀絲麗，你在天上等著我。我答允你皈依伊斯蘭教，決不讓你等一場空。",
		"書劍江山∼香消玉殞∼",
	}
	for _, s := range lines {
		if _, err := ToBig5(s); err != nil {
			t.Errorf("语料句子转换失败 %q: %v", s, err)
		}
	}
}
