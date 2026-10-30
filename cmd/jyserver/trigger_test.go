package main

import "testing"

// 每连接只播一次：0x31 先到就播它，兜底定时器再触发必须被忽略（反之亦然）。
func TestMarkDramaPlayedOnce(t *testing.T) {
	c := &Conn{}
	if !c.markDramaPlayed() {
		t.Fatal("第一次应当允许播放")
	}
	if c.markDramaPlayed() {
		t.Fatal("第二次必须被拒绝（每连接只播一次）")
	}
	// 另一个连接独立计数
	c2 := &Conn{}
	if !c2.markDramaPlayed() {
		t.Fatal("新连接应当重新允许播放")
	}
}
