package main

import (
	"encoding/csv"
	"os"
	"strconv"
	"strings"
)

// 师傅教什么（来自私服 `data/师傅.csv`）。
//
// 格式（525 行 / 147 位师傅 / 84 张地图）：
//
//	ID,人物,武功顺序,武功代码,名称,级数,门派,类别,地图
//	39023,蒋从良,1,3921,蒋家心法,150,0,0,2824
//
// 注意：这张表里**没有坐标**。坐标在 `masters_tech`（外挂那份）里：
//
//	王虎  地图2824 (566,484)  事件5  物品=39023   ← 物品 39023 就是师傅 ID
//
// 所以两边靠「师傅 ID」串起来：masters_tech 定位，师傅.csv 给武功清单。
type masterSkill struct {
	MasterID   uint32
	MasterName string
	Seq        int
	SkillCode  uint32
	SkillName  string
	Level      int
	School     int
	Kind       int
	Map        uint16
}

// loadMasterSkills 读 师傅.csv，返回 师傅ID → 技能列表。
func loadMasterSkills(path string) (map[uint32][]masterSkill, map[uint16][]uint32, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, nil, err
	}
	defer f.Close()

	r := csv.NewReader(f)
	r.FieldsPerRecord = -1
	rows, err := r.ReadAll()
	if err != nil {
		return nil, nil, err
	}
	byMaster := map[uint32][]masterSkill{}
	byMap := map[uint16][]uint32{}
	seenMap := map[uint16]map[uint32]bool{}
	for i, row := range rows {
		if i == 0 || len(row) < 9 {
			continue
		}
		id, e1 := strconv.ParseUint(strings.TrimSpace(row[0]), 10, 32)
		if e1 != nil {
			continue
		}
		seq, _ := strconv.Atoi(strings.TrimSpace(row[2]))
		code, e2 := strconv.ParseUint(strings.TrimSpace(row[3]), 10, 32)
		if e2 != nil {
			continue
		}
		lvl, _ := strconv.Atoi(strings.TrimSpace(row[5]))
		school, _ := strconv.Atoi(strings.TrimSpace(row[6]))
		kind, _ := strconv.Atoi(strings.TrimSpace(row[7]))
		mp, e3 := strconv.ParseUint(strings.TrimSpace(row[8]), 10, 16)
		if e3 != nil {
			continue
		}
		s := masterSkill{
			MasterID: uint32(id), MasterName: strings.TrimSpace(row[1]),
			Seq: seq, SkillCode: uint32(code), SkillName: strings.TrimSpace(row[4]),
			Level: lvl, School: school, Kind: kind, Map: uint16(mp),
		}
		byMaster[s.MasterID] = append(byMaster[s.MasterID], s)
		if seenMap[s.Map] == nil {
			seenMap[s.Map] = map[uint32]bool{}
		}
		if !seenMap[s.Map][s.MasterID] {
			seenMap[s.Map][s.MasterID] = true
			byMap[s.Map] = append(byMap[s.Map], s.MasterID)
		}
	}
	return byMaster, byMap, nil
}
