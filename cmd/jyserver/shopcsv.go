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
// 格式（`JY 服务端/data/商人.csv`，75 个商人）：
//
//	ID,人物,出售物品
//	53,京城药店,28026:1000;28005:1000;28008:1000
//	48,京城武器店,12003:1000;11007:5000
//
// 「出售物品」是 `物品id:数值` 用分号分隔；实测那个数值与抓包里的售价不成比例，
// 可能是库存/声望需求/单次上限，这里**原样保留**，只把物品 id 拿去下发给客户端。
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
