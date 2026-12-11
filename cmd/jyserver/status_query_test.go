package main

// C→S 0x82 状态查询应答回归（官服 2026-12-11 抓包定案）。

import (
	"bytes"
	"encoding/binary"
	"testing"
)

func TestStatusQuery82RepliesA1A2(t *testing.T) {
	c, sock := farmTestEnv(t)
	c.account = 0x12345678

	handleStatusQuery82(c, []byte{0x12, 0x00})

	a1 := farmLastPayload(sock, cmdStatusAckA1)
	want1 := []byte{0x12, 0x00, 0x01, 0x78, 0x56, 0x34, 0x12}
	if !bytes.Equal(a1, want1) {
		t.Fatalf("0xA1 载荷 = % X，期望 % X", a1, want1)
	}
	if got := binary.LittleEndian.Uint32(a1[3:7]); got != c.account {
		t.Fatalf("0xA1 账号 = %d，期望 %d", got, c.account)
	}

	a2 := farmLastPayload(sock, cmdStatusAckA2)
	want2 := []byte{0x12, 0x00}
	if !bytes.Equal(a2, want2) {
		t.Fatalf("0xA2 载荷 = % X，期望 % X", a2, want2)
	}
}

func TestStatusQuery82EchoesAnyCode(t *testing.T) {
	c, sock := farmTestEnv(t)
	c.account = 7

	handleStatusQuery82(c, []byte{0xAB, 0xCD})

	a1 := farmLastPayload(sock, cmdStatusAckA1)
	if got := binary.LittleEndian.Uint16(a1[0:2]); got != 0xCDAB {
		t.Fatalf("0xA1 状态号 = %04X，期望 CDAB", got)
	}
	if a1[2] != statusQueryStateReply {
		t.Fatalf("0xA1 状态 = %02X，期望 %02X", a1[2], statusQueryStateReply)
	}
	a2 := farmLastPayload(sock, cmdStatusAckA2)
	if got := binary.LittleEndian.Uint16(a2[0:2]); got != 0xCDAB {
		t.Fatalf("0xA2 状态号 = %04X，期望 CDAB", got)
	}
}

func TestStatusQuery82IgnoresShortPacket(t *testing.T) {
	c, sock := farmTestEnv(t)

	handleStatusQuery82(c, []byte{0x12})

	if n := farmFramesOf(sock, cmdStatusAckA1); n != 0 {
		t.Fatalf("短包不应回 0xA1，得到 %d 帧", n)
	}
	if n := farmFramesOf(sock, cmdStatusAckA2); n != 0 {
		t.Fatalf("短包不应回 0xA2，得到 %d 帧", n)
	}
}

func TestStatusEnd83RepliesA1Only(t *testing.T) {
	c, sock := farmTestEnv(t)
	c.account = 0x12345678

	handleStatusEnd83(c, []byte{0x12, 0x00})

	a1 := farmLastPayload(sock, cmdStatusAckA1)
	want := []byte{0x12, 0x00, 0x03, 0x00, 0x00, 0x00, 0x00}
	if !bytes.Equal(a1, want) {
		t.Fatalf("0x83 应答 0xA1 = % X，期望 % X", a1, want)
	}
	if n := farmFramesOf(sock, cmdStatusAckA2); n != 0 {
		t.Fatalf("0x83 不应回 0xA2，得到 %d 帧", n)
	}
}

func TestStatusEnd83IgnoresShortPacket(t *testing.T) {
	c, sock := farmTestEnv(t)

	handleStatusEnd83(c, []byte{0x12})

	if n := farmFramesOf(sock, cmdStatusAckA1); n != 0 {
		t.Fatalf("短包不应回 0xA1，得到 %d 帧", n)
	}
}
