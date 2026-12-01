package main

// 刷怪表热重载：改 data/刷怪表.csv 一保存就生效，不用重启服务端。
//
// 要点：
//   - 生效中的表放 atomic.Value，选怪路径只读它，不加锁、不影响并发；
//   - 后台每 2 秒比对文件的 mtime+size，变了才重新解析（改完存盘到生效 < 2s）；
//   - 解析失败（比如整表被注释掉、列数写错）就保留旧表并打日志，改错了不会把服打崩。

import (
	"log"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"jyserver/internal/jydata"
)

var (
	spawnLive atomic.Value // []*jydata.SpawnEntry：当前生效的刷怪表
	spawnOnce sync.Once
)

// currentSpawns 返回当前生效的刷怪表。
// 优先用热重载槽；为空则回落到 setup.tables（单测就是靠这个注入的）。
func currentSpawns() []*jydata.SpawnEntry {
	if v, ok := spawnLive.Load().([]*jydata.SpawnEntry); ok && len(v) > 0 {
		return v
	}
	if setup.tables != nil {
		return setup.tables.Spawns
	}
	return nil
}

// setSpawns 原子替换当前生效的表。
func setSpawns(s []*jydata.SpawnEntry) {
	if s == nil {
		s = []*jydata.SpawnEntry{}
	}
	spawnLive.Store(s)
}

// startSpawnWatcher 启动后台热重载（整个进程只启动一次）。
func startSpawnWatcher(dir string) {
	spawnOnce.Do(func() {
		path := filepath.Join(dir, spawnCSVName)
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
					continue // 文件暂时没了（保存中的瞬间），保留现有表
				}
				if fi.ModTime().Equal(lastMod) && fi.Size() == lastSize {
					continue
				}
				lastMod, lastSize = fi.ModTime(), fi.Size()

				tmp := jydata.NewTables()
				if err := loadSpawns(tmp, path); err != nil {
					log.Printf("[刷怪表] 重载失败，继续用旧表（%d 行）：%v", len(currentSpawns()), err)
					continue
				}
				setSpawns(tmp.Spawns)
				log.Printf("[刷怪表] 已热重载：%d 行（无需重启，立即生效）", len(tmp.Spawns))
			}
		}()
	})
}
