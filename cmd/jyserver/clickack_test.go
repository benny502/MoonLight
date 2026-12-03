package main

import (
	"bytes"
	"testing"
)

func TestBuildClickAckMaster(t *testing.T) {
	// 师傅：@6=1，@21=1，@23=1 → 01 00 01 00 01 00
	args := []byte{0, 0, 0, 0, 0x08, 0x0B, 0x01, 0x00, 0x05, 0, 0, 0,
		0, 0, 0, 0, 0, 0, 0, 0, 0,
		0x01, 0x00, 0x01, 0x00, 0x00, 0x00}
	got := buildClickAck(args, true, 12)
	want := []byte{0x01, 0x00, 0x01, 0x00, 0x01, 0x00}
	if !bytes.Equal(got, want) {
		t.Fatalf("master ack=% X want % X", got, want)
	}
}

func TestBuildClickAckTeleporter(t *testing.T) {
	// 传送员：@6=0x7B(123)，@21=0xA2(162)，@23=0 → 7B 00 A2 00
	args := []byte{0, 0, 0, 0, 0xF2, 0x0A, 0x7B, 0x00, 0x0F, 0, 0, 0,
		0, 0, 0, 0, 0, 0, 0, 0, 0,
		0xA2, 0x00, 0x00, 0x00, 0x00, 0x00}
	got := buildClickAck(args, true, 12)
	want := []byte{0x7B, 0x00, 0xA2, 0x00}
	if !bytes.Equal(got, want) {
		t.Fatalf("teleporter ack=% X want % X", got, want)
	}
}

func TestBuildClickAckPoor(t *testing.T) {
	// 金钱不足：固定不满足页 [12][19][0]
	args := make([]byte, 27)
	got := buildClickAck(args, false, 12)
	want := []byte{0x0C, 0x00, 0x13, 0x00, 0x00, 0x00}
	if !bytes.Equal(got, want) {
		t.Fatalf("poor ack=% X want % X", got, want)
	}
}
