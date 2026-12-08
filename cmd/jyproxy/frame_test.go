package main

// jyproxy 帧解析单测：抓包日志能不能用，全靠 tryFrame 认帧。
//
// 回归两件事：
//  1. 短帧 F4 44 <len:u8> <cmd> 必须认得（旧版只认长帧，实测流量全是短帧，
//     结果整份日志变成「未识别」）；
//  2. 密钥不能写死 0x9F/0x91 —— 客户端中途会换键，官服开局也可能是别的值。

import (
	"io"
	"log"
	"strings"
	"testing"
)

// frame 按密钥 k 组一帧：<m0><m1>... payload 已含包头前的长度与命令字。
func frame(k byte, plain []byte) []byte {
	out := make([]byte, len(plain))
	for i, c := range plain {
		out[i] = c ^ k
	}
	return out
}

// TestTryFrameShort 短帧：F4 44 09 0D + 9 字节载荷。
func TestTryFrameShort(t *testing.T) {
	// 16:56:00.753 的真上行帧
	// 短帧第 3 字节是**整帧总长** = 4 + 9 = 13 = 0x0D，第 4 字节才是命令字。
	// 这一帧恰好总长与命令字都是 0x0D，别把两个 0x0D 搞混。
	plain := []byte{0xF4, 0x44, 0x0D, 0x0D, 0xA9, 0xAC, 0x00, 0x00, 0xC8, 0x92, 0x22, 0xFD, 0x0B}
	for _, k := range []byte{0x00, 0x9F, 0x94, 0x5A} {
		b := frame(k, plain)
		key, ln, cmd, hdr, ok := tryFrame(b)
		if !ok {
			t.Fatalf("key=0x%02X 短帧没认出来", k)
		}
		if key != k || ln != 13 || cmd != 0x0D || hdr != 4 {
			t.Fatalf("key=0x%02X 解析错：key=0x%02X ln=%d cmd=0x%02X hdr=%d", k, key, ln, cmd, hdr)
		}
	}
}

// TestTryFrameLong 长帧：F5 B3 <u16le 总长> <cmd>。
func TestTryFrameLong(t *testing.T) {
	plain := []byte{0xF5, 0xB3, 0x08, 0x00, 0x1E, 0x01, 0x02, 0x03}
	key, ln, cmd, hdr, ok := tryFrame(frame(0x9F, plain))
	if !ok {
		t.Fatal("长帧没认出来")
	}
	if key != 0x9F || ln != 8 || cmd != 0x1E || hdr != 5 {
		t.Fatalf("长帧解析错：key=0x%02X ln=%d cmd=0x%02X hdr=%d", key, ln, cmd, hdr)
	}
}

// TestDrainShortThenLong 连续两帧（一短一长）都要切出来，且载荷起点正确。
func TestDrainShortThenLong(t *testing.T) {
	short := []byte{0xF4, 0x44, 0x0D, 0x0D, 0xA9, 0xAC, 0x00, 0x00, 0xC8, 0x92, 0x22, 0xFD, 0x0B}
	long := []byte{0xF5, 0xB3, 0x08, 0x00, 0x1E, 0x11, 0x22, 0x33}
	buf := append(frame(0x9F, short), frame(0x9F, long)...)

	var sb strings.Builder
	lg := log.New(&sb, "", 0)
	rest := drain(1, "C→S", buf, lg)
	if len(rest) != 0 {
		t.Fatalf("两帧都应切完，剩 %d 字节", len(rest))
	}
	out := sb.String()
	if !strings.Contains(out, "cmd=0x0D") || !strings.Contains(out, "len=13") {
		t.Fatalf("短帧没打对：%s", out)
	}
	if !strings.Contains(out, "cmd=0x1E") || !strings.Contains(out, "len=8") {
		t.Fatalf("长帧没打对：%s", out)
	}
	// 短帧载荷必须是 9 字节（13 - 4），不能按长帧的 5 字节包头算成 8
	if !strings.Contains(out, "payload(9)=a9ac0000c89222fd0b") {
		t.Fatalf("短帧载荷切错：%s", out)
	}
	if !strings.Contains(out, "payload(3)=112233") {
		t.Fatalf("长帧载荷切错：%s", out)
	}
}

// TestDrainHalfFrame 半帧要留在缓冲里等后续数据，不能当垃圾丢掉。
func TestDrainHalfFrame(t *testing.T) {
	short := []byte{0xF4, 0x44, 0x0D, 0x0D, 0xA9, 0xAC}
	lg := log.New(io.Discard, "", 0)
	rest := drain(1, "C→S", frame(0x9F, short), lg)
	if len(rest) != len(short) {
		t.Fatalf("半帧应原样留在缓冲里，剩 %d", len(rest))
	}
}
