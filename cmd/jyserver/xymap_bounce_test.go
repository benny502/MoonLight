package main

import (
	"path/filepath"
	"testing"
)

// TestAvoidBounceMovesLandingOffPortal 钉住「传送门振荡」修复。
//
// 实测数据：
//
//	进武馆：落点 (670,470)@2824，反向门（2824→2801）在 (702,502)，只差 64px
//	出武馆：落点 (1350,2690)@2801，反向门（2801→2824）在 (1312,2652)，只差 76px
//
// 不推开的话客户端 20ms 就会再发一次反向换图，来回弹。
func TestAvoidBounceMovesLandingOffPortal(t *testing.T) {
	xy, err := loadXYMap(filepath.Join("..", "..", "..", "out", "jyk", "xymap.tsv"))
	if err != nil {
		t.Skipf("xymap 读不到（跳过）: %v", err)
	}
	old := setup.xymap
	setup.xymap = xy
	defer func() { setup.xymap = old }()

	cases := []struct {
		name     string
		from, to uint16
		lx, ly   uint16
	}{
		{"进武馆", 2801, 2824, 670, 470},
		{"出武馆", 2824, 2801, 1350, 2690},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			nx, ny, moved := avoidBounce(c.from, c.to, c.lx, c.ly)
			if !moved {
				t.Fatalf("落点 (%d,%d) 压在反向门上，应该被推开", c.lx, c.ly)
			}
			// 推开后必须离「反向门」足够远（用 c2,c3 = 目标图上的反向门）
			back := xy[[2]uint16{c.to, c.from}]
			minD := 1 << 30
			for _, ml := range back {
				d := absDiff(int(nx), int(ml.LandX)) + absDiff(int(ny), int(ml.LandY))
				if d < minD {
					minD = d
				}
			}
			if minD < 170 {
				t.Fatalf("推开后 (%d,%d) 离反向门仍只有 %d（要 >= 170）", nx, ny, minD)
			}
			t.Logf("(%d,%d) → (%d,%d)，离反向门 %d", c.lx, c.ly, nx, ny, minD)
		})
	}
}

// TestAvoidBounceLeavesFarLandingAlone 落点本来就离门很远时不许乱改。
func TestAvoidBounceLeavesFarLandingAlone(t *testing.T) {
	xy, err := loadXYMap(filepath.Join("..", "..", "..", "out", "jyk", "xymap.tsv"))
	if err != nil {
		t.Skipf("xymap 读不到（跳过）: %v", err)
	}
	old := setup.xymap
	setup.xymap = xy
	defer func() { setup.xymap = old }()

	// 2801 的落点 (702,502) 离反向门 (1312,2652) 有 2700+，不该动
	nx, ny, moved := avoidBounce(2824, 2801, 702, 502)
	if moved {
		t.Fatalf("落点 (702,502) 离门很远，不该被推开，实际改成 (%d,%d)", nx, ny)
	}
}
