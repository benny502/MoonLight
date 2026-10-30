// Package jyevents 实现原版服务端的事件脚本系统。
//
// 数据来源：私服 data\事件.csv（已转 UTF-8）。
// 格式：//地图ID,NPCID,事件id,事件名称,type,需要条件,排斥条件,结果,开关
//
// 实测「需要条件」「排斥条件」两列全为空，所有逻辑都在「结果」里，
// 用 验证: 指令做守卫。结果字段是 `;` 分隔的指令流，形如 动作:参数:值。
package jyevents

import (
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
)

// Key 是事件的索引键：地图 ID + 事件 ID。
type Key struct {
	MapID   int
	EventID int
}

// Action 是脚本里的一条指令。
type Action struct {
	Kind string   // 标记 / 物品 / 属 / 验证 / 武功 …
	Args []string // 冒号后的各段
}

// Event 是一条事件。
type Event struct {
	Key      Key
	Name     string
	Type     int
	Enabled  bool
	Actions  []Action
	RawResult string
}

// Script 是整张事件表。
type Script struct {
	events map[Key]*Event
	order  []Key
	bad    int
}

// Len 返回载入的事件数。
func (s *Script) Len() int { return len(s.events) }

// Bad 返回因格式问题被跳过的行数。
func (s *Script) Bad() int { return s.bad }

// Get 按地图与事件 ID 查事件。
func (s *Script) Get(mapID, eventID int) (*Event, bool) {
	e, ok := s.events[Key{mapID, eventID}]
	return e, ok
}

// Order 按文件出现顺序返回所有事件的键，便于遍历与统计。
func (s *Script) Order() []Key { return s.order }

// ParseAction 把 `标记:50528:1` 拆成 Action{Kind:"标记", Args:["50528","1"]}。
func ParseAction(piece string) (Action, bool) {
	piece = strings.TrimSpace(piece)
	if piece == "" {
		return Action{}, false
	}
	parts := strings.Split(piece, ":")
	if len(parts) < 2 {
		return Action{Kind: parts[0]}, true
	}
	return Action{Kind: strings.TrimSpace(parts[0]), Args: parts[1:]}, true
}

// ParseResult 把结果字段拆成指令表。
func ParseResult(s string) []Action {
	var out []Action
	for _, piece := range strings.Split(s, ";") {
		if a, ok := ParseAction(piece); ok {
			out = append(out, a)
		}
	}
	return out
}

// LoadFile 读取事件 CSV。
func LoadFile(path string) (*Script, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return Load(f)
}

// Load 从 reader 读取事件 CSV。
func Load(r io.Reader) (*Script, error) {
	cr := csv.NewReader(r)
	cr.FieldsPerRecord = -1
	cr.LazyQuotes = true

	sc := &Script{events: make(map[Key]*Event)}
	first := true
	for {
		rec, err := cr.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			sc.bad++
			continue
		}
		if first {
			first = false
			if len(rec) > 0 && strings.HasPrefix(strings.TrimSpace(rec[0]), "//") {
				continue // 表头
			}
		}
		if len(rec) < 8 {
			sc.bad++
			continue
		}
		mapID, err1 := strconv.Atoi(strings.TrimSpace(rec[0]))
		eventID, err2 := strconv.Atoi(strings.TrimSpace(rec[2]))
		if err1 != nil || err2 != nil {
			sc.bad++
			continue
		}
		typ := 0
		if v, err := strconv.Atoi(strings.TrimSpace(rec[4])); err == nil {
			typ = v
		}
		enabled := strings.TrimSpace(rec[8]) == "1"
		if len(rec) <= 8 {
			enabled = true
		}
		k := Key{mapID, eventID}
		e := &Event{
			Key:       k,
			Name:      strings.TrimSpace(rec[3]),
			Type:      typ,
			Enabled:   enabled,
			RawResult: strings.TrimSpace(rec[7]),
			Actions:   ParseResult(rec[7]),
		}
		if _, dup := sc.events[k]; !dup {
			sc.order = append(sc.order, k)
		}
		sc.events[k] = e
	}
	if len(sc.events) == 0 {
		return nil, fmt.Errorf("没有解析到任何事件")
	}
	return sc, nil
}
