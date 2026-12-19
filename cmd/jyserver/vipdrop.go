package main

// 黄金 VIP 山洞额外掉落：自动拾取秘本 + 自动拾取特殊物品。
//
// 官网来源（用户 2026-12-19 提供）：
//   http://jy16.online-game.com.cn/yxzlcon-49.html
//   黄金 VIP 以上：自动练功界面出现「自動拾取秘本」选项，只在
//   「丐帮洞(旧洞)」「梅庄洞(旧洞)」勾选后自动拾取打怪掉的秘本；
//   任意山洞练功时有机率掉檀木/十大善人恶人书匣/特殊项链/特殊戒指等，
//   不需勾选，直接进装备栏。
//
// 证据与落地边界：
//   - L2 反汇编（新版客户端 JY 客户端/maina/loginp.exe 的脱壳副本）：
//     「自動拾取秘本」勾选框由实体 +0x323 的 VIP 等级 >= 1（黄金）解锁；
//     勾选状态只写客户端本地对象 +0x17b，没有对应的 C→S 协议。
//   - L2 私服源码（2022/2023/2024 三份导出）均无此功能，只有通用 VIP 自动捡宝。
//   - 结论：客户端界面无法由服务端协议控制，勾选状态只能在 Web 管理端按角色设置；
//     秘本与特殊物品由服务端在战斗中生成并走既有 0xE4 → 0x77 → 0xE8 四连入包。
//   - 概率与物品池是本服工程取值（VIP掉落.csv），官服真值未知，不写进 L1 定案。

import "math/rand"

// 旧洞地图：官网点名的两个「自动拾取秘本」山洞。
// 地图号来源：JYOnline逆向/_re/out/jyk_xymap.csv
//
//	「■■旧丐帮洞■■」1870..1889、「梅庄OLD」3651..3660
const (
	oldBeggarCaveMin uint16 = 1870
	oldBeggarCaveMax uint16 = 1889
	oldMeizhuangMin  uint16 = 3651
	oldMeizhuangMax  uint16 = 3660
)

// trainingCaveRanges 是本服认定的「练功山洞」地图集合，用于不需要勾选的特殊掉落。
// 来源同上 jyk_xymap.csv 的洞名分段 + 逆向分析-62 的帮派洞/寨类洞公式。
// 新洞按段取，旧洞按实际地图号取；入口/过渡图（2000/4000/5000/7000/8000 等）不算山洞。
var trainingCaveRanges = [][2]uint16{
	{12994, 13078}, // 帮派洞（含血刀洞 13017 / 马洞 / 大理洞 / 逍遥洞 …）
	{13083, 13099}, // 寨类洞
	{13120, 13140}, // 梅庄新洞 / 扬州新洞
	{16021, 16040}, // 新蛇洞
	{16061, 16080}, // 魔王洞
	{1870, 1889},   // 旧丐帮洞
	{2611, 2655},   // 旧马洞
	{3651, 3660},   // 旧梅庄洞
	{4711, 4748},   // 旧剑洞
	{4751, 4770},   // 旧扬州洞
}

// isSecretBookCave 判断地图是否属于官网点名的两个旧洞。
func isSecretBookCave(mapID uint16) bool {
	return (mapID >= oldBeggarCaveMin && mapID <= oldBeggarCaveMax) ||
		(mapID >= oldMeizhuangMin && mapID <= oldMeizhuangMax)
}

// isTrainingCave 判断地图是否属于任意练功山洞（特殊物品掉落场景）。
func isTrainingCave(mapID uint16) bool {
	for _, r := range trainingCaveRanges {
		if mapID >= r[0] && mapID <= r[1] {
			return true
		}
	}
	return false
}

// vipGoldPlus 是官网「黄金 VIP 以上」的门槛。
// 客户端等级名池从 1 起是 黃金/白金/翡翠/…，且新版客户端勾选框判定
// `CMP byte ptr [entity+0x323],0x1; JNC`，所以黄金 = 等级 >= 1。
func vipGoldPlus(level int) bool { return level >= 1 }

// dropVipBonus 在每次击杀结算后生成黄金 VIP 的额外掉落。
// 由 dropForKills 在主掉落循环之后调用，沿用同一套地面表与入包帧序。
func (c *Conn) dropVipBonus(kills int) {
	if kills <= 0 || setup.tables == nil || len(setup.tables.VipDrops) == 0 {
		return
	}
	level := c.effectiveVipLevel()
	if !vipGoldPlus(level) {
		return
	}
	c.mu.Lock()
	secretBook := c.vipSecretBook
	mapID := c.battleMap
	if mapID == 0 {
		mapID = c.lastMap
	}
	c.mu.Unlock()

	for i := 0; i < kills; i++ {
		for _, d := range setup.tables.VipDrops {
			if d.Chance <= 0 || !isTrainingCave(mapID) {
				continue
			}
			if d.Kind == "秘本" {
				// 勾选状态与地图都由官网限定；Web 端勾选代替客户端本地勾选框。
				if !secretBook || !isSecretBookCave(mapID) {
					continue
				}
			}
			if d.MapMin != 0 && (mapID < d.MapMin || mapID > d.MapMax) {
				continue
			}
			if !dropRoll(uint32(d.Chance)) {
				continue
			}
			x, y := c.dropPos()
			x, y = c.groundPut(x, y, uint16(d.ItemID))
			c.sendDropShow(x, y, uint16(d.ItemID))
			// 官网明确两类都是自动入包，不再看通用 VIP 暂停开关：
			// 秘本由自己的勾选位控制，特殊物品无条件生效。
			c.pickUp(uint16(d.ItemID), x, y, true)
			c.log.Infof("[#%d] VIP山洞掉落：%s item=%d map=%d (%d,%d)", c.id, d.Kind, d.ItemID, mapID, x, y)
		}
	}
}

// rollVipDropChance 供测试用：固定种子下判定概率，不依赖全局 rand 状态。
func rollVipDropChance(r *rand.Rand, chance int) bool {
	if chance <= 0 {
		return false
	}
	if chance >= 100 {
		return true
	}
	return r.Intn(100) < chance
}
