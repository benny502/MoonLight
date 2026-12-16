package main

import (
	"encoding/csv"
	"fmt"
	"os"
	"strconv"
	"strings"
)

// loadShopCSV 读「商人.csv」。
//
// 格式（2026-12-16 全量同步后，95 个 NPC 编号）：
//
//	ID,人物,出售物品
//	53,京城药店,29003:25;28005:250;28008:150
//	48,京城武器店,11001:95;11003:274;11002:221
//
// 「出售物品」是 `物品id:价格` 用分号分隔。ID 与价格会一起通过 S→C 0x09 下发给客户端，
// 客户端购买时再把价格原样回传，服务端按本表重定单价。
//
// 2026-12-16 之前这份表只有 75 行、价格是私服遗留的 round number（100/500/1000/5000），
// 与真实售价无关，且缺少至尊服/旧表没有的武器店、装备店、集市、农田等 NPC。
// 现在按仿真服采集数据 `jy-sw03-collect/data/merchant_goods.csv` 全量同步商品与价格，
// 既修正定价，也补齐缺失商人；本服独有的几行（卖花女、宝物商人等）保留原样。
func loadShopCSV(path string) (map[uint16][]shopItem, map[uint16]string, error) {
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
	items := map[uint16][]shopItem{}
	names := map[uint16]string{}
	for ln, row := range rows {
		if len(row) < 3 {
			continue
		}
		idStr := strings.TrimSpace(row[0])
		if idStr == "ID" || idStr == "" {
			continue
		}
		id, e := strconv.ParseUint(idStr, 10, 16)
		if e != nil {
			continue
		}
		names[uint16(id)] = strings.TrimSpace(row[1])
		var list []shopItem
		for _, piece := range strings.Split(row[2], ";") {
			piece = strings.TrimSpace(piece)
			if piece == "" {
				continue
			}
			parts := strings.Split(piece, ":")
			if len(parts) < 1 {
				continue
			}
			itemID, e1 := strconv.ParseUint(strings.TrimSpace(parts[0]), 10, 32)
			if e1 != nil {
				continue
			}
			var val uint32
			if len(parts) > 1 {
				if v, e2 := strconv.ParseUint(strings.TrimSpace(parts[1]), 10, 32); e2 == nil {
					val = uint32(v)
				}
			}
			list = append(list, shopItem{ID: uint32(itemID), Price: val})
		}
		if len(list) > 0 {
			items[uint16(id)] = list
		}
		_ = ln
	}
	if len(items) == 0 {
		return nil, nil, fmt.Errorf("商人表里没解析出任何商品")
	}
	return items, names, nil
}

// shopFor 按商店 id 取商品表；没配到就退回默认目录（保证客户端总能拿到东西）。
func shopFor(shopID uint16) ([]shopItem, string) {
	if list, ok := setup.shops[shopID]; ok && len(list) > 0 {
		return list, setup.shopNames[shopID]
	}
	return shopCatalog, ""
}
