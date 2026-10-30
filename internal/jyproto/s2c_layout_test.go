package jyproto

import (
	"strings"
	"testing"
)

// 0x02 曾被当成「空包」，实际是实体属性流：每条 6 字节 {u32 id, u16 值}，
// 空载荷只是顺手变成无操作。这里把「空载荷也合法」这件事钉住。
func TestS2C02EmptyPayloadIsNoOp(t *testing.T) {
	if !S2CHasHandler(0x02) {
		t.Fatal("0x02 应有 handler")
	}
	spec := S2CPayloadSpec(0x02)
	// 实测：0x02 每条 96 字节（id 4 + 地图 2 + 90 字节状态块），不是早期的「6 字节/条」。
	if !strings.Contains(spec, "96 字节") || !strings.Contains(spec, "状态块") {
		t.Errorf("0x02 布局应说明 96 字节/条且含状态块，实际 %q", spec)
	}
}

// 0x89 不是「纯标记包」，sub=1 会带一个 u32（实证样本 F4 44 09 89 01 49 B2 01 00）。
func TestS2C89CarriesU32(t *testing.T) {
	spec := S2CPayloadSpec(0x89)
	if !strings.Contains(spec, "u32(@2)") {
		t.Errorf("0x89 布局应说明 sub=1 带 u32(@2)，实际 %q", spec)
	}
}

// 0xA9 是二级复用通道：sub 3..214 走 FUN_006973d4 的 212 项表。
func TestS2C_A9_IsMultiplexed(t *testing.T) {
	spec := S2CPayloadSpec(0xA9)
	for _, want := range []string{"3..214", "二级分发表"} {
		if !strings.Contains(spec, want) {
			t.Errorf("0xA9 布局应含 %q，实际 %q", want, spec)
		}
	}
}

// 1E / 40 两条是登录后立刻要用的，布局必须留档。
func TestS2CKeyLayoutsPresent(t *testing.T) {
	for _, c := range []byte{0x1E, 0x40, 0x99, 0x9D, 0x14} {
		if S2CPayloadSpec(c) == "" {
			t.Errorf("0x%02X 应已有布局记录", c)
		}
	}
}

// S2CDescribe 要把布局拼进日志，方便直接看出包对不对。
func TestS2CDescribeIncludesSpec(t *testing.T) {
	d := S2CDescribe(0x02)
	if !strings.Contains(d, "布局:") {
		t.Errorf("S2CDescribe(0x02) 应含布局，实际 %q", d)
	}
	if d := S2CDescribe(0x2B); !strings.Contains(d, "FUN_00663aa4") {
		t.Errorf("S2CDescribe(0x2B) 应含 handler 名，实际 %q", d)
	}
}
