// jyevent 查询并试跑事件脚本。
//
// 用法：
//   jyevent -events <csv> -map 8 -event 11
//   jyevent -events <csv> -name 辟邪剑法      # 按名称搜索
//   jyevent -events <csv> -stat              # 统计
package main

import (
	"flag"
	"fmt"
	"os"
	"strings"

	"jyserver/internal/jyevents"
)

func main() {
	path := flag.String("events", "", "事件 CSV 路径")
	mapID := flag.Int("map", -1, "地图 ID")
	eventID := flag.Int("event", -1, "事件 ID")
	name := flag.String("name", "", "按名称搜索")
	stat := flag.Bool("stat", false, "只输出统计")
	flag.Parse()

	if *path == "" {
		fmt.Println("必须指定 -events <csv>")
		os.Exit(1)
	}
	sc, err := jyevents.LoadFile(*path)
	if err != nil {
		fmt.Println("载入失败:", err)
		os.Exit(1)
	}
	fmt.Printf("载入事件 %d 条，跳过 %d 行\n\n", sc.Len(), sc.Bad())

	if *stat {
		kinds := map[string]int{}
		for _, k := range sc.Order() {
			e, _ := sc.Get(k.MapID, k.EventID)
			for _, a := range e.Actions {
				kinds[a.Kind]++
			}
		}
		fmt.Printf("%-12s %s\n", "指令", "次数")
		for _, k := range []string{"标记", "物品", "属", "验证", "武功", "标记2",
			"基本", "物品2", "武功熟练度", "反向", "金钱"} {
			if kinds[k] > 0 {
				fmt.Printf("%-12s %d\n", k, kinds[k])
			}
		}
		return
	}

	show := func(e *jyevents.Event, key jyevents.Key) {
		fmt.Printf("=== 地图 %d / 事件 %d ===\n", key.MapID, key.EventID)
		if e.Name != "" {
			fmt.Printf("名称: %s\n", e.Name)
		}
		fmt.Printf("type: %d  启用: %v  指令 %d 条\n", e.Type, e.Enabled, len(e.Actions))
		fmt.Printf("原始: %s\n", e.RawResult)
		fmt.Println("试跑:")
		st := jyevents.NewState()
		for _, a := range e.Actions {
			if a.Kind == "验证" && len(a.Args) >= 2 {
				if a.Args[0] == "标记" {
					var id int
					fmt.Sscanf(a.Args[1], "%d", &id)
					st.Marks[id] = 1
				}
			}
		}
		r, err := st.Run(e)
		for _, line := range r.Applied {
			fmt.Printf("  %s\n", line)
		}
		if err != nil {
			fmt.Printf("  [中止] %v（%s）\n", err, r.Guard)
		}
		for _, u := range r.Unknown {
			fmt.Printf("  [未实现] %s\n", u)
		}
		fmt.Printf("试跑后状态: 标记%d 物品%d 武学%d 属性%v\n",
			len(st.Marks), len(st.Items), len(st.Skills), st.Attrs)
	}

	if *name != "" {
		n := 0
		for _, k := range sc.Order() {
			e, _ := sc.Get(k.MapID, k.EventID)
			if strings.Contains(e.Name, *name) {
				fmt.Printf("%-5d %-6d %-14s type=%d\n", k.MapID, k.EventID, e.Name, e.Type)
				n++
			}
		}
		fmt.Printf("共 %d 条匹配\n", n)
		return
	}

	if *mapID < 0 || *eventID < 0 {
		fmt.Println("请指定 -map 与 -event，或用 -name / -stat")
		return
	}
	e, ok := sc.Get(*mapID, *eventID)
	if !ok {
		fmt.Println("没有这条事件")
		return
	}
	show(e, e.Key)
}
