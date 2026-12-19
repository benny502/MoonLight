# 第三方材料与许可说明

> 最后核对：2026-12-18。本说明是项目维护者对仓库材料与许可边界的汇总，不构成法律意见。

## 一、主程序许可

本仓库内的自研程序源代码（包括 `cmd/jyserver` 服务端、`cmd/` 下的配套工具，以及 `internal/` 和 `cmd/jyserver/web/` 中除第三方组件外的自研代码）以 **GNU Affero General Public License v3.0（AGPL-3.0，SPDX：`AGPL-3.0-only`）** 许可发布。协议完整原文见仓库根目录 `COPYING`。

- 你可以依据该协议运行、学习、修改、分发本程序；分发时必须保留版权与许可声明，并按 AGPL 要求以相同方式共享。
- 若通过网络向用户提供本程序（含修改版），需按 AGPL 第 13 条向交互用户提供对应的完整源代码。
- AGPL-3.0 的授权范围仅限上述自研程序代码，**不覆盖**下文的第三方组件、游戏衍生数据表、抓包测试夹具及使用者自行提供的游戏资源。

## 二、仓库包含与不包含的材料

### 2.1 仓库包含

1. **自研程序代码**：Go 服务端与工具、Web 管理端页面代码（`cmd/jyserver/web/app.js`、`index.html`、`style.css`）。
2. **第三方前端库**：`cmd/jyserver/web/vendor/vue.global.prod.js`，为 Vue **v3.5.13**（MIT），许可原文见 `THIRD_PARTY_LICENSES/Vue/LICENSE`。
3. **整理后的数据表与协议模板**：`cmd/jyserver/data/` 下的 CSV/TSV 文件，包括 MOB 数据、NPC 掉落、事件、兑换、升级阈值、商人、商城、宝盒内容、师傅/师承、标记、武学系数、答题、药品、装备数据、防挂验证、飞天行空，以及 `masters_tech.tsv`、`packet_templates.tsv` 等。这些文件由游戏数据、私服资料或协议逆向整理/转换而来，仓库仅保留程序运行与测试所需的文本；其原始内容的相关权利归原权利人，**不属于**本仓库自研代码的 AGPL-3.0 授权范围，使用者应自行确认来源与使用权。
4. **编码映射与生成表**：`internal/jyproto/big5_table.go`（Big5 双字节区编码映射）、`internal/jyproto/zhconv_table.go`（用 Python 包 `zhconv` 1.4.3 逐字转换生成）及 `internal/jyproto/zhconv.go` 中的异体字归一表。这些是字符编码映射数据，详见第三节。
5. **协议测试夹具**：`internal/jyproto/testdata/*.bin`、`internal/jyevents/testdata/events.csv` 以及各 `*_test.go` 内嵌的抓包/真帧样本。它们来自客户端或历史抓包，仅用于协议结构回归；可能保留少量抓包当时的账号标识或协议常量，**不构成**玩家数据库、完整存档或服务器运行日志。

### 2.2 仓库不包含

- 官方客户端程序（如 `loginp.exe`）、完整客户端资源归档，以及地图、美术、音频等原始游戏素材；
- 运行中的真实玩家数据库、完整历史玩家存档或服务器运行日志；`saves/jy.db.template` 只是空表结构模板，`saves/*.db`、`*.log`、`*.jsonl` 等已由 `.gitignore` 排除；
- 编译产物 `*.exe` 及其备份（由本地 `go build` 生成，不入库）。

### 2.3 使用者自备资源

使用者自行准备、导入或连接的官方客户端及其游戏资源、美术、剧情、数据归档等，其知识产权归原著作权人。本仓库与 AGPL 许可均**不提供任何游戏版权或素材授权**；使用者需自行保证拥有合法使用权限，并自行承担相关风险。

## 三、第三方组件与许可文件

构建依赖的 Go 模块版本由 `go.mod` / `go.sum` 锁定。对应许可原文已随仓库保存于 `THIRD_PARTY_LICENSES/`；下表列出实际使用或声明的组件（含 `go.mod` 中直接与间接依赖）：

| 组件 | 版本 | 许可 | 许可文件（`THIRD_PARTY_LICENSES/` 下） |
|---|---|---|---|
| `modernc.org/sqlite`（纯 Go SQLite 驱动，内含 SQLite） | v1.34.5 | BSD-3-Clause；SQLite 为 Public Domain | `modernc.org/sqlite/LICENSE`、`SQLITE-LICENSE`、`AUTHORS` |
| `modernc.org/libc` | v1.55.3 | BSD-3-Clause（含 Go 许可副本） | `modernc.org/libc/LICENSE`、`LICENSE-GO`、`AUTHORS` |
| `modernc.org/mathutil` | v1.6.0 | BSD-3-Clause | `modernc.org/mathutil/LICENSE`、`AUTHORS` |
| `modernc.org/memory` | v1.8.0 | BSD-3-Clause（含 Go / mmap-go 许可副本） | `modernc.org/memory/LICENSE`、`LICENSE-GO`、`LICENSE-MMAP-GO`、`AUTHORS` |
| `github.com/dustin/go-humanize` | v1.0.1 | MIT | `github.com/dustin/go-humanize/LICENSE` |
| `github.com/google/uuid` | v1.6.0 | BSD-3-Clause | `github.com/google/uuid/LICENSE` |
| `github.com/mattn/go-isatty` | v0.0.20 | MIT | `github.com/mattn/go-isatty/LICENSE` |
| `github.com/ncruces/go-strftime` | v0.1.9 | MIT | `github.com/ncruces/go-strftime/LICENSE` |
| `github.com/remyoudompheng/bigfft` | v0.0.0-20230129092748-24d4a6f8daec | BSD-3-Clause | `github.com/remyoudompheng/bigfft/LICENSE` |
| `golang.org/x/sys` | v0.22.0 | BSD-3-Clause（附专利许可） | `golang.org/x/sys/LICENSE`、`PATENTS` |
| Go 工具链 / 标准库 / 运行时 | 构建要求 Go 1.23+；当前二进制用 go1.27.4 构建 | BSD-3-Clause（附专利许可） | `Go/LICENSE`、`Go/PATENTS` |
| Vue（`cmd/jyserver/web/vendor/vue.global.prod.js` 内嵌） | v3.5.13 | MIT | `Vue/LICENSE` |
| `zhconv`（仅生成期用于生成 `internal/jyproto/zhconv_table.go`） | 1.4.3 | 上游 v1.4.3 仓库 `LICENSE` 为 MIT；PyPI/setup.py 元数据同时标为 GPLv2+（存在不一致） | `zhconv/LICENSE` |

说明：

- 上述列表覆盖 `go.mod` 声明的直接/间接依赖、随构建产物运行的 Go 运行时、内嵌前端库以及生成期使用的 `zhconv`。第三方依赖自身测试专用的传递模块未在仓库中分发，故未列入。
- 本仓库**不包含** `zhconv` 的 Python 源码及其字典文件本体，只包含由其转换结果生成的字符映射表；若对许可适用有疑问，可自行用其他数据源重新生成该映射表。
- 除本说明外，各组件的版权声明与许可条件以其许可原文为准；如本说明与许可原文存在冲突，以许可原文为准。
- 若向外分发本仓库的编译产物，请随附 `COPYING` 与完整的 `THIRD_PARTY_LICENSES/` 目录。

## 四、免责声明与责任提示

- 本项目仅提供程序框架与技术实现，**不提供任何游戏版权授权**；游戏相关知识产权归原著作权人所有。
- 本项目完全免费，仅供个人技术学习、研究交流使用；禁止私自转卖、收费运营、公开架设、传播分发以及任何商业用途。
- 违规使用、分发受版权保护的游戏资源或数据表（包括但不限于游戏客户端、素材、剧情、配置数据）所产生的一切法律风险与后果，均由使用者自行承担。
- AGPL 许可不免除使用者遵守当地知识产权、网络安全及相关法律法规的义务；本说明不构成法律意见，正式分发或商用前请咨询专业人士。
- 如你不认同上述许可与边界约定，请不要克隆、编译、运行或分发本仓库代码与材料。
