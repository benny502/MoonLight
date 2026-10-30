package main

// jys2c —— 查客户端 S2C 命令字表（工作时常备的小工具）。
//
// 用法：
//   jys2c.exe                列出全部 256 项
//   jys2c.exe -spec          只列已知载荷布局的那几条
//   jys2c.exe -no-handler    只列客户端不处理的（发了也白发的）
//   jys2c.exe -cmd 0x02 -cmd 0xA9
//
// 数据来自静态分析（loginp_unpacked.exe 的 256 项跳转表），
// 见 逆向分析-11-S2C命令字表.md 与 逆向分析-12-S2C载荷布局.md。

import (
	"flag"
	"fmt"
	"os"
	"sort"

	"jyserver/internal/jyproto"
)

type cmdList []int

func (c *cmdList) String() string { return fmt.Sprint([]int(*c)) }

func (c *cmdList) Set(s string) error {
	var v int
	if _, err := fmt.Sscanf(s, "%v", &v); err != nil {
		return err
	}
	*c = append(*c, v)
	return nil
}

func main() {
	onlySpec := flag.Bool("spec", false, "只列已有载荷布局的命令字")
	noHandler := flag.Bool("no-handler", false, "只列客户端不处理的命令字")
	var picks cmdList
	flag.Var(&picks, "cmd", "只查指定命令字，可重复（如 -cmd 0x02）")
	flag.Parse()

	var cmds []int
	switch {
	case len(picks) > 0:
		cmds = picks
	default:
		for i := 0; i < 256; i++ {
			cmds = append(cmds, i)
		}
	}
	sort.Ints(cmds)

	for _, c := range cmds {
		if c < 0 || c > 255 {
			fmt.Fprintf(os.Stderr, "命令字越界: %d\n", c)
			continue
		}
		cmd := byte(c)
		if *onlySpec && jyproto.S2CPayloadSpec(cmd) == "" {
			continue
		}
		if *noHandler && jyproto.S2CHasHandler(cmd) {
			continue
		}
		info, ok := jyproto.LookupS2C(cmd)
		if !ok {
			fmt.Printf("0x%02X  未知\n", cmd)
			continue
		}
		fmt.Printf("0x%02X  %-8s %-14s %6d 字节  %s\n",
			cmd, info.Kind, info.Handler, info.Size, info.Hint)
		if spec := jyproto.S2CPayloadSpec(cmd); spec != "" {
			fmt.Printf("      布局: %s\n", spec)
		}
	}
}
