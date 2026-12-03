package main

// 升级阈值**实测覆盖表**（逆向分析 66）。
//
// 为什么要有这张表：官服的升级阈值不是文档 46 的立方公式，也不是「某条曲线 × 熟练度系数」。
// 3921 蒋家心法（系数 1）实测 need(3/4/5) = 35/64/107，三点二阶差分恒 14（二次曲线 7l²−20l+32）；
// 而 8006 基本內功（系数 5）实测 need(7) = 415 —— 若系数是乘数，need(7) 必然 > 5×107 = 535，
// 与 415 直接矛盾（文档 66 §4）。说明阈值至少分「武学 / 基本功」两支，或者压根是表。
//
// 所以这里不改公式，只把**实测到的点**钉死：命中 (武功, 等级) 就用实测值，
// 没测到的等级仍回落 skillNeedExp()。宁可出现等级间的跳变，也不要拿未验证的曲线改所有等级。
//
// 热重载：改 data/升级阈值.csv 存盘 <2 s 生效（照 spawn_store.go 的写法）。

import (
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const needCSVName = "升级阈值.csv"

// needKey 是覆盖表的查询键：某武功的某一级。
type needKey struct {
	skill uint32
	level int
}

// needRow 是表里的一行：该武功从 Level 升到 Level+1 需要 Need 点熟练度（官服实测）。
type needRow struct {
	Skill uint32
	Level int
	Need  int
	Src   string
}

var (
	needIdx  atomic.Value // map[needKey]int：生效中的覆盖表
	needRows atomic.Value // []needRow：启动摘要与测试用
	needOnce sync.Once
)

// currentNeedIdx 返回生效中的覆盖表（可能为 nil，表示没有任何实测点）。
func currentNeedIdx() map[needKey]int {
	if m, ok := needIdx.Load().(map[needKey]int); ok {
		return m
	}
	return nil
}

// needOverride 查实测阈值；未配置/未命中返回 ok=false。
func needOverride(skill uint32, level int) (int, bool) {
	m := currentNeedIdx()
	if len(m) == 0 {
		return 0, false
	}
	v, ok := m[needKey{skill: skill, level: level}]
	return v, ok
}

// setNeeds 原子替换覆盖表（nil = 清空，回落公式）。
func setNeeds(rows []needRow) {
	idx := make(map[needKey]int, len(rows))
	for _, r := range rows {
		idx[needKey{skill: r.Skill, level: r.Level}] = r.Need
	}
	needIdx.Store(idx)
	needRows.Store(rows)
}

// needRowCount 返回生效表里的实测点数量（启动摘要用）。
func needRowCount() int {
	if rows, ok := needRows.Load().([]needRow); ok {
		return len(rows)
	}
	return 0
}

// loadNeedTable 解析 data/升级阈值.csv。
//
//	// 注释行（含表头）一律跳过
//	武功ID,等级,熟练度,来源
//	3921,3,35,官服 2026-12-02 ...
//
// 文件不存在不算错误（关掉 need_table 或还没抓样本时就是这种情况）。
func loadNeedTable(path string) ([]needRow, error) {
	rows, err := readRows(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var out []needRow
	for _, row := range rows {
		first := strings.TrimSpace(cell(row, 0))
		if first == "" || strings.HasPrefix(first, "//") {
			continue
		}
		skill, err1 := strconv.ParseUint(first, 10, 32)
		if err1 != nil {
			continue // 表头之类
		}
		level, err2 := strconv.Atoi(cell(row, 1))
		need, err3 := strconv.Atoi(cell(row, 2))
		if err2 != nil || err3 != nil || level < 1 || need <= 0 {
			continue
		}
		out = append(out, needRow{Skill: uint32(skill), Level: level, Need: need, Src: cell(row, 3)})
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("升级阈值表没有有效行")
	}
	return out, nil
}

// startNeedWatcher 后台热重载 data/升级阈值.csv（整个进程只启动一次）。
func startNeedWatcher(dir string) {
	needOnce.Do(func() {
		path := filepath.Join(dir, needCSVName)
		go func() {
			var lastMod time.Time
			var lastSize int64
			if fi, err := os.Stat(path); err == nil {
				lastMod, lastSize = fi.ModTime(), fi.Size()
			}
			for {
				time.Sleep(2 * time.Second)
				fi, err := os.Stat(path)
				if err != nil {
					continue // 保存中的瞬间，保留现有表
				}
				if fi.ModTime().Equal(lastMod) && fi.Size() == lastSize {
					continue
				}
				lastMod, lastSize = fi.ModTime(), fi.Size()

				rows, err := loadNeedTable(path)
				if err != nil {
					log.Printf("[升级阈值] 重载失败，继续用旧表（%d 行）：%v", needRowCount(), err)
					continue
				}
				setNeeds(rows)
				log.Printf("[升级阈值] 已热重载：%d 个实测点（无需重启，立即生效）", len(rows))
			}
		}()
	})
}
