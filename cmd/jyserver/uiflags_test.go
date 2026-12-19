package main

import (
	"bytes"
	"testing"
)

// 本服真帧 2026-12-19 11:21:41 / 11:22:52（jyserver.log）：
// 三次保存只有最后一对 0x12 在变，其余 12 对逐字节相同。
var (
	uiFlagsOff = []byte{
		0x07, 0x02, 0x06, 0x02, 0x03, 0x01, 0x04, 0x01, 0x08, 0x01, 0x0A, 0x01, 0x0B,
		0x01, 0x0C, 0x02, 0x11, 0x01, 0x0E, 0x02, 0x0F, 0x02, 0x10, 0x01, 0x12, 0x02,
	}
	uiFlagsOn = []byte{
		0x07, 0x02, 0x06, 0x02, 0x03, 0x01, 0x04, 0x01, 0x08, 0x01, 0x0A, 0x01, 0x0B,
		0x01, 0x0C, 0x02, 0x11, 0x01, 0x0E, 0x02, 0x0F, 0x02, 0x10, 0x01, 0x12, 0x01,
	}
)

// TestParseUIFlagsRealFrame 用真帧钉住 13 对解析，篡改最后一对后只有 0x12 变化。
func TestParseUIFlagsRealFrame(t *testing.T) {
	off, on := parseUIFlags(uiFlagsOff), parseUIFlags(uiFlagsOn)
	if len(off) != 13 || len(on) != 13 {
		t.Fatalf("应解析出 13 对，实际 %d/%d", len(off), len(on))
	}
	for i := range off {
		if off[i].slot != on[i].slot || off[i].value != on[i].value {
			if off[i].slot != uiSlotVipLight || i != 12 {
				t.Fatalf("第 %d 对不该变：%+v -> %+v", i, off[i], on[i])
			}
			if off[i].value != uiFlagOff || on[i].value != uiFlagOn {
				t.Fatalf("VIP 光影槽值错误：%+v -> %+v", off[i], on[i])
			}
		}
	}
	if got := parseUIFlags([]byte{0x05, 0x01}); got != nil {
		t.Fatalf("2 字节对话框包不该当设置表解析：%+v", got)
	}
}

// TestVIPLightToggleResendsLevelFrame 关闭不补帧；重新打开补一条 0xA9 等级帧。
func TestVIPLightToggleResendsLevelFrame(t *testing.T) {
	for _, tc := range []struct {
		name  string
		args  []byte
		wantA int
	}{
		{"关闭", uiFlagsOff, 0},
		{"打开", uiFlagsOn, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sock := &captureSock{}
			c := &Conn{
				log: &Logger{}, sock: sock, account: 123456,
				vipEnabled: true, vipLevel: 6,
			}
			handleUI24(c, tc.args)
			frames := framesByCmd(sock, 0xA9)
			if len(frames) != tc.wantA {
				t.Fatalf("0xA9 帧数 = %d，应为 %d", len(frames), tc.wantA)
			}
			if tc.wantA == 1 {
				want := []byte{0x97, 0x40, ' ', ' ', '1', '2', '3', '4', '5', '6', 0x06}
				if !bytes.Equal(frames[0], want) {
					t.Fatalf("补发的 0xA9 载荷 = % X，应为 % X", frames[0], want)
				}
			}
		})
	}
}

// TestVIPLightToggleNoVIP 普通玩家保存设置不该凭空收到等级帧。
func TestVIPLightToggleNoVIP(t *testing.T) {
	sock := &captureSock{}
	c := &Conn{log: &Logger{}, sock: sock, account: 123456}
	handleUI24(c, uiFlagsOn)
	if got := framesByCmd(sock, 0xA9); len(got) != 0 {
		t.Fatalf("未开 VIP 不应补发等级帧，实际 %d 条", len(got))
	}
}

// TestUI24DialogPathUnchanged 2 字节对话框包仍走原来的 0x82 回执，没被新分流吃掉。
func TestUI24DialogPathUnchanged(t *testing.T) {
	sock := &captureSock{}
	c := &Conn{log: &Logger{}, sock: sock, account: 123456}
	handleUI24(c, []byte{0x05, 0x01})
	got := framesByCmd(sock, cmdAck82)
	if len(got) != 1 {
		t.Fatalf("0x24 05 01 应回一条 0x82，实际 %d", len(got))
	}
	want := []byte{0x40, 0xE2, 0x01, 0x00, 0x00, 0x00}
	if !bytes.Equal(got[0], want) {
		t.Fatalf("0x82 载荷 = % X，应为 % X", got[0], want)
	}
	if got := framesByCmd(sock, 0xA9); len(got) != 0 {
		t.Fatalf("对话框包不应补发等级帧，实际 %d", len(got))
	}
}
