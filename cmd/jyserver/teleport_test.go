package main

import (
	"bytes"
	"encoding/hex"
	"testing"
	"time"
)

// 0x08 必须与官服实测字节一致：f1 0a 3e 12 22 06 01（地图 2801、x 4670、y 1570）
func TestBuildSetPos08MatchesOfficial(t *testing.T) {
	got := buildSetPos08(2801, 4670, 1570, 0x01)
	want, _ := hex.DecodeString("f10a3e12220601")
	if !bytes.Equal(got, want) {
		t.Fatalf("得到 %x，期望 %x", got, want)
	}
}

// 0x5D 的解析：官服样本 5D f1 0a 3e 12 22 06 ... → 地图 2801 (4670,1570)
func TestParseTeleport5DPayload(t *testing.T) {
	raw, _ := hex.DecodeString("f10a3e1222060200000073")
	mapID := uint16(raw[0]) | uint16(raw[1])<<8
	x := uint16(raw[2]) | uint16(raw[3])<<8
	y := uint16(raw[4]) | uint16(raw[5])<<8
	if mapID != 2801 || x != 0x123e || y != 0x0622 {
		t.Fatalf("解析错: map=%d x=%d y=%d", mapID, x, y)
	}
}

// 2026-12-11 实机：点传送点(0x07)后紧接着的 0x5D 曾被「菜单 2 秒内」兜底误拦，
// 客户端卡 20 秒靠自己重发才进去。换图请求不该因为刚发过 0x7D 就被丢掉。
func TestTeleport5DNotBlockedAfterMenu(t *testing.T) {
	sock := &captureSock{}
	c := &Conn{id: 1, log: &Logger{}, sock: sock, account: 1}
	c.evState = nil
	c.lastSceneAt = time.Time{} // 绕开防振荡，专测菜单兜底

	// 真实样本：15114 (450,690) flag=07
	args, _ := hex.DecodeString("0a3bc201b20207920100000a")
	handleTeleport5D(c, args)

	if frames := framesByCmd(sock, cmdSetPos08); len(frames) != 1 {
		t.Fatalf("菜单后紧跟的 0x5D 应正常下发 0x08 落地帧，得到 %d 帧", len(frames))
	}
	if c.lastMap != 15114 || c.lastX != 450 || c.lastY != 690 {
		t.Fatalf("应落地 15114 (450,690)，实际 %d (%d,%d)", c.lastMap, c.lastX, c.lastY)
	}
}
