package main

import (
	"bufio"
	"fmt"
	"math"
	"os"
	"strconv"
	"strings"
)

// 板块移动表（`MyDat/xymap.dat`，来自外挂的数据文件）。
//
// 每行格式：
//
//	<源地图>-<目标地图>:<落点x>,<落点y>(<触发区x>|<触发区y>);<目标地图名>
//
// 例：
//
//	2801-2802:4729,3697(110|370);布告栏
//	2801-2803:4779,1503(110|390);药店场景
//
// 关键实测：**客户端在 C→S 0x5D 里发的是「触发区坐标」，不是落点**。
// 例：从京城大街走向布告栏，客户端发 `地图 2802 坐标 (110,370)`，
// 而这张表说该走 (4729,3697) —— 所以服务端必须把触发点翻译成落点，
// 否则玩家会落在目标地图的错误位置。
type mapLink struct {
	From, To     uint16
	LandX, LandY uint16
	TrigX, TrigY uint16
	HasTrigger   bool
	Name         string
}

// loadXYMap 读 xymap TSV（from/to/landX/landY/trigX/trigY/name）。
func loadXYMap(path string) (map[[2]uint16][]mapLink, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	// 同一对（源,目标）可能有多个入口（触发点不同、落点也可能不同），
	// 所以按 key 存一个列表，解析时选「离触发点最近」的那条。
	out := make(map[[2]uint16][]mapLink)
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	line := 0
	for sc.Scan() {
		line++
		s := strings.TrimSpace(sc.Text())
		if s == "" || strings.HasPrefix(s, "from\t") {
			continue
		}
		cols := strings.Split(s, "\t")
		if len(cols) < 4 {
			continue
		}
		from, e1 := strconv.ParseUint(cols[0], 10, 16)
		to, e2 := strconv.ParseUint(cols[1], 10, 16)
		lx, e3 := strconv.ParseUint(cols[2], 10, 16)
		ly, e4 := strconv.ParseUint(cols[3], 10, 16)
		if e1 != nil || e2 != nil || e3 != nil || e4 != nil {
			continue
		}
		ml := mapLink{From: uint16(from), To: uint16(to), LandX: uint16(lx), LandY: uint16(ly)}
		if len(cols) >= 6 && cols[4] != "" && cols[5] != "" {
			tx, e5 := strconv.ParseInt(cols[4], 10, 32)
			ty, e6 := strconv.ParseInt(cols[5], 10, 32)
			if e5 == nil && e6 == nil {
				ml.HasTrigger = true
				ml.TrigX, ml.TrigY = uint16(tx), uint16(ty)
			}
		}
		if len(cols) >= 7 {
			ml.Name = cols[6]
		}
		k := [2]uint16{ml.From, ml.To}
		out[k] = append(out[k], ml)
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("板块移动表为空")
	}
	return out, nil
}

// avoidBounce 防止「落点正好压在反向传送门上」导致来回弹。
//
// ⚠️ 先纠正 TSV 的列语义（表头写反了，用实测反推）：
//
//	列: from │ to │ c2,c3 │ c4,c5 │ name
//	实测: 客户端 0x5D 发的坐标 == c4,c5，而且它落在**目标地图**上。
//	      例 2801→2802 布告栏：客户端发 (110,370) 进小房间 → c4,c5 在目标图
//	      例 2824→2801 出武官：客户端发 (1350,2690) 回大街 → c4,c5 在目标图
//	⇒ **c4,c5 = 目标图落点**（mapLink.TrigX/TrigY 这个名字是错的）
//	   **c2,c3 = 源图触发门**（mapLink.LandX/LandY 这个名字也是错的）
//
// 所以「目标地图 T 上、会把玩家送回 from 的那道门」= 反向行 (T→from) 的 c2,c3
// = 反向行的 mapLink.LandX/LandY。
//
// 实测距离：2824 落点 (670,470) 离反向门 (702,502) 只有 64px；
// 2801 落点 (1350,2690) 离反向门 (1312,2652) 只有 76px。
// 客户端精确落到门上后下一帧又检测到出口，立刻发反向 0x5D（实测 20ms），
// 形成无限振荡 —— 表现就是「点任何 NPC 都被弹出地图」。
func avoidBounce(from, to, lx, ly uint16) (uint16, uint16, bool) {
	if setup.xymap == nil || from == 0 || from == to {
		return lx, ly, false
	}
	back := setup.xymap[[2]uint16{to, from}]
	if len(back) == 0 {
		return lx, ly, false
	}
	const safeDist = 170
	bestD := 1 << 30
	tx, ty := 0, 0
	found := false
	for _, ml := range back {
		// c2,c3（命名上的 LandX/LandY）才是「源侧门」，也就是目标图上的反向门
		gx, gy := int(ml.LandX), int(ml.LandY)
		d := absDiff(int(lx), gx) + absDiff(int(ly), gy)
		if d < bestD {
			bestD, tx, ty, found = d, gx, gy, true
		}
	}
	if !found || bestD >= safeDist {
		return lx, ly, false
	}
	dx, dy := int(lx)-tx, int(ly)-ty
	if dx == 0 && dy == 0 {
		dx, dy = -1, -1 // 完全重合时随便挑一个方向
	}
	dist := math.Sqrt(float64(dx*dx + dy*dy))
	nx := tx + int(float64(dx)/dist*safeDist)
	ny := ty + int(float64(dy)/dist*safeDist)
	if nx < 1 {
		nx = 1
	}
	if ny < 1 {
		ny = 1
	}
	if nx > 65535 {
		nx = 65535
	}
	if ny > 65535 {
		ny = 65535
	}
	return uint16(nx), uint16(ny), true
}

func absDiff(a, b int) int {
	if a > b {
		return a - b
	}
	return b - a
}

// resolveLanding 把客户端的 0x5D 请求翻译成真正的落点。
//
// 判定：优先按 (当前地图, 目标地图) 查表；若客户端给的坐标
// 正好等于该条记录的触发点（或差在 ±24 内），就用落点。
// 查不到 / 不匹配就原样返回，保持旧行为。
func resolveLanding(from, to, x, y uint16) (uint16, uint16, *mapLink) {
	if setup.xymap == nil || from == to {
		return x, y, nil
	}
	cands := setup.xymap[[2]uint16{from, to}]
	if len(cands) == 0 {
		return x, y, nil
	}
	best := -1
	bestD := 1 << 30
	for i := range cands {
		if !cands[i].HasTrigger {
			continue
		}
		dx := int(x) - int(cands[i].TrigX)
		dy := int(y) - int(cands[i].TrigY)
		if dx < 0 {
			dx = -dx
		}
		if dy < 0 {
			dy = -dy
		}
		if dx <= 24 && dy <= 24 && dx+dy < bestD {
			bestD = dx + dy
			best = i
		}
	}
	if best >= 0 {
		ml := cands[best]
		return ml.LandX, ml.LandY, &ml
	}
	return x, y, nil
}
