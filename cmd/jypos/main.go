// jypos 是一个小工具：直接改某个账号在 SQLite 里的地图/坐标。
//
// 用途：角色卡在地图外/不可走区域时，把它挪回安全点，然后重新登录即可。
//
//	go run ./cmd/jypos -db saves/jy.db -account 101750 -map 2801 -x 3306 -y 976
//	go run ./cmd/jypos -db saves/jy.db -show -account 101750
package main

import (
	"flag"
	"fmt"
	"os"

	"jyserver/internal/jystore"
)

func main() {
	dbPath := flag.String("db", "saves/jy.db", "SQLite 存档路径")
	account := flag.Uint("account", 0, "账号（登录包里的 jyid）")
	mapID := flag.Uint("map", 0, "目标地图 id")
	x := flag.Uint("x", 0, "X")
	y := flag.Uint("y", 0, "Y")
	show := flag.Bool("show", false, "只查询，不修改")
	list := flag.Bool("list", false, "列出所有玩家")
	clicks := flag.Bool("clicks", false, "列出已学到的「点击 id → 目标」映射")
	bindMap := flag.Uint("bind-map", 0, "手动绑定：地图 id")
	bindNpc := flag.Uint("bind-npc", 0, "手动绑定：NPC 编号（0x6B 的 @8）")
	bindMaster := flag.Uint("bind-master", 0, "手动绑定：师傅 ID（师傅.csv 的 ID）")
	bindLabel := flag.String("bind-label", "", "手动绑定：显示名")
	clearClicks := flag.Bool("clear-clicks", false, "清空所有点击映射（坐标匹配时代留下的错误记录）")
	flag.Parse()

	if *account == 0 && !*list && !*clicks && *bindMap == 0 && !*clearClicks {
		fmt.Fprintln(os.Stderr, "需要 -account（或用 -list 看全部）")
		flag.Usage()
		os.Exit(2)
	}

	st, err := jystore.Open(*dbPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "打开数据库失败: %v\n", err)
		os.Exit(1)
	}
	defer st.Close()

	if *clearClicks {
		n, err := st.ClearClicks()
		if err != nil {
			fmt.Fprintf(os.Stderr, "清空失败: %v\n", err)
			os.Exit(1)
		}
		fmt.Printf("已清空 %d 条点击映射\n", n)
		return
	}
	if *bindMap > 0 && *bindNpc > 0 && *bindMaster > 0 {
		if err := st.PutClick(uint16(*bindMap), uint32(*bindNpc), "master", uint32(*bindMaster), *bindLabel); err != nil {
			fmt.Fprintf(os.Stderr, "绑定失败: %v\n", err)
			os.Exit(1)
		}
		fmt.Printf("已绑定：地图 %d NPC %d → master %d「%s」\n", *bindMap, *bindNpc, *bindMaster, *bindLabel)
		return
	}

	if *list {
		n, _ := st.Count()
		fmt.Printf("数据库中玩家数: %d\n", n)
		return
	}
	if *clicks {
		cs, err := st.Clicks()
		if err != nil {
			fmt.Fprintf(os.Stderr, "读取失败: %v\n", err)
			os.Exit(1)
		}
		if len(cs) == 0 {
			fmt.Println("还没有记录。在游戏里点一次 NPC，服务端就会记住它的 id。")
			return
		}
		fmt.Printf("%-8s %-10s %-8s %-10s %-6s %s\n", "地图", "点击id", "类型", "目标ID", "次数", "名字")
		for _, ct := range cs {
			fmt.Printf("%-8d %-10d %-8s %-10d %-6d %s\n", ct.Map, ct.ClientID, ct.Kind, ct.TargetID, ct.Hits, ct.Label)
		}
		return
	}

	acc := uint32(*account)

	if *show {
		p, ok, err := st.Load(acc)
		if err != nil {
			fmt.Fprintf(os.Stderr, "读取失败: %v\n", err)
			os.Exit(1)
		}
		if !ok {
			fmt.Printf("账号 %d 没有存档\n", acc)
			return
		}
		fmt.Printf("账号 %d：地图 %d 坐标 (%d,%d) 标记 %d 物品 %d 武学 %d 剧情进度 %d\n",
			acc, p.Map, p.X, p.Y, len(p.Marks), len(p.Items), len(p.Skills), p.DramaSeq)
		return
	}

	if *mapID == 0 {
		fmt.Fprintln(os.Stderr, "需要 -map（以及 -x -y）")
		os.Exit(2)
	}
	if err := st.SavePos(acc, uint32(*mapID), uint32(*x), uint32(*y)); err != nil {
		fmt.Fprintf(os.Stderr, "写入失败: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("已把账号 %d 的位置改为 地图 %d 坐标 (%d,%d)\n", acc, *mapID, *x, *y)
	fmt.Println("现在重新登录客户端即可（服务端不用重启）。")
}
