<div align="center">

<img src="internal/app/web/icons/icon-192.png" alt="QQTV logo" width="96" height="96">

# QQTV

**单文件 · 自托管 · 影视聚合播放器**

纯 Go 写成的个人影视聚合中枢：多源搜索比价、AI 推荐、直播 IPTV、追更收藏、离线下载、弹幕字幕、DLNA 投屏。一个 `go build`，单文件部署。

[![GitHub stars](https://img.shields.io/github/stars/gsxuan/qqtv?style=flat-square&logo=github)](https://github.com/gsxuan/qqtv/stargazers)
[![GitHub last commit](https://img.shields.io/github/last-commit/gsxuan/qqtv?style=flat-square)](https://github.com/gsxuan/qqtv/commits/main)
[![Go Version](https://img.shields.io/badge/Go-1.22%2B-00ADD8?style=flat-square&logo=go)](https://go.dev/)
[![License](https://img.shields.io/badge/License-MIT-blue.svg?style=flat-square)](LICENSE)

</div>

> **零第三方运行时依赖** —— 仅 Go 标准库，前端资源通过 `//go:embed` 内嵌，编译出一个 ~20MB 可执行文件即可在 Linux / macOS / Windows / NAS 上运行。

---

## ✨ 核心亮点

| 亮点 | 说明 |
| --- | --- |
| 🚀 **单文件零依赖** | 仅 Go 标准库，编译即得可执行文件，前端已内嵌 |
| 🔍 **多源聚合搜索** | 渐进式 SSE 搜索，同名结果合并卡片，换源不断档 |
| ⚡ **实测带宽优选** | 真实下载测速 + 画质/速度评分，自动选出最快源 |
| 🛡️ **源健康度治理** | 三级检测（可搜/可解/可播）+ 阶梯退避 + 手动熔断 |
| 🤖 **AI 深度集成** | 相似推荐（带理由+匹配度+品味画像）、看点、选源建议 |
| 📺 **直播 IPTV** | M3U/TXT/JSON 直播源、EPG 节目单、回看、多线路 |
| ⏬ **离线下载** | 多线程 HLS 合并、直链 MP4、断点续传、去广告 |
| 💬 **弹幕字幕** | B 站弹幕（按点赞排序）、外挂字幕、跳过片头片尾 |
| 📱 **多端同步** | 多用户账号，收藏/追更/进度/历史跨设备同步 |
| 📡 **投屏遥控** | DLNA/SSDP 投屏 + TV 模式手机遥控 |

---

## 📸 界面预览

| 首次设置 | 首页 | 设置面板 |
| :---: | :---: | :---: |
| <img src="docs/screenshots/01-setup.png" width="320" alt="首次设置"> | <img src="docs/screenshots/02-home.png" width="320" alt="首页"> | <img src="docs/screenshots/03-settings.png" width="320" alt="设置面板"> |

---

## 📈 Star 趋势

[![Star History Chart](https://api.star-history.com/svg?repos=gsxuan/qqtv&type=Date)](https://star-history.com/#gsxuan/qqtv&Date)

---

## 🚀 快速开始

```bash
# 1. 编译（需 Go 1.22+）
go build -o qqtv .

# 2. 运行（默认监听 :8787，数据目录为 ./data）
./qqtv -addr :8787 -root ./data
```

浏览器打开 `http://<主机IP>:8787`，首次进入会引导设置管理员账号。之后可在「设置 → 资源与源站」添加资源，或直接导入 TVBox / XPTX 配置。

### Docker / NAS 部署

```bash
docker compose up -d --build
```

- 默认把 `./data` 挂载到容器 `/data`，包含 `store.json`、`media/`、`skills/`、`data/`、`backups/`。
- NAS 示例：把 `docker-compose.yml` 中的 `./data:/data` 改为 `/volume1/homes/<你的用户名>/qqtv:/data`。
- 需要 DLNA 投屏（SSDP 组播发现）时改用 `network_mode: host`。
- 内网 DNS 助手默认监听 `192.168.1.10`，可用环境变量 `QQTV_LAN_DNS_IP` 覆盖。
- **转码依赖 ffmpeg**：标准 Docker 镜像已内置；若用「基础镜像 + 挂载二进制」方式部署（如 NAS 直挂 `bin/qqtv`），需自行在容器内放置 ffmpeg（可在宿主机 `bin/` 下放静态二进制再 `docker cp` 进容器，或用支持静态链接的镜像）。无 ffmpeg 时转码/缩略图功能自动降级。

### 命令行参数

| 参数 | 默认值 | 说明 |
| --- | --- | --- |
| `-addr` | `:8787` | 监听地址 |
| `-root` | `.` | 数据根目录（`store.json`、`media/`、`skills/` 等） |

其余运行期配置均在网页「设置」中完成。

---

## 🏗️ 项目结构

```
qqtv/
├── main.go               # 入口（调用 internal/app.Main）
├── internal/
│   └── app/              # 全部业务代码（package app）
│       ├── web/          # 内嵌前端（app.js / features.js / fx-sharpen.js 等）
│       ├── default_skills/  # 内置默认资源 Skill
│       ├── tools/        # xptv-runner（JS 扩展源运行时）等
│       ├── store.go      # 数据层（DB、类型、持久化）
│       ├── xptv.go       # XPTX 源站聚合
│       ├── health.go     # 源健康度治理
│       ├── speedtest.go  # 实测带宽优选
│       ├── stats.go      # 播放统计报表
│       ├── thumbnails.go # 进度条缩略图
│       ├── localize.go   # 繁简转换与片名桥接
│       └── ...           # ai / gateway / live / vip / quark / drama 等模块
├── docs/screenshots/     # 界面截图
├── Dockerfile
└── docker-compose.yml
```

> 根目录刻意保持精简：仅保留入口与部署文件，全部业务代码收敛在 `internal/app/` 单一包内。

---

## 🎯 功能概览

### 播放与搜索
- 首页片库筛选：类型 / 地区 / 年份 / 最低评分 / 排序；模糊搜索片名。
- 渐进式搜索（SSE）：按源站返回进度，结果陆续出现；命中缓存直接返回。
- 详情页多源对比、测速排序、线路切换；播放进度、历史与继续观看。

### 访问控制与安全
- 首次进入引导设置访问密码；密码使用加盐 HMAC-SHA256 迭代存储。
- 会话令牌（HttpOnly Cookie / `X-Auth-Token` / `Authorization: Bearer` / `?token=`）。
- 登录失败限流（连续 5 次失败锁定 5 分钟）；API Token 方便脚本调用。
- SSRF 防护（默认拒绝回环 / 私网 / 链路本地 / CGNAT 上游，可在安全设置中允许内网源站）。
- CORS Origin 白名单、安全响应头、最大并发流限制。
- 忘记密码：停止服务后编辑 `store.json`，清空 `settings.security.passwordHash` 并将 `enabled` 置为 `false`，重启即可重新设置。

### AI 能力（可选，设置 → AI 模型）
- 支持任意 OpenAI 兼容接口（OpenAI / DeepSeek / 通义 / Ollama 等），填写 Base URL、模型名与 API Key 即可。
- **AI 相似推荐**：详情页「✦ AI 相似推荐」，综合题材、标签、地区、年份、评分与可用源数量筛选候选，再由 AI 生成推荐理由；模型不可用时回退本地相似度推荐。
- **AI 看点**：详情页「✦ AI 看点」，根据简介与元数据生成 60–100 字不剧透看点（缓存 12 小时，未配置模型时显示片库简介）。
- **AI 选源建议**：测速对比时可对候选源给出推荐排序与理由。
- Token 用量统计与最近调用记录（`/api/ai/usage`），可在「设置 → Token 统计」中查看。

### 功能开关
- 「设置 → 功能开关」集中控制 15 个模块开关，分为 **AI 功能**（AI 总开关、AI 相似推荐、AI 影片看点、AI 选源建议）与 **内容与播放**（直播、收藏、追更、离线下载、字幕、弹幕、投屏、TV 模式、TMDB 刮削、广告过滤、渐进搜索）。
- AI 子功能受「AI 功能总开关」约束：总开关关闭时子功能一并停用，但各自的选择会保留，重新开启总开关后恢复。
- 关闭后：前端导航、首页入口、详情按钮与页面会被隐藏或显示「已关闭」提示；后端对应 `/api/*` 接口返回 `403` 与 `featureDisabled` 字段；数据不会被删除。
- 支持单开关、全部开启、关闭全部 AI；也可直接调用 `POST /api/features`（`{key, value}` 或 `{features:{...}}` 批量）进行脚本化管理。

### 存储与运维
- 核心配置与用户数据分片存储（`store.json` + `data/*.json`），临时文件 + fsync + rename 原子写入。
- 一键备份 / 恢复（zip）；定时自动备份（`backup-auto`，保留最近 7 份）。
- 进程内日志环（`/api/logs`，也可在设置页查看）、Prometheus 指标（`/metrics`、`/api/metrics`）与 JSON 指标。
- 定时任务（`/api/tasks`、`/api/tasks/run`）与优雅退出（SIGTERM/SIGINT 落盘后停止）。

### 播放增强
- HLS 广告分片过滤：按域名分组占比阈值、严格模式、自定义规则与白名单；分片磁盘缓存。
- 自动跳过片头 / 片尾，支持手动标记与智能学习（剧集级记忆）。
- 外挂字幕：上传 SRT/VTT/ASS 等并转为浏览器可用格式，或记录外链字幕。
- 弹幕：内置缓存、B 站 XML / JSON 解析、模板接口拉取、粘贴保存与发送；播放器弹幕层 / 透明度 / 速度等偏好。
- 弹幕多源聚合：未配置模板接口时自动回退到「弹弹play 开放平台」按片名+集数模糊匹配拉取。
- 离线下载：直链 MP4 与 HLS 分片合并（可选 ffmpeg），下载完成自动生成可播放资源。
- 按需转码（可选 ffmpeg）：源流编码不兼容时经 `/g/<token>/transcode` 实时转码为 H.264/AAC；`/api/transcode/status` 探测能力。
- 音轨切换：HLS ≥2 音轨时显示音轨选择器；A-B 循环、逐帧微调（暂停时 `,`/`.`）。
- 倍速、画中画、投屏到 DLNA 设备。

### 直播 IPTV
- 支持 M3U / TXT / JSON 直播源（作为 Skill 导入），按分组建频道列表与搜索。
- XMLTV / gzip EPG 节目单，今日直播标记与回看（catchup）。
- 直播播放会话管理（`/api/live/session`），XPTX 等源可注入直播地址。

### VIP 解析与站点导航（集成 VipVideo）
- 内置站点目录与清理后的可用解析线路来自 [iodefog/VipVideo](https://github.com/iodefog/VipVideo)（MIT License）：`/#/vip` 按电视 / 视频 / 音乐 / 小说 / 漫画 / 短剧 / 其他分类浏览站点，腾讯视频、爱奇艺、芒果、优酷提供 VIP 标记。
- **搜索剧集自动解析**：搜索框支持腾讯视频 / 爱奇艺 / 优酷公开搜索接口聚合（过滤 UGC 与无关类型），点击任意结果后自动并行测试全部解析线路的**画质、速度与可用性**：直连 HLS 主清单解析最高分辨率档位（RESOLUTION / NAME / 带宽）并探测首包与吞吐，MP4 从 `tkhd` 轨道头读取分辨率；内嵌线路按解析页响应速度排序。综合评分**优先更高画质，同画质下优先更快**，对比完成后自动播放最优线路。
- **历史与推荐**：VIP 页面记录搜索历史与播放历史（同地址去重置顶、可单条删除/清空，存放在浏览器本地存储）；展示「根据观看历史优选」（读取首页观看历史 `/api/history`）与「推荐热播」（读取首页在线热播 `/api/hot`），点击任意卡片会按标题自动搜索各平台、挑选最佳匹配结果，再自动对比画质与速度并播放最优资源。
- 播放方式：能从解析结果中提取 `m3u8` / `mp4` 直连地址时使用 QQTV 播放器（经播放网关临时会话）；否则在内置全屏内嵌播放器中加载最优解析页（可手动切换其它可用线路、全屏或用浏览器打开）。外部页面通过 CSP `frame-src http: https:` 白名单放行。
- 也支持粘贴影片页链接（含芒果等暂不支持搜索的平台），默认线路已移除「原地址」与失效链接，可在页面内增删改、保存与恢复默认；配置存放在 `store.json` 的 `settings.vip`。
- 仅做入口聚合与第三方解析地址拼接，不破解、不绕过鉴权、不托管任何影视资源；解析请求受 SSRF 防护约束，第三方线路可能失效或带广告。
- 可在「设置 → 功能开关」中通过 `vip` 开关整体启停。

### 收藏、追更与同步
- 收藏、追更、看片进度与跳过标记；同一账号下多端同步，未登录时也支持按设备 ID 使用。
- 追更检查更新（`check-follows` 定时任务）、未读角标、全部标为已读。
- 通知 Webhook：支持通用 JSON / 企业微信 / Telegram / ntfy 格式。

### 元数据与源生态
- 可配置 TMDB API Key 自动刮削简介、海报、评分、类型、地区，支持单部立即刮削。
- TVBox / 影视仓配置导入（生成 XPTX 资源 Skill）；导出 TVBox / XPTX 订阅 JSON。
- XPTX 订阅版本校验：订阅文件变化时记录日志并发送通知。
- 站点级管理：启用 / 停用、置顶、权重、超时、健康度统计与手动重置。

### 多端与大屏
- TV 模式：电视浏览器打开 `/#/tv` 显示 4 位配对码，手机在「设置 → TV 与投屏」中选择设备后即可发送 首页 / 返回 / 播放暂停 / 静音 / 快退快进 / 全屏 / 搜索 / 打开影片 等指令（长轮询，25 秒）。
- DLNA 投屏：SSDP 发现局域网设备，通过 AVTransport 推送播放 / 暂停 / 停止。

## 数据目录结构

```
data/
├── store.json        # 核心数据库（配置、片库、源、Skills、用户等）
├── data/             # 分片数据（progress / ai / user 等）
├── media/            # 本地媒体文件（local: 源）
├── skills/           # 用户导入或默认生成的资源 / 直播配置
├── backups/          # 自动与手动备份
└── runtime/          # 运行时临时文件
```

## 常用接口速查

| 接口 | 说明 |
| --- | --- |
| `GET /api/health` | 健康检查、版本、计数 |
| `GET /api/catalog` | 片库（支持 `q / genre / region / year / minRating / sort`） |
| `GET /api/search/stream?q=` | 渐进式搜索（SSE） |
| `GET /api/live/channels` | 直播频道与分组 |
| `GET /metrics` | Prometheus 指标（开启访问控制时需登录或带 API Token） |
| `GET /api/backup` / `POST /api/restore` | 备份 / 恢复 |
| `GET /api/export/tvbox` / `POST /api/import/tvbox` | TVBox / XPTX 互通 |
| `POST /api/tv/register` / `GET /api/tv/poll` | TV 端注册与长轮询 |
| `GET /api/features` / `POST /api/features` | 查询 / 修改功能开关（单键或批量） |
| `POST /api/ai/recommend` | AI 相似推荐（`titleId` 或 `query`） |
| `POST /api/ai/insight` | AI 影片看点 |
| `GET /api/ai/config` / `POST /api/ai/config` / `POST /api/ai/test` | AI 模型配置与连通性测试 |
| `GET /api/ai/usage` | AI Token 用量与最近调用记录 |
| `GET /api/vip/config` / `POST /api/vip/config` / `POST /api/vip/config/reset` | VIP 站点与解析线路配置、保存与恢复内置清理后的默认线路 |
| `GET /api/vip/search?q=&platform=` | 聚合搜索腾讯视频 / 爱奇艺 / 优酷剧集，返回可解析的影片页链接 |
| `POST /api/vip/compare` | 对全部解析线路并行对比画质与速度并排序，返回最优线路及直连流 `/g/<token>/start` 或内嵌解析页地址 |
| `POST /api/vip/resolve` | 按指定线路解析影片页链接（直链/自定义线路场景） |

更多接口可在「设置」各面板中直接操作，无需手动调用。

---

## 📄 开源协议

本项目采用 [MIT License](LICENSE)。第三方组件许可与致谢见 [THIRD-PARTY-NOTICES.md](THIRD-PARTY-NOTICES.md)。

> **合规声明**：本项目仅做入口聚合与公开接口调用，不破解、不绕过鉴权、不托管任何影视资源。请仅对你有权访问的内容源使用，遵守当地法律法规与内容版权规定。

## 🙏 致谢

本项目参考/使用了以下优秀项目（详见 THIRD-PARTY-NOTICES）：

- [iodefog/VipVideo](https://github.com/iodefog/VipVideo)（MIT）— 站点目录与解析线路
- [mozillazg/pinyin-data](https://github.com/mozillazg/pinyin-data)（MIT）— 拼音数据
- [video-dev/hls.js](https://github.com/video-dev/hls.js)（Apache-2.0）— HLS 播放内核
- [skip2/go-qrcode](https://github.com/skip2/go-qrcode)（MIT）— 二维码生成

## 🤝 参与贡献

欢迎提交 Issue 与 Pull Request。提交前请确保 `go build ./...`、`go vet ./...`、`go test ./...` 全部通过。
