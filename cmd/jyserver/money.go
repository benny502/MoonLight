package main

import (
	"encoding/binary"
	"fmt"
	"strconv"
	"strings"
)

// 钱（身上财产）在 1413 字节 `0x1E` 布局里的位置**还没确定**。
//
// 已知：旧布局（1199）名字槽 0xAA、钱 0x12B，距离 129 字节；
// 新布局名字槽 0x1FA，若距离不变应落在 0x27B —— 实测那里是 0，
// 说明新布局在中间插入了字段，不能靠位移推。
//
// 办法：在**统计区**（名字/称号/坐标之后的数值段）按 4 字节步长写入
// 递增且互不相同的值，客户端「身上财产」显示哪个数，就说明钱在该偏移。

// probeEntry 是一次探测写入的记录。
type probeEntry struct {
	Offset int
	Value  uint32
}

// moneyProbeBase 探测值的基数；第 i 个写入 base + i*step。
const (
	moneyProbeBase = 900000
	moneyProbeStep = 1000
)

// applyMoneyProbe 在 payload 上按 start 起、count 个 4 字节槽写入递增探测值。
func applyMoneyProbe(payload []byte, start, count int) ([]probeEntry, error) {
	if count <= 0 {
		return nil, fmt.Errorf("count 必须为正")
	}
	if start < 0 || start+4*count > len(payload) {
		return nil, fmt.Errorf("范围越界：start=0x%X count=%d 载荷 %d 字节", start, count, len(payload))
	}
	out := make([]probeEntry, 0, count)
	for i := 0; i < count; i++ {
		off := start + 4*i
		v := uint32(moneyProbeBase + i*moneyProbeStep)
		binary.LittleEndian.PutUint32(payload[off:], v)
		out = append(out, probeEntry{Offset: off, Value: v})
	}
	return out, nil
}

// parseOffsetCount 解析 "0x228,70" 形式的范围参数。
func parseOffsetCount(s string) (int, int, error) {
	parts := strings.Split(s, ",")
	if len(parts) != 2 {
		return 0, 0, fmt.Errorf("格式应为 \"起始偏移,个数\"，例如 0x228,70")
	}
	start, err := strconv.ParseInt(strings.TrimSpace(parts[0]), 0, 32)
	if err != nil {
		return 0, 0, fmt.Errorf("起始偏移非法: %v", err)
	}
	count, err := strconv.Atoi(strings.TrimSpace(parts[1]))
	if err != nil {
		return 0, 0, fmt.Errorf("个数非法: %v", err)
	}
	return int(start), count, nil
}

// moneyFromProbeValue 把客户端显示的「身上财产」反推成偏移；识别不出返回 -1。
func moneyFromProbeValue(v uint32) int {
	if v < moneyProbeBase {
		return -1
	}
	idx := int(v-moneyProbeBase) / moneyProbeStep
	if v == uint32(moneyProbeBase+idx*moneyProbeStep) {
		return idx
	}
	return -1
}

// applyMoneyAt 把指定偏移处的 u32 写成一个固定值（探测定位之后用）。
//
//	-money-at "0x2B4:500000"   把 0x2B4 写成 500000
func applyMoneyAt(payload []byte, spec string) ([]byte, error) {
	parts := strings.SplitN(spec, ":", 2)
	if len(parts) != 2 {
		return payload, fmt.Errorf("-money-at 需要 偏移:数值，例如 0x2B4:500000")
	}
	off, err := strconv.ParseUint(strings.TrimSpace(parts[0]), 0, 32)
	if err != nil {
		return payload, fmt.Errorf("偏移解析失败: %w", err)
	}
	val, err := strconv.ParseUint(strings.TrimSpace(parts[1]), 0, 32)
	if err != nil {
		return payload, fmt.Errorf("数值解析失败: %w", err)
	}
	if int(off)+4 > len(payload) {
		return payload, fmt.Errorf("偏移 0x%X 超出包长 %d", off, len(payload))
	}
	binary.LittleEndian.PutUint32(payload[int(off):], uint32(val))
	return payload, nil
}
