package main

import (
	"bytes"
	"encoding/binary"
	"testing"
	"time"

	"jyserver/internal/jyproto"
)

func TestGameTimeCounterAt(t *testing.T) {
	cases := []struct {
		name string
		now  time.Time
		want uint32
	}{
		{"锚点当天=模板基准", gameTimeEpoch, gameTimeBaseCounter},
		{"锚点前 1 小时不钳住基准", gameTimeEpoch.Add(-time.Hour), gameTimeBaseCounter - 48},
		{"过 74.999 秒不进位", gameTimeEpoch.Add(74999 * time.Millisecond), gameTimeBaseCounter},
		{"过 75 秒 +1 刻", gameTimeEpoch.Add(75 * time.Second), gameTimeBaseCounter + 1},
		{"过 150 秒 +2 刻", gameTimeEpoch.Add(150 * time.Second), gameTimeBaseCounter + 2},
		{"过 2 小时 +96 刻（1 游戏日）", gameTimeEpoch.Add(2 * time.Hour), gameTimeBaseCounter + 96},
		{"过 1 天 +1152 刻（12 游戏日）", gameTimeEpoch.Add(24 * time.Hour), gameTimeBaseCounter + 1152},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := gameTimeCounterAt(tc.now); got != tc.want {
				t.Fatalf("counter = %d，期望 %d", got, tc.want)
			}
		})
	}
}

// 登录 0x1E 必须带当前游戏时间初值（0x33 周期帧才推进，但初值也要对）。
func TestBuildCharPayloadGameTime(t *testing.T) {
	before := currentGameTimeCounter()
	payload, err := buildCharPayload([]byte{0xA2, 0xB3}, nil, 0, 0, 0, 100000)
	after := currentGameTimeCounter()
	if err != nil {
		t.Fatal(err)
	}
	got := binary.LittleEndian.Uint32(payload[jyproto.CharGameTimeOff:])
	if got < before || got > after {
		t.Fatalf("下发游戏时间 %d 不在调用前后 [before=%d, after=%d] 区间", got, before, after)
	}
}

// 0x33 载荷与官服 L1 真帧逐字节同构：<u32 LE counter><u32 LE 计时>。
// 真帧例（cap_20261207_221547.log / packets.jsonl）：
//
//	af120000906d1100 → counter=4783, aux=1142160
//	b01200009a6d1100 → counter=4784, aux=1142170
func TestBuildGameTimeFrameOfficialShape(t *testing.T) {
	// 用真帧 counter/aux 验算小端布局：counter 4783=0x12AF, aux 1142160=0x116D90。
	f := buildGameTimeFrame(4783)
	want := []byte{0xAF, 0x12, 0x00, 0x00, 0x90, 0x6D, 0x11, 0x00}
	if !bytes.Equal(f, want) {
		t.Fatalf("0x33 载荷 = %x，期望官服真帧 %x", f, want)
	}
	if len(f) != 8 {
		t.Fatalf("0x33 载荷应为 8 字节，实际 %d", len(f))
	}
	if got := binary.LittleEndian.Uint32(f[:4]); got != 4783 {
		t.Fatalf("counter 字段错位: %d", got)
	}
	if got := binary.LittleEndian.Uint32(f[4:]); got != 1142160 {
		t.Fatalf("aux 字段错位: %d", got)
	}
}

// 0x33 的 counter 随墙钟推进：间隔 75s 恰好 +1；aux 每刻 +10 且恒为正。
func TestGameTimeFrameAdvances(t *testing.T) {
	c0 := gameTimeCounterAt(gameTimeEpoch)
	c1 := gameTimeCounterAt(gameTimeEpoch.Add(75 * time.Second))
	c2 := gameTimeCounterAt(gameTimeEpoch.Add(150 * time.Second))
	if c1 != c0+1 || c2 != c0+2 {
		t.Fatalf("counter 未按 75s/刻 推进: %d %d %d", c0, c1, c2)
	}
	f0, f1 := buildGameTimeFrame(c0), buildGameTimeFrame(c1)
	if bytes.Equal(f0[:4], f1[:4]) {
		t.Fatal("相邻两帧 counter 应不同")
	}
	a0 := binary.LittleEndian.Uint32(f0[4:])
	a1 := binary.LittleEndian.Uint32(f1[4:])
	if a1 != a0+10 {
		t.Fatalf("aux 应每刻 +10: %d → %d", a0, a1)
	}
	// 锚点前的 counter 也不能让 aux 变负（s2c_bd 拿它和 0x4b0 比）。
	if aux := gameTimeAuxAt(0); aux != gameTimeAuxBase {
		t.Fatalf("counter 早于基准时 aux 应回落基准 %d，实际 %d", gameTimeAuxBase, aux)
	}
}
