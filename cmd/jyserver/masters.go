package main

import (
	"bufio"
	"fmt"
	"os"
	"strconv"
	"strings"
)

// 师傅表（`JYTech.dat`，来自外挂数据）。
//
// 原文件格式（文件自带说明）：
//
//	; 文件内容: 师傅和事件信息
//	; 格式：师傅姓名(主编号，次编号,地图编号,地图X,地图Y,事件编号,其他参数...);
//	; 主编号：1 消点NPC类   2 物品类   3 医疗   4 消杀气
//
// 例：
//
//	寂灭爪精要本(2,57501,2402,1081,3091,154,...);  //2402场景中的154事件
type master struct {
	Name    string
	Kind    int    // 主编号：1 消点NPC 2 物品 3 医疗 4 消杀气
	ItemID  uint32 // 次编号（精要本/秘笈的物品 id，可能为 0）
	Map     uint16
	X, Y    uint16
	EventID uint32 // 事件编号（对应 事件.csv 的「事件id」）
	Note    string
}

// loadMasters 读 masters_tech.tsv（name/kind/item_id/map/x/y/event_id/params/comment）。
func loadMasters(path string) ([]master, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	var out []master
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	first := true
	for sc.Scan() {
		s := strings.TrimRight(sc.Text(), "\r")
		if strings.TrimSpace(s) == "" {
			continue
		}
		if first { // 跳过表头
			first = false
			if strings.HasPrefix(s, "name\t") {
				continue
			}
		}
		cols := strings.Split(s, "\t")
		if len(cols) < 7 {
			continue
		}
		kind, e1 := strconv.Atoi(cols[1])
		item, e2 := strconv.ParseUint(cols[2], 10, 32)
		mp, e3 := strconv.ParseUint(cols[3], 10, 16)
		x, e4 := strconv.ParseUint(cols[4], 10, 16)
		y, e5 := strconv.ParseUint(cols[5], 10, 16)
		ev, e6 := strconv.ParseUint(cols[6], 10, 32)
		if e1 != nil || e2 != nil || e3 != nil || e4 != nil || e5 != nil || e6 != nil {
			continue
		}
		m := master{
			Name: cols[0], Kind: kind, ItemID: uint32(item),
			Map: uint16(mp), X: uint16(x), Y: uint16(y), EventID: uint32(ev),
		}
		if len(cols) >= 9 {
			m.Note = cols[8]
		}
		out = append(out, m)
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("师傅表为空")
	}
	return out, nil
}
